// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/receive/incoming"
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

// TestDropsAreTracedForAnMPPS guards the trace a drop leaves for the MPPS that
// may name the instance: while any receiver of the tenant takes MPPS, though
// it is not the image's own, and otherwise none; and that the receivers are
// not read again for each file dropped.
func TestDropsAreTracedForAnMPPS(t *testing.T) {
	var db *countedLists
	e := newEnv(t, envOptions{routing: localizers(), db: func(s tenant.Pipeline) tenant.Pipeline {
		db = &countedLists{Pipeline: s}
		return db
	}})
	judge := func(name string) *tenant.DiscardedFile {
		t.Helper()
		f, err := e.p.area.Land(e.ctx, "dimse", bytes.NewReader(localizer(t, name)), 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		d, err := e.p.check(e.ctx, landed{file: f, receiver: "dimse"})
		if err != nil || d.drop == nil {
			t.Fatalf("the localizer: %+v (%v), want it dropped", d, err)
		}
		return d.drop
	}
	if d := judge(studyFiles[0]); d.Trace || d.SOPInstanceUID != "" || d.SeriesUID != "" {
		t.Errorf("with no receiver that takes MPPS the drop records %+v", d)
	}
	if _, err := e.store.CreateReceiver(e.ctx, tenant.Receiver{Name: "steps", Type: tenant.ReceiverDIMSE, Enabled: true, Storage: "main",
		QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 30,
		DIMSE: tenant.DIMSEReceiver{AETitle: "STEPS", Port: 11199, AnyCaller: true, Worklist: &tenant.Worklist{MPPS: true}}}, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(2 * time.Second) // past the pipeline's reading of the receivers
	before := db.n.Load()
	for _, name := range studyFiles[:2] {
		if d := judge(name); !d.Trace || d.SOPInstanceUID != uidOf(t, localizer(t, name)) || d.SeriesUID == "" {
			t.Errorf("with another receiver that takes MPPS the drop records %+v", d)
		}
	}
	if n := db.n.Load() - before; n != 1 {
		t.Errorf("the receivers were listed %d times for two files, want once", n)
	}
}

// countedLists counts the reads of the list of receivers.
type countedLists struct {
	tenant.Pipeline
	n atomic.Int64
}

func (c *countedLists) ListReceivers(ctx context.Context, page master.Page) ([]tenant.Receiver, string, error) {
	c.n.Add(1)
	return c.Pipeline.ListReceivers(ctx, page)
}

// openFaults is a database that opens no reception while away is set, so no
// file can be checked to its end.
type openFaults struct {
	tenant.Pipeline
	away atomic.Bool
}

func (o *openFaults) OpenReception(ctx context.Context, receiver, studyUID, id string, now time.Time) (tenant.Reception, bool, error) {
	if o.away.Load() {
		return tenant.Reception{}, false, fault.New(fault.Unavailable, "the test database is away")
	}
	return o.Pipeline.OpenReception(ctx, receiver, studyUID, id, now)
}

// TestAFileThatCannotBeJudgedIsRefused guards what a source told of each file
// is answered when the check fails at a receiver with discard rules: refused
// for now, nothing kept, so it is not told of a file stored that a rule drops
// later. At a receiver with no such rule, and for a source told nothing of a
// file by itself, the file is taken as ever.
func TestAFileThatCannotBeJudgedIsRefused(t *testing.T) {
	for _, c := range []struct {
		name          string
		rules         *tenant.RuleSet
		told          bool
		want          Status
		files, queued int
	}{
		{"rules, told", localizers(), true, Refused, 0, 0},
		{"rules, not told", localizers(), false, Received, 1, 1},
		{"no rules, told", nil, true, Received, 1, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			var db *openFaults
			e := newEnv(t, envOptions{routing: c.rules, db: func(s tenant.Pipeline) tenant.Pipeline {
				db = &openFaults{Pipeline: s}
				db.away.Store(true)
				return db
			}})
			out := e.p.Accept(e.ctx, Arrival{Receiver: "dimse", Body: bytes.NewReader(corpus(t, studyFiles[2])), ReportConflict: c.told})
			if out.Status != c.want || e.incomingFiles() != c.files {
				t.Errorf("answered %+v with %d files kept, want %v and %d", out, e.incomingFiles(), c.want, c.files)
			}
			db.away.Store(false)
		})
	}
}

// TestAFileToldStoredIsNotDroppedAtAStart guards a file that came by STOW-RS,
// whose sender is told of it by itself, found at a start with no row: a rule
// that holds for it by then drops it only when the mark beside it says its
// sender was told so; otherwise it is archived, and counted as not judged.
func TestAFileToldStoredIsNotDroppedAtAStart(t *testing.T) {
	e := newEnv(t, envOptions{manual: true})
	if _, err := e.store.CreateReceiver(e.ctx, tenant.Receiver{Name: "web", Type: tenant.ReceiverSTOW, Enabled: true, Storage: "main", STOW: tenant.STOWReceiver{MaxRequestBytes: 1 << 30},
		QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 30}, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	rules := *localizers()
	rules.Receiver = "web"
	if _, err := e.store.CreateRuleSet(e.ctx, rules, true, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	stored, toldDropped := localizer(t, studyFiles[0]), localizer(t, studyFiles[1])
	for i, b := range [][]byte{stored, toldDropped} {
		f, err := e.p.area.Land(e.ctx, "web", bytes.NewReader(b), 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if err := e.p.area.MarkDropped(f.Path); err != nil {
				t.Fatal(err)
			}
		}
	}
	e.restart()
	e.waitFor("both files to be judged", 3*time.Second, func() bool {
		hit := e.discardHits("web")["localizer"]
		return hit.Files+hit.Unjudged == 2
	})
	if len(e.receptions()) == 0 {
		t.Fatal("the file told stored was dropped")
	}
	e.settle(1)
	if !e.holdsInstance(uidOf(t, stored)) || e.holdsInstance(uidOf(t, toldDropped)) {
		t.Errorf("the archive holds the file told stored: %v, the one told dropped: %v", e.holdsInstance(uidOf(t, stored)), e.holdsInstance(uidOf(t, toldDropped)))
	}
	if hit := e.discardHits("web")["localizer"]; hit.Files != 1 || hit.Unjudged != 1 {
		t.Errorf("the rule's count is %+v, want one dropped and one not judged", hit)
	}
	if n := e.incomingFiles(); n != 0 {
		t.Errorf("%d files are left in the incoming area", n)
	}
}

// TestADropIsMarkedForASourceToldOfIt guards that the mark a start reads is
// beside a dropped file before its source is told, and beside no other.
func TestADropIsMarkedForASourceToldOfIt(t *testing.T) {
	var db *dropFaults
	away := make([]error, 100)
	for i := range away {
		away[i] = fault.New(fault.Unavailable, "the test database is away")
	}
	e := newEnv(t, envOptions{routing: localizers(), db: func(s tenant.Pipeline) tenant.Pipeline {
		db = &dropFaults{Pipeline: s, err: away}
		return db
	}})
	marks := func() (n int) {
		if _, err := e.p.area.Scan(func(en incoming.Entry) error {
			if en.State == incoming.Mark && e.p.area.MarkedDropped(en.Path) {
				n++
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for i, c := range []struct {
		body []byte
		told bool
		want Status
	}{{corpus(t, studyFiles[2]), true, Received}, {localizer(t, studyFiles[0]), false, Dropped}, {localizer(t, studyFiles[1]), true, Dropped}} {
		if out := e.p.Accept(e.ctx, Arrival{Receiver: "dimse", Body: bytes.NewReader(c.body), ReportConflict: c.told}); out.Status != c.want {
			t.Fatalf("file %d: %+v, want %v", i, out, c.want)
		}
		if n := marks(); n != i/2 {
			t.Errorf("after file %d, %d marks, want %d", i, n, i/2)
		}
	}
	db.mu.Lock()
	db.err = nil
	db.mu.Unlock()
	e.waitFor("the drops", 5*time.Second, func() bool { return e.discardHits("dimse")["localizer"].Files == 2 && e.p.batch.idle() })
	if n := marks(); n != 0 {
		t.Errorf("%d marks are left once the files are gone", n)
	}
}

// TestARejectionNoteIsNotDropped guards a rejection note of a caller and with a
// title the receiver's policy applies, which a discard rule holds for: dropped,
// it would leave the images it rejects in use. The same note of a caller the
// policy does not list is a document, and dropped as one.
func TestARejectionNoteIsNotDropped(t *testing.T) {
	e := newEnv(t, envOptions{routing: &tenant.RuleSet{Discard: []tenant.DiscardRule{
		{Name: "documents", When: `Modality == "KO"`, Reason: "documents are not read"}}}})
	if _, err := e.store.UpdateReceiver(e.ctx, tenant.Receiver{Name: "dimse", DIMSE: tenant.DIMSEReceiver{Rejections: &tenant.RejectionPolicy{
		Callers: []string{"SCANNER@192.0.2.0/24"}, Titles: []tenant.RejectionTitle{tenant.TitleQuality},
	}}}, []tenant.ReceiverField{tenant.FieldDIMSERejections}, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(2 * time.Second)
	study, series, instance := fileUIDs(t, corpus(t, studyFiles[2]))
	note := rejectionNoteOf(t, archivedSource{study: study, series: series, instance: instance}, "1.2.826.0.1.3680043.10.999.62", titleCode)
	e.sendBytes(note, Received)
	if out := e.p.Accept(e.ctx, Arrival{Receiver: "dimse", Body: bytes.NewReader(note), Caller: tenant.Caller{CallingAETitle: "OTHER", Address: "192.0.2.9:104"}}); out.Status != Dropped {
		t.Errorf("a note of a caller the policy does not list: %+v, want dropped", out)
	}
	e.settle(1)
	if hit := e.discardHits("dimse")["documents"]; hit.Files != 1 || hit.Unjudged != 0 {
		t.Errorf("the rule's count is %+v, want the one note no policy applies", hit)
	}
	// Found at a start, its caller is not known: its title is enough.
	f, err := e.p.area.Land(e.ctx, "dimse", bytes.NewReader(note), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	if d, err := e.p.check(e.ctx, landed{file: f, receiver: "dimse", found: true}); err != nil || d.drop != nil {
		t.Errorf("a note found at a start: %+v (%v), want kept", d, err)
	}
}

// bigEndianFile returns a file of Explicit VR Big Endian (PS3.5 A.3) with the
// UIDs that place it and Rows 512, then what comes after.
func bigEndianFile(uid string, after ...byte) []byte {
	element := func(tag uint32, vr, value string) []byte {
		b := binary.BigEndian.AppendUint32(nil, tag)
		if len(value)%2 != 0 {
			value += "\x00"
		}
		return append(binary.BigEndian.AppendUint16(append(b, vr...), uint16(len(value))), value...) // #nosec G115 -- a short test value.
	}
	meta := append([]byte{2, 0, 0x10, 0, 'U', 'I', 20, 0}, "1.2.840.10008.1.2.2\x00"...)
	file := append(append(make([]byte, 128), "DICM"...), 2, 0, 0, 0, 'U', 'L', 4, 0, byte(len(meta)), 0, 0, 0) // #nosec G115 -- a short test header.
	return slices.Concat(file, meta, element(0x00080016, "UI", "1.2.840.10008.5.1.4.1.1.7"), element(0x00080018, "UI", uid+".3"),
		element(0x0020000D, "UI", uid+".1"), element(0x0020000E, "UI", uid+".2"), element(0x00280010, "US", "\x02\x00"), after)
}

// TestARuleReadsNumbersAsTheFileWritesThem guards a number of a big endian
// file: 512 rows are 512, and not 2, which the bytes are the other way round;
// the transfer syntax, which is beside the data set and not in it; and a file that writes an attribute twice, of which a reader keeps the last,
// which no rule judges.
func TestARuleReadsNumbersAsTheFileWritesThem(t *testing.T) {
	const uid = "1.2.826.0.1.3680043.10.999.70"
	for _, c := range []struct {
		when  string
		after []byte
		want  Status
	}{
		{`Rows = 2`, nil, Received},
		{`Rows = 512`, nil, Dropped},
		{`TransferSyntaxUID == "1.2.840.10008.1.2.2"`, nil, Dropped},
		{`not (TransferSyntaxUID prefix "1.2.840.10008.1.2")`, nil, Received},
		{`Rows = 64`, []byte{0, 0x28, 0, 0x10, 'U', 'S', 0, 2, 0, 64}, Received},
	} {
		e := newEnv(t, envOptions{routing: &tenant.RuleSet{Discard: []tenant.DiscardRule{{Name: "rows", When: c.when, Reason: "of this size"}}}})
		if out := e.p.Accept(e.ctx, Arrival{Receiver: "dimse", Body: bytes.NewReader(bigEndianFile(uid, c.after...))}); out.Status != c.want {
			t.Fatalf("%s: %+v, want %v", c.when, out, c.want)
		}
		if len(c.after) > 0 {
			e.waitFor("the count", 3*time.Second, func() bool { return e.discardHits("dimse")["rows"].Unjudged == 1 })
		}
	}
}

// TestRouteInputReadsBigEndianNumbers guards what archive and forward rules,
// and the explanation of a route, read of a big endian file: 512 rows are 512,
// and not 2, which the bytes are the other way round.
func TestRouteInputReadsBigEndianNumbers(t *testing.T) {
	file := bigEndianFile("1.2.826.0.1.3680043.10.999.71")
	in, err := RouteInput(bytes.NewReader(file), int64(len(file)), 1<<20, tenant.Caller{}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for when, want := range map[string]query.Truth{"Rows = 512": query.True, "Rows = 2": query.False} {
		c, err := query.Parse(when)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := query.Eval(c, in); err != nil || got.Truth != want {
			t.Errorf("%s: %v (%v), want %v", when, got, err, want)
		}
	}
}
