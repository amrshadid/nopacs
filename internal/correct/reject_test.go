// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"bytes"
	"context"
	"crypto/rand"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filewriter"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/sr"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// corpusRef is one corpus file as a rejection note names it, with the
// patient and study values a note of its study carries.
type corpusRef struct {
	study, series, sop, class string
	patient                   []*dataelem.DataElement
}

// copiedValues are the patient and study attributes a note takes from a
// file of its study, by tag and VR.
var copiedValues = []struct {
	t  tag.Tag
	vr dataelem.VR
}{{tag.New(0x0010, 0x0010), dataelem.PN}, {tag.New(0x0010, 0x0020), dataelem.LO}, {tag.New(0x0010, 0x0030), dataelem.DA},
	{tag.New(0x0010, 0x0040), dataelem.CS}, {tag.New(0x0008, 0x0020), dataelem.DA}, {tag.New(0x0008, 0x0030), dataelem.TM},
	{tag.New(0x0020, 0x0010), dataelem.SH}, {tag.New(0x0008, 0x0050), dataelem.SH}}

// refOf reads the UIDs and patient values of a corpus file.
func refOf(t *testing.T, name string) corpusRef {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(corpusDir, name)) // #nosec G304 -- a test's own file names.
	if err != nil {
		t.Fatal(err)
	}
	h, err := header.ReadWithin(bytes.NewReader(b), int64(len(b)), 0)
	if err != nil {
		t.Fatal(err)
	}
	ds, err := h.Values()
	if err != nil {
		t.Fatal(err)
	}
	out := corpusRef{study: ds.GetStringByKeyword("StudyInstanceUID"), series: ds.GetStringByKeyword("SeriesInstanceUID"),
		sop: ds.GetStringByKeyword("SOPInstanceUID"), class: ds.GetStringByKeyword("SOPClassUID")}
	for _, c := range copiedValues {
		if e, ok := ds.Get(c.t); ok {
			out.patient = append(out.patient, dataelem.NewDataElement(c.t, c.vr, e.Value))
		}
	}
	return out
}

// newUID returns a UID of the 2.25 root (PS3.5 B.2), new each call.
func newUID(t *testing.T) string {
	t.Helper()
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		t.Fatal(err)
	}
	return "2.25." + n.String()
}

// padded returns v padded to an even length as PS3.5 6.2 has it: a UID with
// a NUL, any other value with a space.
func padded(vr dataelem.VR, v string) []byte {
	b := []byte(v)
	if len(b)%2 == 1 {
		if vr == dataelem.UI {
			return append(b, 0)
		}
		return append(b, ' ')
	}
	return b
}

// textElem is one text element of a test data set.
type textElem struct {
	t  tag.Tag
	vr dataelem.VR
	v  string
}

// kosItem returns a data set of the text elements given.
func kosItem(t *testing.T, elems ...textElem) *dataset.Dataset {
	t.Helper()
	d := dataset.NewDataset()
	for _, e := range elems {
		if err := d.Add(dataelem.NewDataElement(e.t, e.vr, padded(e.vr, e.v))); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

// seqOf returns a sequence of the items.
func seqOf(items ...*dataset.Dataset) *sequence.Sequence {
	s := sequence.New()
	for _, it := range items {
		_ = s.Append(it)
	}
	return s
}

// note is a rejection note written for a test: its bytes and its SOP
// Instance UID.
type note struct {
	b   []byte
	sop string
}

// noteOf writes a rejection note (a Key Object Selection, PS3.3 A.35.4,
// with a PS3.16 CID 7010 title) of the study of own, in a series of its
// own, naming refs.
func noteOf(t *testing.T, code string, own corpusRef, refs ...corpusRef) note {
	t.Helper()
	sop := newUID(t)
	ds := kosItem(t,
		textElem{tag.New(0x0008, 0x0016), dataelem.UI, sr.KeyObjectSelectionSOPClassUID},
		textElem{tag.New(0x0008, 0x0018), dataelem.UI, sop},
		textElem{tag.New(0x0008, 0x0060), dataelem.CS, "KO"},
		textElem{tag.New(0x0020, 0x000D), dataelem.UI, own.study},
		textElem{tag.New(0x0020, 0x000E), dataelem.UI, newUID(t)},
		textElem{tag.New(0x0040, 0xA040), dataelem.CS, "CONTAINER"},
		textElem{tag.New(0x0040, 0xA050), dataelem.CS, "SEPARATE"})
	for _, e := range own.patient {
		if err := ds.Add(e); err != nil {
			t.Fatal(err)
		}
	}
	title := kosItem(t, textElem{tag.New(0x0008, 0x0100), dataelem.SH, code}, textElem{tag.New(0x0008, 0x0102), dataelem.SH, "DCM"},
		textElem{tag.New(0x0008, 0x0104), dataelem.LO, tenant.RejectionTitle(code).Meaning()})
	_ = ds.Add(dataelem.NewDataElement(tag.New(0x0040, 0xA043), dataelem.SQ, seqOf(title)))
	type key struct{ study, series string }
	bySeries := map[key][]*dataset.Dataset{}
	var order []key
	var content []*dataset.Dataset
	for _, r := range refs {
		sopRef := func() *dataset.Dataset {
			return kosItem(t, textElem{tag.New(0x0008, 0x1150), dataelem.UI, r.class}, textElem{tag.New(0x0008, 0x1155), dataelem.UI, r.sop})
		}
		item := kosItem(t, textElem{tag.New(0x0040, 0xA010), dataelem.CS, "CONTAINS"}, textElem{tag.New(0x0040, 0xA040), dataelem.CS, "IMAGE"})
		_ = item.Add(dataelem.NewDataElement(tag.New(0x0008, 0x1199), dataelem.SQ, seqOf(sopRef())))
		content = append(content, item)
		k := key{r.study, r.series}
		if _, ok := bySeries[k]; !ok {
			order = append(order, k)
		}
		bySeries[k] = append(bySeries[k], sopRef())
	}
	_ = ds.Add(dataelem.NewDataElement(tag.New(0x0040, 0xA730), dataelem.SQ, seqOf(content...)))
	var studies []*dataset.Dataset
	for _, k := range order {
		series := kosItem(t, textElem{tag.New(0x0020, 0x000E), dataelem.UI, k.series})
		_ = series.Add(dataelem.NewDataElement(tag.New(0x0008, 0x1199), dataelem.SQ, seqOf(bySeries[k]...)))
		study := kosItem(t, textElem{tag.New(0x0020, 0x000D), dataelem.UI, k.study})
		_ = study.Add(dataelem.NewDataElement(tag.New(0x0008, 0x1115), dataelem.SQ, seqOf(series)))
		studies = append(studies, study)
	}
	_ = ds.Add(dataelem.NewDataElement(tag.New(0x0040, 0xA375), dataelem.SQ, seqOf(studies...)))

	path := filepath.Join(t.TempDir(), "note.dcm")
	f, err := os.Create(path) // #nosec G304 -- the test's own temporary file.
	if err != nil {
		t.Fatal(err)
	}
	fw := filewriter.NewDICOMFileWriter(filebase.NewFileWriter(f))
	fw.SetFileMetaInfo(&filewriter.FileMetaInfo{MediaStorageSOPClassUID: sr.KeyObjectSelectionSOPClassUID, MediaStorageSOPInstanceUID: sop,
		TransferSyntaxUID: "1.2.840.10008.1.2.1"})
	if err := fw.AddDataElements(filewriter.ElementsFromDataset(ds)); err != nil {
		t.Fatal(err)
	}
	if err := fw.Write(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path) // #nosec G304 -- the test's own temporary file.
	if err != nil {
		t.Fatal(err)
	}
	return note{b: b, sop: sop}
}

// noteReceiver adds a receiver that applies every title from SCANNER at
// 192.0.2.0/24, with the scope and wait given.
func (r *rig) noteReceiver(name string, scope tenant.RejectionScope, wait time.Duration) {
	r.t.Helper()
	port := 20000 + int(r.seq.Add(1))
	if _, err := r.p.CreateReceiver(r.ctx, tenant.Receiver{Name: name, Type: tenant.ReceiverDIMSE, Enabled: true, Storage: "main",
		QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 30,
		DIMSE: tenant.DIMSEReceiver{Port: port, AETitle: "ARCHIVE", AnyCaller: true, Rejections: &tenant.RejectionPolicy{
			Callers: []string{"SCANNER@192.0.2.0/24"}, Titles: tenant.RejectionTitles(), Scope: scope, BeforeStorage: wait}}},
		time.Now(), r.audit(), nil); err != nil {
		r.t.Fatal(err)
	}
}

// archiveVia archives files through the receiver named, from SCANNER, and
// waits until every reception has ended.
func (r *rig) archiveVia(receiver string, bodies ...[]byte) {
	r.t.Helper()
	p := r.pipeline()
	defer func() { _ = p.Stop(context.Background()) }()
	for _, b := range bodies {
		out := p.Accept(r.ctx, receive.Arrival{Receiver: receiver, Body: bytes.NewReader(b),
			Caller: tenant.Caller{CallingAETitle: "SCANNER", Address: "192.0.2.7:40000"}})
		if out.Status != receive.Received {
			r.t.Fatalf("an arrival at %s: outcome %v (%s)", receiver, out.Status, out.Reason)
		}
	}
	r.waitEnded()
}

// corpusBytes reads corpus files.
func corpusBytes(t testing.TB, names ...string) [][]byte {
	t.Helper()
	var out [][]byte
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(corpusDir, n)) // #nosec G304 -- a test's own file names.
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
	return out
}

// sendNote archives a note through the receiver named and answers its
// rejection.
func (r *rig) sendNote(receiver string, n note) tenant.Rejection {
	r.t.Helper()
	r.archiveVia(receiver, n.b)
	list, _, err := r.p.(tenant.Rejections).ListRejections(r.ctx, master.Page{Limit: 100})
	if err != nil {
		r.t.Fatal(err)
	}
	for _, x := range list {
		if x.NoteInstanceUID == n.sop {
			return x
		}
	}
	r.t.Fatalf("no rejection was recorded for note %s", n.sop)
	return tenant.Rejection{}
}

// rejectRun is a pass's needs over the rig, its policy allowing every
// rejection.
func (r *rig) rejectRun() RejectRun {
	entry := func(method string, now time.Time) master.AuditEntry {
		a := r.audit()
		a.Method, a.Time, a.KeyID, a.LocalUser = method, now, "", "server"
		return a
	}
	return RejectRun{Store: r.p.(tenant.Rejections),
		Allows: func(context.Context, tenant.Rejection) (string, error) { return "", nil },
		Audit: func(_ tenant.Rejection, _ tenant.CorrectionTarget, now time.Time) master.AuditEntry {
			return entry("correction.rejection", now)
		},
		Done: func(_ tenant.Rejection, now time.Time) master.AuditEntry { return entry("dimse.Rejection", now) },
		Undo: func(_ tenant.Rejection, _ string, now time.Time) master.AuditEntry {
			return entry("correction.rejection_withdrawn", now)
		},
		Narrow: func(_ tenant.Rejection, _ string, now time.Time) master.AuditEntry {
			return entry("correction.rejection_narrowed", now)
		}}
}

// passes works every rejection to apply, oldest first, as the server's
// runner does (a busy one keeps the later ones from starting), then those
// whose targets wait, n times; it answers the
// rejections found busy in the last pass.
func (r *rig) passes(e *Engine, run RejectRun, n int) []string {
	r.t.Helper()
	var busy []string
	for range n {
		busy = nil
		list, err := r.p.(tenant.Rejections).RejectionsToApply(r.ctx, 100)
		if err != nil {
			r.t.Fatal(err)
		}
		waiting, err := r.p.(tenant.Rejections).RejectionsWaiting(r.ctx, "", 100)
		if err != nil {
			r.t.Fatal(err)
		}
		for _, x := range append(list, waiting...) {
			if len(busy) > 0 && x.State == tenant.RejectionApplying && x.JobID == "" {
				continue
			}
			res, err := e.RunRejection(r.ctx, run, x)
			if err != nil {
				r.t.Fatalf("a pass over rejection %s: %v", x.ID, err)
			}
			if res.Busy {
				busy = append(busy, x.ID)
			}
		}
	}
	return busy
}

// rejection reads a rejection.
func (r *rig) rejection(id string) tenant.Rejection {
	r.t.Helper()
	x, err := r.p.(tenant.Rejections).Rejection(r.ctx, id)
	if err != nil {
		r.t.Fatal(err)
	}
	return x
}

// shownUIDs returns the SOP Instance UIDs the catalog shows in the series
// at labels.
func (r *rig) shownUIDs(s tenant.CatalogSeries) map[string]bool {
	r.t.Helper()
	out := map[string]bool{}
	ins, _, err := r.p.ListHeldInstances(r.ctx, pathOf(s), master.Page{Limit: 1000})
	if fault.KindOf(err) == fault.NotFound {
		return out
	}
	if err != nil {
		r.t.Fatal(err)
	}
	for _, i := range ins {
		out[i.SOPInstanceUID] = true
	}
	return out
}

// ctFiles are the five instances of one CT series of the corpus.
var ctFiles = []string{"ct5n-2062.dcm", "ct5n-2392.dcm", "ct5n-2693.dcm", "ct5n-3023.dcm", "ct5n-3353.dcm"}

// ctRefs reads ctFiles.
func ctRefs(t *testing.T) []corpusRef {
	out := make([]corpusRef, len(ctFiles))
	for i, f := range ctFiles {
		out[i] = refOf(t, f)
	}
	return out
}

// TestRejectionNotesOfOneSeriesBothApply guards two quality notes that each
// name part of one series, and a third note of another study after them:
// the first hides its instance, the second hides the rest of the series
// (its last instance's delete, a delete of the series, standing beside the
// first note's), and the third applies too; no pass is held up, and the
// series is no longer shown.
func TestRejectionNotesOfOneSeriesBothApply(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		r.archive(append(append([]string{}, ctFiles...), "MR_small.dcm")...)
		r.noteReceiver("notes", tenant.ScopeTenant, time.Hour)
		ct, mr := ctRefs(t), refOf(t, "MR_small.dcm")
		series := r.seriesWith(5)
		e := r.engineWith(func(c *Config) { c.Now = r.clock.Now })
		run := r.rejectRun()

		a := r.sendNote("notes", noteOf(t, "113001", ct[0], ct[0]))
		r.passes(e, run, 1)
		b := r.sendNote("notes", noteOf(t, "113001", ct[0], ct[1:]...))
		c := r.sendNote("notes", noteOf(t, "113001", mr, mr))
		if busy := r.passes(e, run, 3); len(busy) > 0 {
			t.Fatalf("rejections %v still wait for the tenant's rejection job after three passes", busy)
		}
		for _, x := range []struct {
			id   string
			want int64
		}{{a.ID, 1}, {b.ID, 4}, {c.ID, 1}} {
			got := r.rejection(x.id)
			if got.State != tenant.RejectionApplied || got.Counts[tenant.RejectionTargetApplied] != x.want || got.Total() != x.want {
				t.Errorf("rejection %s is %s with %v, want applied with %d targets applied", x.id, got.State, got.Counts, x.want)
			}
		}
		if _, err := r.p.CatalogSeries(r.ctx, pathOf(series)); fault.KindOf(err) != fault.NotFound {
			t.Errorf("the CT series every instance of which two notes rejected is read as %v, want NotFound", err)
		}
		levels := map[string]int{}
		for _, id := range r.rejection(b.ID).Corrections {
			levels[r.state(id).Level]++
		}
		if levels[record.LevelInstance] != 3 || levels[record.LevelSeries] != 1 {
			t.Errorf("the second note's deletes are by level %v, want three of an instance and one of the series", levels)
		}
	})
}

// TestRejectionHeldUpGivesWay guards a note whose target another
// correction covers: it waits within the note's before-storage time, its
// rejection applied and its job ended so a later note of another study
// applies meanwhile; with no time to wait, the target is blocked at once,
// naming the correction that blocked it.
func TestRejectionHeldUpGivesWay(t *testing.T) {
	r := newRig(t, false)
	r.archive(append(append([]string{}, ctFiles...), "MR_small.dcm")...)
	r.noteReceiver("notes", tenant.ScopeTenant, time.Hour)
	r.noteReceiver("now", tenant.ScopeTenant, 0)
	ct, mr := ctRefs(t), refOf(t, "MR_small.dcm")
	series := r.seriesWith(5)
	e := r.engineWith(func(c *Config) { c.Now = r.clock.Now })
	run := r.rejectRun()
	relabel, err := e.Relabel(r.ctx, RelabelRequest{Target: tenant.CorrectionTarget{Patient: series.PatientLabel, Study: series.StudyLabel,
		Series: series.Label}, ToLabel: "renamed", Reason: "the series was named for another protocol", Audit: r.audit()})
	if err != nil {
		t.Fatal(err)
	}
	waiting := r.sendNote("notes", noteOf(t, "113001", ct[0], ct[0]))
	other := r.sendNote("notes", noteOf(t, "113001", mr, mr))
	if busy := r.passes(e, run, 2); len(busy) > 0 {
		t.Fatalf("rejections %v wait for the tenant's rejection job behind one held up", busy)
	}
	w := r.rejection(waiting.ID)
	if w.State != tenant.RejectionApplied || w.Counts[tenant.RejectionUndecided] != 1 {
		t.Errorf("the held-up rejection is %s with %v, want applied with its target still waiting", w.State, w.Counts)
	}
	if job, err := r.p.Job(r.ctx, waiting.ID); err != nil || !job.State.Ended() {
		t.Errorf("the held-up rejection's job is %+v (%v), want ended", job, err)
	}
	if o := r.rejection(other.ID); o.State != tenant.RejectionApplied || o.Counts[tenant.RejectionTargetApplied] != 1 {
		t.Errorf("the note after the held-up one is %s with %v, want applied", o.State, o.Counts)
	}
	blocked := r.sendNote("now", noteOf(t, "113001", ct[0], ct[1]))
	r.passes(e, run, 1)
	got := r.rejection(blocked.ID)
	if got.State != tenant.RejectionApplied || got.Counts[tenant.RejectionBlocked] != 1 {
		t.Fatalf("a note with no time to wait is %s with %v, want its target blocked", got.State, got.Counts)
	}
	tg, err := r.p.(tenant.Rejections).RejectionTargets(r.ctx, blocked.ID, 0, 10)
	if err != nil || len(tg) != 1 || tg[0].Correction != relabel.ID {
		t.Errorf("the blocked target is %+v (%v), want it to name the relabel %s", tg, err, relabel.ID)
	}
}

// TestRejectionRevokedBeforeArrival guards a note applied while one of its
// instances is not archived yet: once the receiver's policy no longer
// allows it, the instance that then arrives is not hidden, and its target
// ends not_found.
func TestRejectionRevokedBeforeArrival(t *testing.T) {
	r := newRig(t, false)
	r.archive(ctFiles[:4]...)
	r.noteReceiver("notes", tenant.ScopeTenant, time.Hour)
	ct := ctRefs(t)
	e := r.engineWith(func(c *Config) { c.Now = r.clock.Now })
	run := r.rejectRun()
	n := r.sendNote("notes", noteOf(t, "113001", ct[0], ct[4]))
	r.passes(e, run, 1)
	if got := r.rejection(n.ID); got.State != tenant.RejectionApplied || got.Counts[tenant.RejectionPending] != 1 {
		t.Fatalf("a note naming an instance not archived yet is %s with %v, want applied with its target pending", got.State, got.Counts)
	}
	run.Allows = func(context.Context, tenant.Rejection) (string, error) { return tenant.IgnoredRevoked, nil }
	r.archive(ctFiles[4])
	r.passes(e, run, 1)
	if got := r.rejection(n.ID); got.Counts[tenant.RejectionNotFound] != 1 || got.Counts[tenant.RejectionTargetApplied] != 0 {
		t.Errorf("a pending target whose policy was revoked before its instance arrived is %v, want not_found", got.Counts)
	}
	if shown := r.shownUIDs(r.seriesWith(5)); !shown[ct[4].sop] {
		t.Errorf("the instance that arrived after the policy was revoked is hidden; shown %v", shown)
	}
}

// TestRetentionDeletesPurgedHoldNothing guards a retention-expired note
// naming a whole series, hidden one delete per instance (the last a delete
// of the series): once every delete is purged, none names the instances,
// so a re-send of one is archived again.
func TestRetentionDeletesPurgedHoldNothing(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		r.archive(ctFiles...)
		r.noteReceiver("notes", tenant.ScopeTenant, time.Hour)
		ct := ctRefs(t)
		e := r.engineWith(func(c *Config) { c.Now = r.clock.Now })
		run := r.rejectRun()
		n := r.sendNote("notes", noteOf(t, "113039", ct[0], ct...))
		r.passes(e, run, 3)
		got := r.rejection(n.ID)
		if got.State != tenant.RejectionApplied || got.Counts[tenant.RejectionTargetApplied] != 5 {
			t.Fatalf("the retention note is %s with %v, want applied with 5 targets applied", got.State, got.Counts)
		}
		left := slices.Clone(got.Corrections)
		for round := 0; len(left) > 0 && round < 5; round++ {
			var again []string
			for _, id := range left {
				c, err := e.PurgeNow(r.ctx, id, r.audit(), nil)
				if err != nil || c.State != record.StatePurged {
					again = append(again, id)
				}
			}
			left = again
		}
		if len(left) > 0 {
			t.Fatalf("deletes %v are not purged after five rounds", left)
		}
		uids := make([]string, len(ct))
		for i, c := range ct {
			uids[i] = c.sop
		}
		m, err := r.p.(tenant.Corrections).DeletedMatches(r.ctx, tenant.DeletedProbe{Instances: uids, Series: []string{ct[0].series}})
		if err != nil {
			t.Fatal(err)
		}
		if len(m.Instances) > 0 || len(m.Series) > 0 {
			t.Errorf("after every delete of a retention note was purged, deletes still name %v and %v", m.Instances, m.Series)
		}
	})
}

// TestWithdrawalReach guards what a withdrawal note reaches, all under
// scope receiver: one of another study naming a hidden instance undoes
// nothing (other_study), nor does one of the same study through another
// receiver (other_receiver); one of the same study through the same
// receiver undoes the deletes of exactly the instances it names, the
// rejection staying applied while its other instance stays hidden, and
// undone once nothing of it is.
func TestWithdrawalReach(t *testing.T) {
	r := newRig(t, false)
	r.noteReceiver("plain", tenant.ScopeReceiver, time.Hour)
	r.noteReceiver("plain2", tenant.ScopeReceiver, time.Hour)
	r.archiveVia("plain", corpusBytes(t, append(append([]string{}, ctFiles...), "MR_small.dcm")...)...)
	ct, mr := ctRefs(t), refOf(t, "MR_small.dcm")
	series := r.seriesWith(5)
	e := r.engineWith(func(c *Config) { c.Now = r.clock.Now })
	run := r.rejectRun()
	rejected := r.sendNote("plain", noteOf(t, "113037", ct[0], ct[0], ct[1], ct[2]))
	r.passes(e, run, 1)
	if got := r.rejection(rejected.ID); got.Counts[tenant.RejectionTargetApplied] != 3 {
		t.Fatalf("the patient-safety note is %s with %v, want 3 applied", got.State, got.Counts)
	}
	hidden := func(what string, want ...bool) {
		t.Helper()
		shown := r.shownUIDs(series)
		for i, h := range want {
			if shown[ct[i].sop] == h {
				t.Errorf("%s: CT instance %d shown %v, want hidden %v", what, i, shown[ct[i].sop], h)
			}
		}
	}

	otherStudy := r.sendNote("plain", noteOf(t, "131360", mr, ct[0]))
	otherReceiver := r.sendNote("plain2", noteOf(t, "131360", ct[0], ct[1]))
	r.passes(e, run, 1)
	if got := r.rejection(otherStudy.ID); got.Counts[tenant.RejectionOtherStudy] != 1 {
		t.Errorf("a withdrawal of another study is %s with %v, want its target other_study", got.State, got.Counts)
	}
	if got := r.rejection(otherReceiver.ID); got.Counts[tenant.RejectionOtherReceiver] != 1 {
		t.Errorf("a withdrawal through another receiver is %s with %v, want its target other_receiver", got.State, got.Counts)
	}
	hidden("after withdrawals out of reach", true, true, true, false, false)
	if got := r.rejection(rejected.ID); got.State != tenant.RejectionApplied || got.Counts[tenant.RejectionTargetApplied] != 3 {
		t.Fatalf("after withdrawals out of reach the rejection is %s with %v, want applied as it was", got.State, got.Counts)
	}

	part := r.sendNote("plain", noteOf(t, "131360", ct[0], ct[0], ct[1]))
	r.passes(e, run, 1)
	if got := r.rejection(part.ID); got.Counts[tenant.RejectionTargetApplied] != 2 {
		t.Errorf("a withdrawal of two instances is %s with %v, want both applied", got.State, got.Counts)
	}
	got := r.rejection(rejected.ID)
	if got.State != tenant.RejectionApplied || got.Counts[tenant.RejectionTargetUndone] != 2 || got.Counts[tenant.RejectionTargetApplied] != 1 {
		t.Errorf("a rejection partly withdrawn is %s with %v, want applied with 2 undone and 1 applied", got.State, got.Counts)
	}
	hidden("after a partial withdrawal", false, false, true, false, false)

	r.sendNote("plain", noteOf(t, "131360", ct[0], ct[2]))
	r.passes(e, run, 1)
	if got := r.rejection(rejected.ID); got.State != tenant.RejectionUndone || got.Counts[tenant.RejectionTargetUndone] != 3 {
		t.Errorf("a rejection wholly withdrawn is %s with %v, want undone", got.State, got.Counts)
	}
	hidden("after the whole withdrawal", false, false, false, false, false)
}
