package backup

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/blob/dir"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// rivalFirst is a store where another installation takes the owner record at
// the moment this one writes it: before the conditional write reaches the
// store, rival runs.
type rivalFirst struct {
	*dir.Store
	rival func()
}

// PutIf lets the rival write first, then forwards.
func (s rivalFirst) PutIf(ctx context.Context, key string, r io.Reader, current blob.Version) (blob.Written, error) {
	if key == layout.OwnerKey {
		s.rival()
	}
	return s.Store.PutIf(ctx, key, r, current)
}

// ownerOf reads the owner record on st.
func ownerOf(t *testing.T, st blob.Store) record.Owner {
	t.Helper()
	rc, err := st.Read(context.Background(), layout.OwnerKey, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	o, err := record.DecodeOwner(rc)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// TestRestoreTakingTheOwnerRecordLosesToARival guards a restore's, an
// import's and a reconcile's take of a storage's owner record: another
// installation that writes the record between the read and the write is not
// overwritten, even by a take told to take over; the refusal names it.
func TestRestoreTakingTheOwnerRecordLosesToARival(t *testing.T) {
	ctx := context.Background()
	for _, takeOver := range []bool{false, true} {
		root := t.TempDir()
		ds, err := dir.Open(root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ds.Close() })
		keys, rivalKeys := testkit.InstallationKeys(t), testkit.InstallationKeys(t)
		rival, err := record.EncodeOwner(record.Owner{Format: record.Format, Installation: "inst-rival", Tenant: "T1", Generation: 1,
			Written: time.Now().UTC()}, rivalKeys)
		if err != nil {
			t.Fatal(err)
		}
		st := rivalFirst{Store: ds, rival: func() {
			if _, err := ds.Put(ctx, layout.OwnerKey, bytes.NewReader(rival)); err != nil {
				t.Error(err)
			}
		}}
		_, err = takeOwner(ctx, st, ownerClaim{installation: "inst-a", tenantID: "T1", storage: "main", takeOver: takeOver, keys: keys, what: "the backup"},
			time.Now().UTC())
		if fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "inst-rival") {
			t.Fatalf("takeOver=%v: a take that lost the record to a rival = %v, want a refusal naming it", takeOver, err)
		}
		if o := ownerOf(t, ds); o.Installation != "inst-rival" {
			t.Fatalf("takeOver=%v: the record after the lost race names %s, want the rival", takeOver, o.Installation)
		}
	}
}

// TestTwoRestoresRacingForOneStorageCannotBothTakeIt guards the same take
// with two real racers: two installations, each with its own key file and
// store on one directory, take an empty storage at the same time; of each
// round exactly one succeeds and the record names it.
func TestTwoRestoresRacingForOneStorageCannotBothTakeIt(t *testing.T) {
	ctx := context.Background()
	keys := map[string]*secret.Keys{"inst-a": testkit.InstallationKeys(t), "inst-b": testkit.InstallationKeys(t)}
	for round := range 20 {
		root := t.TempDir()
		stores := map[string]blob.Store{}
		for id := range keys {
			open := dir.OpenBeside
			if id == "inst-a" {
				open = dir.Open
			}
			s, err := open(root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			stores[id] = s
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		var winners []string
		start := make(chan struct{})
		for id, st := range stores {
			wg.Go(func() {
				<-start
				_, err := takeOwner(ctx, st, ownerClaim{installation: id, tenantID: "T1", storage: "main", takeOver: true, keys: keys[id]}, time.Now().UTC())
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					winners = append(winners, id)
				}
			})
		}
		close(start)
		wg.Wait()
		if len(winners) != 1 {
			t.Fatalf("round %d: %v took the storage, want exactly one", round, winners)
		}
		if o := ownerOf(t, stores[winners[0]]); o.Installation != winners[0] {
			t.Fatalf("round %d: the record names %s, want %s", round, o.Installation, winners[0])
		}
	}
}

// rivalBeforeOwner is a tenant's database whose write of a storage's owner
// generation, which an advance makes right before it writes the record, first
// lets another installation take the record.
type rivalBeforeOwner struct {
	ownersDB
	rival func()
}

// SetStorageOwner runs the rival once, then writes the generation.
func (s *rivalBeforeOwner) SetStorageOwner(ctx context.Context, storage string, generation int64, now time.Time) error {
	if h := s.rival; h != nil {
		s.rival = nil
		h()
	}
	return s.ownersDB.SetStorageOwner(ctx, storage, generation, now)
}

// TestAnAdvanceLosesTheOwnerRecordToARival guards an export's and a
// reclaim's advance of the owner records: another installation that takes a
// storage's record between the advance's read and its write is not
// overwritten, and the advance is refused naming it.
func TestAnAdvanceLosesTheOwnerRecordToARival(t *testing.T) {
	r := newRig(t, false)
	if _, err := r.ownerCheck().Advance(r.ctx, tenantID, "lab", r.st); err != nil {
		t.Fatal(err)
	}
	rivalKeys := testkit.InstallationKeys(t)
	b, err := record.EncodeOwner(record.Owner{Format: record.Format, Installation: "inst-rival", Tenant: tenantID, Generation: 2,
		Written: time.Now().UTC()}, rivalKeys)
	if err != nil {
		t.Fatal(err)
	}
	racing := &rivalBeforeOwner{ownersDB: r.st.(ownersDB), rival: func() {
		if _, err := r.storage.Put(r.ctx, layout.OwnerKey, bytes.NewReader(b)); err != nil {
			t.Error(err)
		}
	}}
	_, err = r.ownerCheck().Advance(r.ctx, tenantID, "lab", racing)
	if fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "inst-rival") {
		t.Fatalf("an advance that lost the record to a rival = %v, want a refusal naming it", err)
	}
	if o := r.ownerRecord(); o.Installation != "inst-rival" {
		t.Fatalf("the record after the lost race names %s, want the rival", o.Installation)
	}
}

// TestAnOversizedOwnerRecordFencesTheTenant guards that a check which meets
// an owner record too large to be one fences the tenant, as it does a record
// that does not decode, and does not pass over it as a read that failed.
func TestAnOversizedOwnerRecordFencesTheTenant(t *testing.T) {
	r := newRig(t, false)
	if _, err := r.storage.Put(r.ctx, layout.OwnerKey, bytes.NewReader(make([]byte, blob.MaxConditionalBytes+1))); err != nil {
		t.Fatal(err)
	}
	reason, err := r.ownerCheck().Fence(r.ctx, tenantID, "lab", r.st)
	if err != nil || !strings.Contains(reason, "not one this installation writes") {
		t.Fatalf("a check over an oversized record = %q, %v, want the tenant fenced", reason, err)
	}
	if _, err := r.ownerCheck().Advance(r.ctx, tenantID, "lab", r.st); fault.KindOf(err) != fault.Precondition {
		t.Fatalf("an advance over an oversized record = %v, want a Precondition refusal", err)
	}
}
