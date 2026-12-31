// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// localizers is a rule set that drops the localizers of a study.
func localizers() *tenant.RuleSet {
	return &tenant.RuleSet{Discard: []tenant.DiscardRule{
		{Name: "localizer", When: `ImageType[2] == "LOCALIZER"`, Reason: "planning images are not read"},
	}}
}

// localizer returns the public CT file of the name, of the study's first
// series, whose Image Type (0008,0008) says LOCALIZER in its value 3 (PS3.3
// C.8.2.1.1.1).
func localizer(t testing.TB, name string) []byte {
	t.Helper()
	b := corpus(t, name)
	if !bytes.Contains(b[:2048], []byte(`\LOCALIZER`)) {
		t.Fatalf("%s is no localizer", name)
	}
	return b
}

// discardHits returns the hits of the receiver's discard rules, by rule.
func (e *env) discardHits(receiver string) map[string]tenant.RouteHit {
	e.t.Helper()
	hits, err := e.store.RouteHits(e.ctx, receiver, 0)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]tenant.RouteHit{}
	for _, h := range hits {
		if h.Phase == tenant.PhaseDiscard {
			out[h.Rule] = h
		}
	}
	return out
}

// places returns the places of dropped files the store still keeps.
func (e *env) places() []string {
	e.t.Helper()
	out, err := e.store.DiscardedPlaces(e.ctx, "", 100)
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

// holdsInstance reports whether the env's storage or catalog holds the
// instance.
func (e *env) holdsInstance(sop string) bool {
	e.t.Helper()
	found, err := e.store.FindTransferred(e.ctx, []string{sop})
	if err != nil {
		e.t.Fatal(err)
	}
	inStorage := false
	if err := filepath.WalkDir(e.storeDir, func(path string, _ os.DirEntry, err error) error {
		inStorage = inStorage || strings.Contains(path, sop)
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
	return len(found) > 0 || inStorage
}

// TestADiscardRuleDropsAFile guards the whole way of a file a discard rule
// holds for: its sender is told it was taken, by which rule; nothing of it
// is in the catalog, the storage or the incoming area; it is counted once,
// with its size, under its study; and the study's other files are archived
// as ever, in a reception that never counts it. A study all of whose files
// are dropped makes no reception, no patient and nothing held.
func TestADiscardRuleDropsAFile(t *testing.T) {
	e := newEnv(t, envOptions{routing: localizers()})
	loc := localizer(t, studyFiles[0])
	if out := e.sendBytes(loc, Dropped); out.Rule != "localizer" {
		t.Errorf("the file was dropped by %q, want the rule named", out.Rule)
	}
	e.waitFor("the drop", 3*time.Second, func() bool { return e.discardHits("dimse")["localizer"].Files == 1 && e.p.batch.idle() })
	if rs := e.receptions(); len(rs) != 0 || len(e.held()) != 0 {
		t.Fatalf("a study dropped whole made %d receptions and %d held files, want none", len(rs), len(e.held()))
	}
	e.send(studyFiles[2])
	rs := e.settle(1)
	if !done(rs[0]) || rs[0].Counts.FilesReceived != 1 || rs[0].Counts.FilesArchived != 1 {
		t.Errorf("the study's other file: %s %+v, want one received and archived", rs[0].State, rs[0].Counts)
	}
	if e.holdsInstance(uidOf(t, loc)) {
		t.Error("the archive holds the file dropped")
	}
	if n := e.incomingFiles(); n != 0 || len(e.places()) != 0 {
		t.Errorf("%d files and %d places are left in the incoming area, want none", n, len(e.places()))
	}
	hit := e.discardHits("dimse")["localizer"]
	if hit.Files != 1 || hit.Bytes != int64(len(loc)) || hit.Studies != 1 || hit.Version != 1 || hit.Unjudged != 0 {
		t.Errorf("the rule's count is %+v, want the one file of %d bytes", hit, len(loc))
	}
	if hits, err := e.store.StudyDiscards(e.ctx, "dimse", studyOf(t, loc)); err != nil || len(hits) != 1 {
		t.Errorf("the study's own count is %+v (%v), want the rule's", hits, err)
	}
	if n := e.p.Stats().Dropped.Load()["dimse"]; n != 1 {
		t.Errorf("the pipeline counts %d dropped, want 1", n)
	}
}

// TestTheActiveRulesDropAlone guards which rules judge a file: those of the
// version the receiver runs, not of a newer version made and not activated,
// and none once the receiver runs none, from that moment: a file is not
// dropped by the version the pipeline still remembers.
func TestTheActiveRulesDropAlone(t *testing.T) {
	e := newEnv(t, envOptions{})
	rules := *localizers()
	rules.Receiver = "dimse"
	if _, err := e.store.CreateRuleSet(e.ctx, rules, false, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.sendBytes(localizer(t, studyFiles[0]), Received)
	if _, err := e.store.ActivateRuleSet(e.ctx, "dimse", 1, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(2 * time.Second) // past the pipeline's reading of its receiver
	e.sendBytes(localizer(t, studyFiles[1]), Dropped)
	if _, err := e.store.ActivateRuleSet(e.ctx, "dimse", 0, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.send(studyFiles[2])
	e.sendBytes(localizer(t, studyFiles[1]), Received)
	e.waitFor("the drop", 3*time.Second, func() bool { return e.discardHits("dimse")["localizer"].Files == 1 })
}

// TestADeidentifyingReceiverKeepsNoOriginalOfADrop guards what is kept of a
// file dropped at a receiver that de-identifies: its study under the UID the
// archive gives it, which is the one its other files are archived under, and
// nowhere the original's.
func TestADeidentifyingReceiverKeepsNoOriginalOfADrop(t *testing.T) {
	e := newEnv(t, envOptions{deid: &deidOptions{}, routing: localizers()})
	loc := localizer(t, studyFiles[0])
	e.sendBytes(loc, Dropped)
	e.send(studyFiles[2])
	r := e.settle(1)[0]
	if hits, err := e.store.StudyDiscards(e.ctx, "dimse", r.StudyUID); err != nil || len(hits) != 1 || hits[0].Files != 1 {
		t.Errorf("under the archived study the count is %+v (%v), want the file", hits, err)
	}
	if hits, err := e.store.StudyDiscards(e.ctx, "dimse", studyOf(t, loc)); err != nil || len(hits) != 0 {
		t.Errorf("under the original study the count is %+v (%v), want none", hits, err)
	}
}

// TestAFileInDoubtIsKept guards that a file is dropped only by a rule that
// was read and holds: a condition that cannot be evaluated over the file (a
// date that is not one, which a condition with a "not" would hold for if it
// were read as no date) keeps it, and says so in the rule's count; the rules
// after it still judge it; and a file whose header cannot be read is held
// as ever.
func TestAFileInDoubtIsKept(t *testing.T) {
	rules := localizers()
	rules.Discard = append([]tenant.DiscardRule{{Name: "old", When: `not (StudyDate >= 1980-01-01)`, Reason: "before the archive"}}, rules.Discard...)
	e := newEnv(t, envOptions{routing: rules})
	dated := func(name, date string) []byte {
		b, err := RewriteFile(corpus(t, name), 0, func(ds *dataset.Dataset) error {
			elem, _ := ds.Get(tag.New(0x0008, 0x0020))
			elem.SetValue([]byte(date))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	e.sendBytes(dated(studyFiles[2], "19xx0101"), Received)
	e.sendBytes([]byte("not a DICOM file at all"), Received)
	e.settle(1)
	hits := e.discardHits("dimse")
	if hits["old"].Files != 0 || hits["old"].Unjudged != 1 || hits["localizer"].Files != 0 {
		t.Errorf("the hits are %+v, want the file kept and counted as one the rule could not judge", hits)
	}
	if rs := e.receptions(); !done(rs[0]) || rs[0].Counts.FilesArchived != 1 {
		t.Errorf("the file in doubt: %s %+v, want archived", rs[0].State, rs[0].Counts)
	}
	if held := e.held(); len(held) != 1 || held[0].Reason != tenant.QuarantineNotDICOM {
		t.Errorf("held %+v, want the file that is not DICOM", held)
	}
}

// TestAReleasedFileIsNotJudged guards a file held in quarantine that a
// person releases once a discard rule that holds for it is active: it is
// archived, for the person decided; both a file held with its place known,
// which joins its reception at once, and one held before its header was read,
// which is checked again as a file that arrives.
func TestAReleasedFileIsNotJudged(t *testing.T) {
	var limit atomic.Int64
	for name, opts := range map[string]envOptions{
		"its place known": {sopClasses: []string{"1.2.840.10008.5.1.4.1.1.4"}},
		"checked again":   {headerLimit: func(context.Context) (int64, error) { return limit.Load(), nil }},
	} {
		t.Run(name, func(t *testing.T) {
			limit.Store(256)
			loc := localizer(t, studyFiles[0])
			e := newEnv(t, opts)
			e.sendBytes(loc, Received)
			e.waitFor("the hold", 3*time.Second, func() bool { return len(e.held()) == 1 })
			limit.Store(1 << 20)
			e.setRouting(*localizers())
			e.clock.Advance(2 * time.Second)
			if _, err := e.p.Release(e.ctx, tenant.Release{ID: e.held()[0].ID, Mode: tenant.ReleaseAsIs, Reason: "wanted"}, e.audit(), nil); err != nil {
				t.Fatal(err)
			}
			e.waitFor("the released file's record", 3*time.Second, func() bool { return len(e.receptions()) == 1 || len(e.discardHits("dimse")) != 0 })
			if hits := e.discardHits("dimse"); len(hits) != 0 {
				t.Fatalf("the released file was judged: %+v", hits)
			}
			e.settle(1)
			if !e.holdsInstance(uidOf(t, loc)) {
				t.Errorf("the file a person released is not archived: %+v, %+v", e.receptions(), e.held())
			}
			e.sendBytes(loc, Dropped) // the rule does hold for it
		})
	}
}

// TestATransferIsNotJudgedAndAPullIs guards the receiver of type job, where
// both the archive's own transfers between tenants and the files the archive
// pulls from a node land: a discard rule judges the second only. The drop of
// a pulled file is recorded and its bytes are gone before it is answered.
func TestATransferIsNotJudgedAndAPullIs(t *testing.T) {
	e := newEnv(t, envOptions{})
	if _, err := e.store.CreateReceiver(e.ctx, tenant.Receiver{Name: "xfer", Type: tenant.ReceiverJob, Enabled: true, Storage: "main",
		QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 30}, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	rules := *localizers()
	rules.Receiver = "xfer"
	if _, err := e.store.CreateRuleSet(e.ctx, rules, true, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(2 * time.Second)
	hand := func(name string, pulled bool) Outcome {
		return e.p.AcceptTransfer(e.ctx, Arrival{Receiver: "xfer", Body: bytes.NewReader(localizer(t, name)), Pulled: pulled})
	}
	if out := hand(studyFiles[0], false); out.Status != Received {
		t.Errorf("a file of a transfer between tenants: %+v, want received", out)
	}
	if out := hand(studyFiles[1], true); out.Status != Dropped || out.Rule != "localizer" {
		t.Errorf("a file pulled: %+v, want dropped", out)
	}
	if hits := e.discardHits("xfer"); hits["localizer"].Files != 1 || e.incomingFiles() != 1 {
		t.Errorf("once answered the hits are %+v and %d files are there, want one counted and one there", hits, e.incomingFiles())
	}
}

// dropFaults is a database that fails the records of drops as told.
type dropFaults struct {
	tenant.Pipeline
	mu  sync.Mutex
	err []error
}

func (d *dropFaults) RecordDiscards(ctx context.Context, tenantName string, files []tenant.DiscardedFile, now time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.err) > 0 {
		err := d.err[0]
		d.err = d.err[1:]
		return err
	}
	return d.Pipeline.RecordDiscards(ctx, tenantName, files, now)
}

// TestADropWaitsForItsRecord guards that the bytes of a file dropped stay
// until its drop is recorded: a database that fails keeps them, and the drop
// is recorded later as it was decided, by the version that decided it, though
// the receiver runs no rule by then; a record the database refuses as it is
// keeps the file for good, archived like any other.
func TestADropWaitsForItsRecord(t *testing.T) {
	var db *dropFaults
	e := newEnv(t, envOptions{routing: localizers(), db: func(s tenant.Pipeline) tenant.Pipeline {
		db = &dropFaults{Pipeline: s, err: []error{fault.New(fault.Unavailable, "the test database is away")}}
		return db
	}})
	loc := localizer(t, studyFiles[0])
	e.sendBytes(loc, Dropped)
	e.waitFor("the first try to fail", time.Second, func() bool {
		db.mu.Lock()
		defer db.mu.Unlock()
		return len(db.err) == 0
	})
	if _, err := e.store.ActivateRuleSet(e.ctx, "dimse", 0, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	if e.incomingFiles() == 0 && e.discardHits("dimse")["localizer"].Files == 0 {
		t.Fatal("the bytes are gone and no record says why")
	}
	e.waitFor("the drop to be recorded", 5*time.Second, func() bool { return e.discardHits("dimse")["localizer"].Files == 1 && e.p.batch.idle() })
	if rs := e.receptions(); len(rs) != 0 || e.incomingFiles() != 0 {
		t.Errorf("after the retry %d receptions and %d files, want none", len(rs), e.incomingFiles())
	}

	if _, err := e.store.ActivateRuleSet(e.ctx, "dimse", 1, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(2 * time.Second)
	db.mu.Lock()
	db.err = []error{fault.New(fault.Invalid, "the test database refuses the record")}
	db.mu.Unlock()
	second := localizer(t, studyFiles[1])
	e.sendBytes(second, Dropped)
	e.settle(1)
	if !e.holdsInstance(uidOf(t, second)) {
		t.Error("a file whose drop no record can be made of is not archived")
	}
	if hits := e.discardHits("dimse"); hits["localizer"].Files != 1 {
		t.Errorf("the hits are %+v, want the first file alone", hits)
	}
}

// TestAFoundFileIsNotJudgedByItsCaller guards a file a start finds with no
// row, whose association is not known any more: a condition that denies an
// AE title would hold for it if the title were read as absent, so it is one
// that cannot be evaluated, and the file is kept.
func TestAFoundFileIsNotJudgedByItsCaller(t *testing.T) {
	e := newEnv(t, envOptions{manual: true, routing: &tenant.RuleSet{Discard: []tenant.DiscardRule{
		{Name: "strangers", When: `not (calling_ae == "SCANNER")`, Reason: "only the scanner's images are kept"}}}})
	if _, err := e.p.area.Land(e.ctx, "dimse", bytes.NewReader(corpus(t, studyFiles[0])), 1<<30); err != nil {
		t.Fatal(err)
	}
	e.restart()
	e.waitFor("the file found to be judged", 3*time.Second, func() bool { return len(e.discardHits("dimse")) != 0 })
	if hit := e.discardHits("dimse")["strangers"]; hit.Files != 0 {
		t.Fatalf("the file found was dropped: %+v", hit)
	}
	if rs := e.settle(1); !done(rs[0]) || rs[0].Counts.FilesArchived != 1 {
		t.Errorf("the file found: %s %+v, want archived", rs[0].State, rs[0].Counts)
	}
	if hit := e.discardHits("dimse")["strangers"]; hit.Files != 0 || hit.Unjudged != 1 {
		t.Errorf("the rule's count is %+v, want the file it could not judge", hit)
	}
	out := e.p.Accept(e.ctx, Arrival{Receiver: "dimse", Body: bytes.NewReader(corpus(t, studyFiles[2])), Caller: tenant.Caller{CallingAETitle: "OTHER"}})
	if out.Status != Dropped {
		t.Errorf("a file of another caller: %+v, want dropped", out)
	}
}

// TestAWorklistReceiverTracesItsDrops guards the trace a drop leaves for the
// MPPS that may name the instance: at a receiver that takes MPPS, and at no
// other.
func TestAWorklistReceiverTracesItsDrops(t *testing.T) {
	b := localizer(t, studyFiles[0])
	h, err := header.Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	p := &Pipeline{}
	at, err := p.place(t.Context(), tenant.Receiver{Name: "r"}, landed{}, h, testDeidKeys)
	if err != nil {
		t.Fatal(err)
	}
	rule := localizers().Discard[0]
	for _, mpps := range []bool{false, true} {
		rcv := tenant.Receiver{Name: "r", Routing: tenant.RuleSet{Version: 1}, DIMSE: tenant.DIMSEReceiver{Worklist: &tenant.Worklist{MPPS: mpps}}}
		d := p.dropBy(rcv, landed{}, rule, at).drop
		if d.Trace != mpps || (d.SOPInstanceUID != "") != mpps || (d.SeriesUID != "") != mpps || d.StudyUID != studyOf(t, b) {
			t.Errorf("a receiver with MPPS %v records %+v", mpps, d)
		}
	}
}
