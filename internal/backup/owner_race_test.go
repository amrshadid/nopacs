// SPDX-License-Identifier: Apache-2.0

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

// bothRead is a store whose conditional write of the owner record waits until
// every racer of the round has reached its own: each has then read the
// record, so the writes contend on the version they read and the store's
// condition alone decides. Without the wait the scheduler may run one take
// whole before the other reads, and a take told to take over then rightly
// writes over the record it finds.
type bothRead struct {
	*dir.Store
	arrive *sync.WaitGroup
}

// PutIf waits for the other racers, then forwards.
func (s bothRead) PutIf(ctx context.Context, key string, r io.Reader, current blob.Version) (blob.Written, error) {
	if key == layout.OwnerKey {
		s.arrive.Done()
		s.arrive.Wait()
	}
	return s.Store.PutIf(ctx, key, r, current)
}

// take is one racer's outcome in raceForOwner.
type take struct {
	installation string
	generation   int64
	err          error
}

// raceForOwner has the installations of keys, each with its own store on a
// new directory, take its empty storage at once, and returns the outcomes
// and the store the first installation opened. With aligned set, every
// racer has read the record before any writes it (bothRead).
func raceForOwner(t *testing.T, keys map[string]*secret.Keys, takeOver, aligned bool) ([]take, blob.Store) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	var arrive sync.WaitGroup
	arrive.Add(len(keys))
	stores := map[string]blob.Store{}
	var first blob.Store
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
		if aligned {
			stores[id] = bothRead{Store: s, arrive: &arrive}
		}
		if id == "inst-a" {
			first = s
		}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var out []take
	start := make(chan struct{})
	for id, st := range stores {
		wg.Go(func() {
			<-start
			gen, err := takeOwner(ctx, st, ownerClaim{installation: id, tenantID: "T1", storage: "main", takeOver: takeOver, keys: keys[id]},
				time.Now().UTC())
			mu.Lock()
			defer mu.Unlock()
			out = append(out, take{installation: id, generation: gen, err: err})
		})
	}
	close(start)
	wg.Wait()
	return out, first
}

// TestTwoRestoresRacingForOneStorageCannotBothTakeIt guards the same take
// with two real racers: two installations, each with its own key file and
// store on one directory, take an empty storage at the same time. When both
// have read the empty storage before either writes, exactly one succeeds,
// even when both are told to take over; the other is refused naming it, and
// the record names the winner. A race between the read and the write must
// never let both write a record they each believe is the first.
func TestTwoRestoresRacingForOneStorageCannotBothTakeIt(t *testing.T) {
	keys := map[string]*secret.Keys{"inst-a": testkit.InstallationKeys(t), "inst-b": testkit.InstallationKeys(t)}
	for _, takeOver := range []bool{false, true} {
		for round := range 20 {
			takes, st := raceForOwner(t, keys, takeOver, true)
			var won, lost []take
			for _, tk := range takes {
				if tk.err == nil {
					won = append(won, tk)
				} else {
					lost = append(lost, tk)
				}
			}
			if len(won) != 1 || len(lost) != 1 {
				t.Fatalf("takeOver=%v round %d: %+v, want exactly one take to succeed", takeOver, round, takes)
			}
			w, l := won[0], lost[0]
			if fault.KindOf(l.err) != fault.Precondition || !strings.Contains(fault.Message(l.err), w.installation) {
				t.Fatalf("takeOver=%v round %d: the losing take = %v, want a Precondition refusal naming %s", takeOver, round, l.err, w.installation)
			}
			if o := ownerOf(t, st); o.Installation != w.installation || o.Generation != 1 || w.generation != 1 {
				t.Fatalf("takeOver=%v round %d: the record names %s at generation %d (the winner %s took %d), want the winner at 1",
					takeOver, round, o.Installation, o.Generation, w.installation, w.generation)
			}
		}
	}
}

// TestRestoresTakingOneStorageInAnyOrderLoseNoWrite guards the same take
// when the scheduler, not the test, orders the racers: one may run whole
// before the other reads. Without take-over the second is refused, so
// exactly one owns the storage. With take-over the second may write over the
// first, as it is told to, but only over the record it read: no two takes
// share a generation, and the record names the last at the generation of
// the count of takes that succeeded.
func TestRestoresTakingOneStorageInAnyOrderLoseNoWrite(t *testing.T) {
	keys := map[string]*secret.Keys{"inst-a": testkit.InstallationKeys(t), "inst-b": testkit.InstallationKeys(t)}
	for _, takeOver := range []bool{false, true} {
		for round := range 20 {
			takes, st := raceForOwner(t, keys, takeOver, false)
			var last take
			won := 0
			for _, tk := range takes {
				if tk.err != nil {
					continue
				}
				won++
				if tk.generation == last.generation {
					t.Fatalf("takeOver=%v round %d: %+v, two takes wrote generation %d", takeOver, round, takes, tk.generation)
				}
				if tk.generation > last.generation {
					last = tk
				}
			}
			if won == 0 || (!takeOver && won != 1) {
				t.Fatalf("takeOver=%v round %d: %+v, want one take to succeed (or, taking over, one after the other)", takeOver, round, takes)
			}
			if o := ownerOf(t, st); o.Installation != last.installation || o.Generation != int64(won) {
				t.Fatalf("takeOver=%v round %d: the record names %s at generation %d, want %s at %d", takeOver, round, o.Installation, o.Generation,
					last.installation, won)
			}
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

// SetStorageOwnerPending runs the rival once, then writes the generation.
func (s *rivalBeforeOwner) SetStorageOwnerPending(ctx context.Context, storage string, generation int64, now, previous time.Time) error {
	if h := s.rival; h != nil {
		s.rival = nil
		h()
	}
	return s.ownersDB.SetStorageOwnerPending(ctx, storage, generation, now, previous)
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
