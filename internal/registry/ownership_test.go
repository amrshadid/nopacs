// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"bytes"
	"context"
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

// ownerOn reads and decodes the owner record of the storage.
func ownerOn(t *testing.T, st blob.Store) record.Owner {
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

// TestTwoInstallationsRacingForOneStorageCannotBothWin guards the claim on a
// storage that no record names yet: two installations, each with its own key
// file and its own store on the same directory, claim it at the same moment;
// over many rounds exactly one claim succeeds, the other is refused because
// the record then names the winner, and the record left verifies under the
// winner's keys at generation 1.
func TestTwoInstallationsRacingForOneStorageCannotBothWin(t *testing.T) {
	keys := map[string]*secret.Keys{"inst-a": testkit.InstallationKeys(t), "inst-b": testkit.InstallationKeys(t)}
	for round := range 25 {
		root := t.TempDir()
		stores := map[string]blob.Store{}
		for _, id := range []string{"inst-a", "inst-b"} {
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
		won := map[string]error{}
		start := make(chan struct{})
		for id, st := range stores {
			wg.Go(func() {
				<-start
				_, err := ClaimOwner(context.Background(), st, OwnerClaim{Installation: id, Tenant: "T1", Keys: keys[id]}, time.Now())
				mu.Lock()
				won[id] = err
				mu.Unlock()
			})
		}
		close(start)
		wg.Wait()
		var winner, loser string
		for id, err := range won {
			if err == nil {
				if winner != "" {
					t.Fatalf("round %d: both installations took the storage", round)
				}
				winner = id
			} else {
				loser = id
				if fault.KindOf(err) != fault.Precondition {
					t.Fatalf("round %d: the loser's error = %v, want a Precondition refusal", round, err)
				}
			}
		}
		if winner == "" || loser == "" {
			t.Fatalf("round %d: results %v, want one winner and one refusal", round, won)
		}
		o := ownerOn(t, stores[winner])
		if o.Installation != winner || o.Generation != 1 {
			t.Fatalf("round %d: the record is %+v, want %s at generation 1", round, o, winner)
		}
		if err := record.VerifyOwner(o, keys[winner]); err != nil {
			t.Fatalf("round %d: the winner's record does not verify under its keys: %v", round, err)
		}
	}
}

// TestAClaimAdvancesTheGenerationAndRefusesWhatIsNotItsOwn guards the rule of
// a claim over a record already there: this installation's own record at the
// generation its database holds, written at the time it recorded, is taken
// one generation further, and one written at another time is refused; its
// own record behind that generation is refused unless it is the one a
// pending write was to replace, known by its time, which is taken; a record
// that names another installation, is past what the database holds, or was
// never written under this installation's keys refuses the claim and is left
// as it was.
func TestAClaimAdvancesTheGenerationAndRefusesWhatIsNotItsOwn(t *testing.T) {
	ctx := context.Background()
	mine, other := testkit.InstallationKeys(t), testkit.InstallationKeys(t)
	s, err := dir.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	claim := OwnerClaim{Installation: "inst-a", Tenant: "T1", Keys: mine}

	o, err := ClaimOwner(ctx, s, claim, time.Now())
	if err != nil || o.Generation != 1 {
		t.Fatalf("the first claim = %+v, %v, want generation 1", o, err)
	}
	// Its own record at the generation held, written at another time than
	// the database recorded, was written by another copy of the installation.
	claim.Held, claim.HeldWritten = 1, o.Written.Add(time.Second)
	if _, err := ClaimOwner(ctx, s, claim, time.Now()); fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "another time") {
		t.Fatalf("a claim over its generation written elsewhere = %v, want a Precondition refusal", err)
	}
	// Behind the generation held with no write pending, it is refused; one
	// behind a generation marked pending, it is taken.
	claim.Held, claim.HeldWritten = 2, time.Time{}
	if _, err := ClaimOwner(ctx, s, claim, time.Now()); fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "behind the 2") {
		t.Fatalf("a claim over a record behind the database = %v, want a Precondition refusal", err)
	}
	claim.Pending, claim.HeldPrevious = true, o.Written.Add(time.Microsecond)
	if _, err := ClaimOwner(ctx, s, claim, time.Now()); fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "behind the 2") {
		t.Fatalf("a claim over another copy's record one behind a pending generation = %v, want a Precondition refusal", err)
	}
	claim.HeldPrevious = o.Written
	if got, err := ClaimOwner(ctx, s, claim, time.Now()); err != nil || got.Generation != 3 {
		t.Fatalf("a claim over a record one behind a pending generation = %+v, %v, want generation 3", got, err)
	}
	if err := s.Delete(ctx, layout.OwnerKey); err != nil {
		t.Fatal(err)
	}
	claim.Held, claim.HeldWritten, claim.Pending, claim.HeldPrevious = 0, time.Time{}, false, time.Time{}
	if o, err = ClaimOwner(ctx, s, claim, time.Now()); err != nil || o.Generation != 1 {
		t.Fatalf("the claim again on an empty storage = %+v, %v, want generation 1", o, err)
	}
	claim.Held, claim.HeldWritten = 1, o.Written
	if o, err = ClaimOwner(ctx, s, claim, time.Now()); err != nil || o.Generation != 2 {
		t.Fatalf("the claim over its own record = %+v, %v, want generation 2", o, err)
	}
	// The database still holds 1: the record is past it, and is not taken over.
	if _, err := ClaimOwner(ctx, s, claim, time.Now()); fault.KindOf(err) != fault.Precondition {
		t.Fatalf("a claim over a record past the database's generation = %v, want a Precondition refusal", err)
	}
	if got := ownerOn(t, s); got.Generation != 2 {
		t.Fatalf("a refused claim changed the record to %+v", got)
	}

	foreign, err := record.EncodeOwner(record.Owner{Format: record.Format, Installation: "inst-b", Tenant: "T1", Generation: 3, Written: time.Now()}, other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(ctx, layout.OwnerKey, bytes.NewReader(foreign)); err != nil {
		t.Fatal(err)
	}
	claim.Held = 3
	if _, err := ClaimOwner(ctx, s, claim, time.Now()); fault.KindOf(err) != fault.Precondition {
		t.Fatalf("a claim over another installation's record = %v, want a Precondition refusal", err)
	}
	if got := ownerOn(t, s); got.Installation != "inst-b" || got.Generation != 3 {
		t.Fatalf("a refused claim changed the record to %+v", got)
	}

	// A record that names this installation under another key file was not
	// written by it.
	forged, err := record.EncodeOwner(record.Owner{Format: record.Format, Installation: "inst-a", Tenant: "T1", Generation: 3, Written: time.Now()}, other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(ctx, layout.OwnerKey, bytes.NewReader(forged)); err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimOwner(ctx, s, claim, time.Now()); fault.KindOf(err) != fault.Precondition {
		t.Fatalf("a claim over a record that does not verify = %v, want a Precondition refusal", err)
	}
}

// TestAnOversizedOwnerRecordReadsAsOneThatDoesNotDecode guards the read of
// an owner record larger than a conditional object may be: it is found and
// does not decode, so a check fences on it and a claim over it is refused,
// and it is never a read that failed, which a check passes over.
func TestAnOversizedOwnerRecordReadsAsOneThatDoesNotDecode(t *testing.T) {
	ctx := context.Background()
	s, err := dir.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.Put(ctx, layout.OwnerKey, bytes.NewReader(make([]byte, blob.MaxConditionalBytes+1))); err != nil {
		t.Fatal(err)
	}
	r, err := ReadOwner(ctx, s)
	if err != nil || !r.Found || r.DecodeErr == nil {
		t.Fatalf("ReadOwner of an oversized record = %+v, %v, want found and not decoded", r, err)
	}
	claim := OwnerClaim{Installation: "inst-a", Tenant: "T1", Keys: testkit.InstallationKeys(t)}
	if _, err := ClaimOwner(ctx, s, claim, time.Now()); fault.KindOf(err) != fault.Precondition {
		t.Fatalf("a claim over an oversized record = %v, want a Precondition refusal", err)
	}
}
