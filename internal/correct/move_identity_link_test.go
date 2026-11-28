package correct

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// listCountingStore counts the lists of corrections the engine reads, which
// is how the cost of finding an edit by paging shows.
type listCountingStore struct {
	engineStore
	lists *atomic.Int64
}

// engineStore is everything the engine asks of its store besides the
// corrections' port.
type engineStore interface {
	tenant.Pipeline
	tenant.Edits
	tenant.InstanceReads
	holdAsker
	sidecarRecorder
	scanReader
}

// ListCorrections implements tenant.Corrections, counting the call.
func (s listCountingStore) ListCorrections(ctx context.Context, f tenant.CorrectionFilter, p master.Page) ([]tenant.Correction, string, error) {
	s.lists.Add(1)
	return s.engineStore.ListCorrections(ctx, f, p)
}

// leaveUnrelatedEdits makes n edits of the scan at target, each prepared and
// abandoned, which a tenant that was edited a great deal holds: none is made
// for any move.
func (r *rig) leaveUnrelatedEdits(n int, target tenant.CorrectionTarget) {
	r.t.Helper()
	ed := r.p.(tenant.Edits)
	targets, err := ed.EditTargets(r.ctx, target, tenant.MaxEditInstances+1)
	if err != nil {
		r.t.Fatal(err)
	}
	edits := make([]tenant.EditPrepared, len(targets))
	for i, t := range targets {
		edits[i] = tenant.EditPrepared{UID: t.UID, SeriesUID: t.SeriesUID, OldRevision: t.Revision, OldSHA256: t.SHA256,
			RestoreLine: []byte(`{"sop_instance_uid":"` + t.UID + `"}`)}
	}
	for i := 0; i < n; i++ {
		now := time.Now()
		id, err := tenant.NewCorrectionID(now.Add(time.Duration(i) * time.Millisecond))
		if err != nil {
			r.t.Fatal(err)
		}
		confirm := "c1." + strconv.FormatInt(now.UnixMicro(), 10) + "." + strings.Repeat("e", 64)
		if _, _, err := r.p.PrepareCorrection(r.ctx, tenant.CorrectionPrepare{ID: id, Kind: record.KindEdit, Target: target, Confirm: confirm,
			Reason: "series named wrongly", Edits: edits, Now: now}, r.audit(), nil); err != nil {
			r.t.Fatal(err)
		}
		if _, err := r.p.AbandonCorrection(r.ctx, id, "left for the test", now); err != nil {
			r.t.Fatal(err)
		}
	}
}

// destinationOwnScan returns the target of a scan of the merge's
// destination that the merge did not move.
func (r *rig) destinationOwnScan(moveID string) tenant.CorrectionTarget {
	r.t.Helper()
	scans, err := r.p.CorrectionScans(r.ctx, moveID)
	if err != nil {
		r.t.Fatal(err)
	}
	moved := map[string]bool{}
	for _, s := range scans {
		moved[s.SeriesUID] = true
	}
	for _, s := range r.scans() {
		if !moved[s.SeriesUID] {
			return scanTarget(s)
		}
	}
	r.t.Fatal("the destination holds no scan of its own")
	return tenant.CorrectionTarget{}
}

// identityEditOf returns the latest edit made for the move's identity
// rewrite of a session, failing when there is none.
func (r *rig) identityEditOf(moveID, session, scan string) tenant.Correction {
	r.t.Helper()
	got, found, err := r.p.IdentityEdit(r.ctx, moveID, session, scan)
	if err != nil || !found {
		r.t.Fatalf("the move's edit of session %q scan %q = %+v, found %v, %v", session, scan, got, found, err)
	}
	return got
}

// TestMoveRewriteFindsItsEditsByID guards how a move's identity rewrite
// finds the edit it made of a session: by the move's id, not by reading
// every edit of the tenant and matching a reason. In a tenant holding far
// more edits than a page of the list, the passes that run while a session
// stays owed (a hold) read no list of corrections at all, edit a session
// whose edit was refused for good once, and every edit it made names the
// move.
func TestMoveRewriteFindsItsEditsByID(t *testing.T) { onBoth(t, testMoveRewriteFindsItsEditsByID) }

func testMoveRewriteFindsItsEditsByID(t *testing.T, pg bool) {
	r := newRig(t, pg)
	c, m := r.mergeRig(r.editEngine())
	r.leaveUnrelatedEdits(250, r.destinationOwnScan(c.ID))
	scans, err := r.p.CorrectionScans(r.ctx, c.ID)
	if err != nil || len(scans) < 2 {
		t.Fatalf("the merge moved %d scans, %v", len(scans), err)
	}
	refused, held := scans[0].NewPath.Session, scans[len(scans)-1].NewPath.Session
	if refused == held {
		t.Fatalf("the merge moved one session, %s", refused)
	}
	var lists atomic.Int64
	e := r.engineWith(func(cfg *Config) {
		cfg.Judge = sessionRefusingJudge{session: refused}
		cfg.Store = listCountingStore{engineStore: r.p.(engineStore), lists: &lists}
	})
	hold, err := tenant.NewCorrectionID(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.p.PlaceHold(r.ctx, tenant.HoldPlace{ID: hold, Target: tenant.HoldTarget{Subject: m.to, Session: held}, Reason: "audit",
		Written: []string{"main"}, Now: time.Now()}, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if err := e.RewriteOwed(r.ctx); !errors.Is(err, tenant.ErrHeld) {
			t.Fatalf("pass %d under a hold = %v, want HELD", i+1, err)
		}
	}
	if n := lists.Load(); n != 0 {
		t.Fatalf("the passes read %d lists of corrections to find their edits; they are found by the move's id", n)
	}
	ed := r.identityEditOf(c.ID, refused, "")
	if ed.State != record.StateAbandoned || ed.IdentityMove != c.ID || ed.Target.Subject != m.to {
		t.Fatalf("the refused session's edit is %+v, want abandoned, made for move %s", ed, c.ID)
	}
	tied := 0
	list, _, err := r.p.ListCorrections(r.ctx, tenant.CorrectionFilter{Kinds: []record.Kind{record.KindEdit}, States: []record.State{record.StateAbandoned}},
		master.Page{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list {
		if x.IdentityMove == c.ID {
			tied++
		}
	}
	if tied != 1 {
		t.Fatalf("%d passes made %d edits for the refused session, want one", 4, tied)
	}
	if _, found, err := r.p.IdentityEdit(r.ctx, c.ID, held, ""); err != nil || found {
		t.Fatalf("an edit is found for the session a hold kept from any edit: %v, %v", found, err)
	}
	if _, err := r.p.ReleaseHold(r.ctx, tenant.HoldRelease{ID: hold, Reason: "settled", Now: time.Now()}, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	if err := e.RewriteOwed(r.ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.state(c.ID); got.RewriteIdentity || got.IdentityRefused != tenant.IdentityRefusedProfile {
		t.Fatalf("after the release the move is owed %v, refused for %q", got.RewriteIdentity, got.IdentityRefused)
	}
	if done := r.identityEditOf(c.ID, held, ""); done.State != record.StateCommitted || done.IdentityMove != c.ID {
		t.Fatalf("the held session's edit is %+v, want committed, made for the move", done)
	}
	if n := lists.Load(); n != 0 {
		t.Fatalf("the rewrite read %d lists of corrections", n)
	}
}

// TestMoveRewriteResumesByIDAfterAStop guards the restart of a rewrite that
// stopped with its edit prepared: the edit is found by the move's id, still
// naming it after the restart abandoned it, and the pass that follows makes
// a new edit for the session, which is the latest the move finds.
func TestMoveRewriteResumesByIDAfterAStop(t *testing.T) {
	onBoth(t, testMoveRewriteResumesByIDAfterAStop)
}

func testMoveRewriteResumesByIDAfterAStop(t *testing.T, pg bool) {
	r := newRig(t, pg)
	c, _ := r.mergeRig(r.editEngine())
	scans, err := r.p.CorrectionScans(r.ctx, c.ID)
	if err != nil || len(scans) < 2 {
		t.Fatalf("the merge moved %d scans, %v", len(scans), err)
	}
	session := scans[0].NewPath.Session
	stopped := r.editEngine()
	stopped.SetCrashAt(func(step string) error {
		if step == "object" {
			return fault.New(fault.Unavailable, "storage does not answer")
		}
		return nil
	})
	if _, err := stopped.RewriteIdentity(r.ctx, c.ID); fault.KindOf(err) != fault.Unavailable {
		t.Fatalf("the rewrite with a storage that stops = %v, want unavailable", err)
	}
	left := r.identityEditOf(c.ID, session, "")
	if left.State != record.StatePrepared || left.IdentityMove != c.ID {
		t.Fatalf("the stopped rewrite left the edit %+v, want prepared and made for move %s", left, c.ID)
	}
	next := r.editEngine()
	if err := next.Recover(r.ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.identityEditOf(c.ID, session, ""); got.ID != left.ID || got.State != record.StateAbandoned {
		t.Fatalf("after the restart the move's edit is %+v, want %s abandoned", got, left.ID)
	}
	if err := next.RewriteOwed(r.ctx); err != nil {
		t.Fatal(err)
	}
	got := r.identityEditOf(c.ID, session, "")
	if got.ID == left.ID || got.ID < left.ID || got.State != record.StateCommitted {
		t.Fatalf("after the pass the move's latest edit is %+v, want a later committed one than %s", got, left.ID)
	}
	if r.state(c.ID).RewriteIdentity {
		t.Fatal("the rewrite is owed after the pass")
	}
	r.wantMovedIdentity(t, next, c.ID)
}

// TestMoveRewriteRedoesAnUndoneEdit guards a session whose identity edit was
// undone while another session keeps the rewrite owed: the move finds that
// edit, undone, by its id, takes the session as owed again (its identity is
// the source's once more), and makes a new edit for it, found next time.
func TestMoveRewriteRedoesAnUndoneEdit(t *testing.T) { onBoth(t, testMoveRewriteRedoesAnUndoneEdit) }

func testMoveRewriteRedoesAnUndoneEdit(t *testing.T, pg bool) {
	r := newRig(t, pg)
	e := r.editEngine()
	c, m := r.mergeRig(e)
	scans, err := r.p.CorrectionScans(r.ctx, c.ID)
	if err != nil || len(scans) < 2 {
		t.Fatalf("the merge moved %d scans, %v", len(scans), err)
	}
	first, held := scans[0].NewPath.Session, scans[len(scans)-1].NewPath.Session
	hold, err := tenant.NewCorrectionID(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.p.PlaceHold(r.ctx, tenant.HoldPlace{ID: hold, Target: tenant.HoldTarget{Subject: m.to, Session: held}, Reason: "audit",
		Written: []string{"main"}, Now: time.Now()}, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	if err := e.RewriteOwed(r.ctx); !errors.Is(err, tenant.ErrHeld) {
		t.Fatalf("the pass under a hold = %v, want HELD", err)
	}
	made := r.identityEditOf(c.ID, first, "")
	if made.State != record.StateCommitted {
		t.Fatalf("the first session's edit is %+v, want committed", made)
	}
	undone, err := e.Undo(r.ctx, made.ID, "the identity was right", r.audit(), nil)
	if err != nil || undone.State != record.StateUndone {
		t.Fatalf("the undo of the identity edit = %+v, %v", undone, err)
	}
	if got := r.identityEditOf(c.ID, first, ""); got.ID != made.ID || got.State != record.StateUndone {
		t.Fatalf("the move's edit of the first session after its undo is %+v, want %s undone", got, made.ID)
	}
	if _, err := r.p.ReleaseHold(r.ctx, tenant.HoldRelease{ID: hold, Reason: "settled", Now: time.Now()}, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	if err := e.RewriteOwed(r.ctx); err != nil {
		t.Fatal(err)
	}
	again := r.identityEditOf(c.ID, first, "")
	if again.ID <= made.ID || again.State != record.StateCommitted {
		t.Fatalf("after the release the move's edit of the first session is %+v, want a later committed one than %s", again, made.ID)
	}
	if r.state(c.ID).RewriteIdentity {
		t.Fatal("the rewrite is owed after the release")
	}
	r.wantMovedIdentity(t, e, c.ID)
}

// TestIdentityUnitsSplitALargeSession guards how a move's identity rewrite
// splits what it edits: a session one edit can change is one unit; one of
// more instances than an edit changes (a transaction's bound) is a unit per
// scan, a scan held on two storages once; a scan that is too large alone is
// still too large.
func TestIdentityUnitsSplitALargeSession(t *testing.T) {
	big := int64(tenant.MaxEditInstances/2 + 1)
	at := func(session, scan, series, storage string, n int64) tenant.CorrectionScan {
		return tenant.CorrectionScan{NewPath: label.Path{Subject: "s", Session: session, Scan: scan}, SeriesUID: series, Storage: storage, Instances: n}
	}
	scans := []tenant.CorrectionScan{
		at("small", "1", "1", "a", 10),
		at("small", "2", "2", "a", 10),
		at("big", "1", "3", "a", big),
		at("big", "1", "3", "b", big),
		at("big", "2", "4", "a", big),
		at("huge", "1", "5", "a", tenant.MaxEditInstances+1),
	}
	units := identityUnits(scans, tenant.MaxEditInstances)
	var got []string
	for _, u := range units {
		got = append(got, u.session+"/"+u.scan)
	}
	want := []string{"small/", "big/1", "big/2", "huge/1"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("the units are %v, want %v", got, want)
	}
	if units[1].first.SeriesUID != "3" || units[2].first.SeriesUID != "4" {
		t.Fatalf("a unit's first scan is %+v and %+v", units[1].first, units[2].first)
	}
	if unitTooLarge(scans, "big", "1", tenant.MaxEditInstances) || unitTooLarge(scans, "big", "2", tenant.MaxEditInstances) {
		t.Fatal("a scan of half a bound is too large")
	}
	if !unitTooLarge(scans, "huge", "1", tenant.MaxEditInstances) {
		t.Fatal("a scan of more instances than one edit changes is not too large")
	}
}
