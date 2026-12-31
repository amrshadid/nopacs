// SPDX-License-Identifier: Apache-2.0

package prepared_test

import (
	"context"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/prepared"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/worklist"
)

var uidKey = []byte("tenant uid key of thirty-two b..")

// TestUIDIsFoundByEitherArchivedForm guards the join of a prepared study to
// its files: the digest made of the UID a receiver archives, remapped or as
// received, is one of the study's two. A text that is no UID is refused, and
// not repeated.
func TestUIDIsFoundByEitherArchivedForm(t *testing.T) {
	const given = "1.2.840.99999.7.31"
	u, err := prepared.UID(uidKey, given)
	if err != nil {
		t.Fatal(err)
	}
	if err := u.Validate(); err != nil {
		t.Fatal(err)
	}
	remapped, asReceived := u.JoinKeys()
	if remapped != worklist.JoinKey(uidKey, engine.RemapUID(uidKey, given)) || asReceived != worklist.JoinKey(uidKey, given) {
		t.Error("the digests are not those of the UIDs the study is archived under")
	}
	if a, b := u.ArchivedForms(); a != engine.RemapUID(uidKey, given) || b != given {
		t.Error("the archived forms are not the UID remapped and as received")
	}
	for _, bad := range []string{"", "1.2.abc-secret", strings.Repeat("1", 65)} {
		_, err := prepared.UID(uidKey, bad)
		if fault.KindOf(err) != fault.Invalid || bad != "" && strings.Contains(err.Error(), bad) {
			t.Errorf("a text that is no UID answers %v, want Invalid with the text left out", err)
		}
	}
}

// TestMintedUID guards the UID made for a study prepared without one: a valid
// UID, the same for the same id so it need not be kept, another for another id
// or another tenant's key, and never what remapping the id's own text gives.
func TestMintedUID(t *testing.T) {
	id := tenant.NewStudyID()
	u := prepared.Mint(uidKey, id)
	if tenant.ValidateStudyUID(u) != nil || !strings.HasPrefix(u, "2.25.") {
		t.Errorf("the minted UID %q is not a UUID-derived UID", u)
	}
	if prepared.Mint(uidKey, id) != u {
		t.Error("the same id gives another UID")
	}
	if prepared.Mint(uidKey, tenant.NewStudyID()) == u || prepared.Mint([]byte("another tenant's key, 32 bytes.."), id) == u ||
		engine.RemapUID(uidKey, id) == u {
		t.Error("another id, key or use gives the same UID")
	}
}

// sweepStore is a tenant's database as Sweep reaches it; any method not here
// is the embedded nil interface's and panics.
type sweepStore struct {
	prepared.Store
	oldest    time.Time
	studies   map[string][]tenant.PreparedStudy
	pages     [][]string
	asked     []tenant.SettledCursor
	reconcile []int
	ended     []tenant.ArchivedElsewhere
	calls     []string
}

// ReconcilePrepared answers the next count.
func (s *sweepStore) ReconcilePrepared(context.Context, time.Time, int, tenant.PreparedAudit) (int, error) {
	s.calls = append(s.calls, "reconcile")
	if len(s.reconcile) == 0 {
		return 0, nil
	}
	n := s.reconcile[0]
	s.reconcile = s.reconcile[1:]
	return n, nil
}

// OldestWaitingPreparedStudy answers oldest, none when it is zero.
func (s *sweepStore) OldestWaitingPreparedStudy(context.Context) (time.Time, bool, error) {
	return s.oldest, !s.oldest.IsZero(), nil
}

// SettledReceptionsSince records the cursor asked from and answers the next
// page.
func (s *sweepStore) SettledReceptionsSince(_ context.Context, after tenant.SettledCursor, _ int) ([]string, tenant.SettledCursor, error) {
	s.asked = append(s.asked, after)
	if len(s.pages) == 0 {
		return nil, after, nil
	}
	page := s.pages[0]
	s.pages = s.pages[1:]
	return page, tenant.SettledCursor{At: after.At.Add(time.Minute), ID: "page" + strconv.Itoa(len(s.asked))}, nil
}

// WaitingPreparedStudies answers the studies of a digest.
func (s *sweepStore) WaitingPreparedStudies(_ context.Context, key string, _ time.Time) ([]tenant.PreparedStudy, error) {
	return s.studies[key], nil
}

// EndPreparedStudies records what was found archived.
func (s *sweepStore) EndPreparedStudies(_ context.Context, a []tenant.ArchivedElsewhere, _ time.Time, _ tenant.PreparedAudit) (int, error) {
	s.calls = append(s.calls, "end")
	s.ended = append(s.ended, a...)
	return len(a), nil
}

// RemoveExpiredPrepared records the call.
func (s *sweepStore) RemoveExpiredPrepared(context.Context, time.Time, int, tenant.PreparedAudit) (int, error) {
	s.calls = append(s.calls, "expire")
	return 0, nil
}

// TestSweepOrder guards the sweep on a fake clock: it brings the records in
// step with the catalog first, then ends each study a settled reception
// archived, found by either digest, and removes the expired last; it reads the
// receptions from the oldest study waiting, page after page, and starts next
// time a little back of now, for a reception whose commit came late.
func TestSweepOrder(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	remapped1, _ := worklist.JoinKeys(uidKey, "2.25.1")
	_, plain2 := worklist.JoinKeys(uidKey, "2.25.2")
	st := &sweepStore{oldest: now.Add(-time.Hour),
		studies: map[string][]tenant.PreparedStudy{remapped1: {{ID: "s1"}}, plain2: {{ID: "s2"}}},
		pages:   [][]string{{engine.RemapUID(uidKey, "2.25.1"), "2.25.99"}, {"2.25.2"}}}
	next, err := prepared.Sweep(context.Background(), st, uidKey, now, tenant.SettledCursor{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []tenant.ArchivedElsewhere{{ID: "s1", StudyUID: engine.RemapUID(uidKey, "2.25.1")}, {ID: "s2", StudyUID: "2.25.2"}}
	if !reflect.DeepEqual(st.ended, want) {
		t.Errorf("ended %+v, want %+v", st.ended, want)
	}
	if got := strings.Join(st.calls, " "); got != "reconcile end end expire" {
		t.Errorf("the sweep did %q, want the catalog first and the expiry last", got)
	}
	if len(st.asked) != 3 || !st.asked[0].At.Before(st.oldest) || st.asked[1].ID != "page1" {
		t.Errorf("the receptions were read from %+v, want from before the oldest study waiting, then each page's cursor", st.asked)
	}
	if next.ID != "page2" {
		t.Errorf("the next sweep starts at %+v, want after the last page", next)
	}

	late := &sweepStore{oldest: now.Add(-time.Hour)}
	if next, err = prepared.Sweep(context.Background(), late, uidKey, now, tenant.SettledCursor{At: now, ID: "r9"}, nil); err != nil || !next.At.Before(now) {
		t.Errorf("once caught up the next sweep starts at %+v (%v), want back of now", next, err)
	}
	// The clock was set back since the last sweep: what settles now is before
	// the cursor kept.
	for _, oldest := range []time.Time{now.Add(-time.Hour), now.Add(47 * time.Hour)} {
		back := &sweepStore{oldest: oldest}
		if _, err = prepared.Sweep(context.Background(), back, uidKey, now, tenant.SettledCursor{At: now.Add(48 * time.Hour), ID: "r9"}, nil); err != nil {
			t.Fatal(err)
		}
		if len(back.asked) == 0 || !back.asked[0].At.Before(now) || back.asked[0].ID != "" {
			t.Errorf("after the clock was set back the receptions are read from %+v, want back of now", back.asked)
		}
	}
	none := &sweepStore{}
	if next, err = prepared.Sweep(context.Background(), none, uidKey, now, tenant.SettledCursor{At: now}, nil); err != nil || next != (tenant.SettledCursor{}) || len(none.asked) != 0 {
		t.Errorf("with no study waiting the sweep read %v and answers %+v (%v)", none.asked, next, err)
	}
}

// TestSweepRemovesNothingWhileBehind guards a large restore: while more
// records may be out of step with the catalog than one sweep brings in step,
// none is removed as one nothing arrived for.
func TestSweepRemovesNothingWhileBehind(t *testing.T) {
	st := &sweepStore{}
	for range 100 {
		st.reconcile = append(st.reconcile, tenant.MaxPreparedSweep)
	}
	if _, err := prepared.Sweep(context.Background(), st, uidKey, time.Now(), tenant.SettledCursor{}, nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range st.calls {
		if c == "expire" {
			t.Fatal("the sweep removed expired records with some not yet compared with the catalog")
		}
	}
}
