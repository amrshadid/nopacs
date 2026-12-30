// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// The tags a result of the join tests sets.
var (
	tagStudyUID        = tag.New(0x0020, 0x000D)
	tagSeriesUID       = tag.New(0x0020, 0x000E)
	tagSOPInstanceUID  = tag.New(0x0008, 0x0018)
	tagPatientName     = tag.New(0x0010, 0x0010)
	tagPatientID       = tag.New(0x0010, 0x0020)
	tagStudyDate       = tag.New(0x0008, 0x0020)
	tagInstitutionName = tag.New(0x0008, 0x0080)
	tagAccession       = tag.New(0x0008, 0x0050)
	tagSourceImageSeq  = tag.New(0x0008, 0x2112)
	tagRefSeriesSeq    = tag.New(0x0008, 0x1115)
	tagRefSOPInstance  = tag.New(0x0008, 0x1155)
	tagRefSOPClass     = tag.New(0x0008, 0x1150)
	tagOtherUIDsSeq    = tag.New(0x0040, 0xA730) // Content Sequence, an SR's
	tagUIDValue        = tag.New(0x0040, 0xA124)
)

// The UIDs an application gives its result in these tests: its own series
// and instance, under a root of no study the corpus holds.
const (
	resultSeries   = "1.2.826.0.1.3680043.10.999.1"
	resultInstance = "1.2.826.0.1.3680043.10.999.2"
)

// rawStudyFile is a corpus file of a study of its own, which the join tests
// archive as received.
const rawStudyFile = "MR_small.dcm"

// joinOptions are a receiver's de-identification for results: the basic
// profile of the other tests, keeping the sequences a result references its
// source by (Source Image Sequence, which the basic profile removes, and an
// SR's Content Sequence), whose UIDs its rules then remap or the join keeps,
// as a site's profile for results would.
func joinOptions() envOptions {
	doc := basicProfile()
	keep := &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}
	for _, k := range []string{"SourceImageSequence", "ContentSequence"} {
		doc.Rules = append(doc.Rules, &v1.ProfileRule{Name: "keep-" + strings.ToLower(k),
			Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: k}}, Action: keep})
	}
	// A study's date shifted rather than emptied, and its accession number
	// kept, so a result's own value of either differs from the archive's.
	doc.Rules = append(doc.Rules,
		&v1.ProfileRule{Name: "shift-study-date", Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "StudyDate"}}, Action: shiftAction},
		&v1.ProfileRule{Name: "keep-accession", Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "AccessionNumber"}}, Action: keep})
	return envOptions{deid: &deidOptions{doc: doc}}
}

// archivedSource is what a de-identified study the join tests archive
// first holds, as the archive gave it.
type archivedSource struct {
	study, series, instance, frame string
	ds                             *dataset.Dataset
}

// archiveSource sends the first CT of the corpus study to the env's
// receiver, which de-identifies, waits for its reception and returns the
// archive's UIDs of it and its stored data set.
func archiveSource(t *testing.T, e *env) archivedSource {
	t.Helper()
	e.send(studyFiles[0])
	e.settle(1)
	_, _, in := fileUIDs(t, corpus(t, studyFiles[0]))
	got, ok := e.archivedFiles()[remapped(in)]
	if !ok {
		t.Fatal("the source instance is not archived under its remapped UID")
	}
	return archivedSource{
		study: dsUID(got.ds, dsStudyUID), series: dsUID(got.ds, dsSeriesUID), instance: remapped(in),
		frame: dsUID(got.ds, tagFrameOfReference), ds: got.ds,
	}
}

// setJoin makes the env's receiver join results to archived studies, with
// mode for a file that names none, and lets the pipeline see it.
func (e *env) setJoin(on bool, mode tenant.JoinUnknownMode) {
	e.t.Helper()
	if _, err := e.store.UpdateReceiver(e.ctx, tenant.Receiver{Name: "dimse", JoinArchived: on, JoinUnknown: mode},
		[]tenant.ReceiverField{tenant.FieldJoinArchived, tenant.FieldJoinUnknown}, t0, e.audit(), nil); err != nil {
		e.t.Fatal(err)
	}
	e.clock.Advance(2 * time.Second)
}

// resultOf returns a synthetic result an application made of src: another
// corpus CT given src's study and frame of reference, a series and an
// instance of its own, a Source Image Sequence and a Referenced Series
// Sequence naming src's instance and series, and the patient's name and
// identifier and an institution the application wrote into it. change, when
// set, changes it further.
func resultOf(t *testing.T, src archivedSource, change func(ds *dataset.Dataset)) []byte {
	t.Helper()
	return rewrite(t, corpus(t, studyFiles[1]), "", func(ds *dataset.Dataset) {
		set := func(tg tag.Tag, vr dataelem.VR, v string) {
			ds.Remove(tg)
			if err := ds.Add(dataelem.NewDataElement(tg, vr, []byte(v))); err != nil {
				t.Fatal(err)
			}
		}
		set(tagStudyUID, dataelem.UI, src.study)
		set(tagSeriesUID, dataelem.UI, resultSeries)
		set(tagSOPInstanceUID, dataelem.UI, resultInstance)
		set(tagFrameOfReference, dataelem.UI, src.frame)
		set(tagPatientName, dataelem.PN, "App^Written")
		set(tagPatientID, dataelem.LO, "APP-0001")
		set(tagInstitutionName, dataelem.LO, "Results Hospital")
		// The study's date as the application read it from the archive:
		// shifted once already.
		set(tagStudyDate, dataelem.DA, textOf(src.ds, tagStudyDate))
		set(tagAccession, dataelem.SH, "APP-ACC")
		image := dataset.NewDataset()
		_ = image.SetTextValue(tagRefSOPClass, dataelem.UI, "1.2.840.10008.5.1.4.1.1.2")
		_ = image.SetTextValue(tagRefSOPInstance, dataelem.UI, src.instance)
		if err := ds.SetSequence(tagSourceImageSeq, image); err != nil {
			t.Fatal(err)
		}
		series := dataset.NewDataset()
		_ = series.SetTextValue(tagSeriesUID, dataelem.UI, src.series)
		if err := ds.SetSequence(tagRefSeriesSeq, series); err != nil {
			t.Fatal(err)
		}
		if change != nil {
			change(ds)
		}
	})
}

// firstItemUID returns the UI value at t of the first item of the sequence
// at seq in ds, "" when there is none.
func firstItemUID(ds *dataset.Dataset, seq, t tag.Tag) string {
	elem, ok := ds.Get(seq)
	if !ok {
		return ""
	}
	s, ok := elem.GetValue().(*sequence.Sequence)
	if !ok || len(s.Items()) == 0 {
		return ""
	}
	item, ok := s.Items()[0].(*dataset.Dataset)
	if !ok {
		return ""
	}
	return dsUID(item, t)
}

// joinedReception returns the reception of the env that joined a file, or
// fails.
func joinedReception(t *testing.T, e *env) tenant.Reception {
	t.Helper()
	for _, r := range e.receptions() {
		if r.Joined.Files > 0 {
			return r
		}
	}
	t.Fatal("no reception records a file joined")
	return tenant.Reception{}
}

// TestResultJoinsItsArchivedStudy guards a receiver that joins results: a
// result naming a de-identified archived study is filed in it, its Study
// Instance UID, Frame of Reference UID, Source Image Sequence and
// Referenced Series Sequence holding the archive's UIDs as they are; its
// own series and instance remapped; the patient's name and identifier the
// application wrote replaced by the archive's (the Patient ID its label),
// the Study Date the archive's (shifted once, not again); an institution it
// added removed by the profile; the reception recording one file joined
// and its UIDs kept as a count; and the study holding both instances.
func TestResultJoinsItsArchivedStudy(t *testing.T) {
	e := newEnv(t, joinOptions())
	src := archiveSource(t, e)
	e.setJoin(true, tenant.JoinUnknownRefuse)
	e.sendBytes(resultOf(t, src, nil), Received)
	e.settle(2)
	got, ok := e.archivedFiles()[remapped(resultInstance)]
	if !ok {
		t.Fatal("the result is not archived under its remapped SOP Instance UID")
	}
	ds := got.ds
	for _, c := range []struct{ what, got, want string }{
		{"Study Instance UID", dsUID(ds, dsStudyUID), src.study},
		{"Frame of Reference UID", dsUID(ds, tagFrameOfReference), src.frame},
		{"Source Image Sequence", firstItemUID(ds, tagSourceImageSeq, tagRefSOPInstance), src.instance},
		{"Referenced Series Sequence", firstItemUID(ds, tagRefSeriesSeq, tagSeriesUID), src.series},
		{"Series Instance UID", dsUID(ds, dsSeriesUID), remapped(resultSeries)},
		{"Patient's Name", textOf(ds, tagPatientName), textOf(src.ds, tagPatientName)},
		{"Patient ID", textOf(ds, tagPatientID), textOf(src.ds, tagPatientID)},
		{"Study Date", textOf(ds, tagStudyDate), textOf(src.ds, tagStudyDate)},
		{"Institution Name", textOf(ds, tagInstitutionName), ""},
		{"Accession Number", textOf(ds, tagAccession), textOf(src.ds, tagAccession)},
	} {
		if c.got != c.want {
			t.Errorf("%s is %q, want %q", c.what, c.got, c.want)
		}
	}
	r := joinedReception(t, e)
	if r.StudyUID != src.study || r.Joined.Files != 1 || r.Joined.UIDsKept < 4 {
		t.Errorf("the joining reception is of study %s with joined %+v, want the source's with one file and at least four UIDs kept",
			r.StudyUID, r.Joined)
	}
	if r.PatientLabel != textOf(src.ds, tagPatientID) {
		t.Errorf("the result is filed under patient %q, want the source's %q", r.PatientLabel, textOf(src.ds, tagPatientID))
	}
	if n := len(e.archivedFiles()); n != 2 {
		t.Errorf("the archive holds %d instances, want the source and its result", n)
	}
	pydicomSeesTheJoin(t, e.archivedFiles()[src.instance].raw, got.raw, r.PatientLabel)
}

// pydicomSeesTheJoin hands the archived source and its joined result to
// pydicom (scripts/check/join-pydicom.py), when deidPythonEnv names the
// Python: the result's study and frame of reference must be the source's,
// its references must name the source's instance and series, its Patient ID
// must be the label, and no value the application added may be left.
func pydicomSeesTheJoin(t *testing.T, source, result []byte, label string) {
	t.Helper()
	py, asked := os.LookupEnv(deidPythonEnv)
	if !asked {
		testkit.PartLeftOut(t, "the outside check is skipped; set "+deidPythonEnv)
		return
	}
	dir := t.TempDir()
	sp, rp := filepath.Join(dir, "source.dcm"), filepath.Join(dir, "result.dcm")
	for p, b := range map[string][]byte{sp: source, rp: result} {
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	spec, err := json.Marshal(map[string]any{"source": sp, "result": rp, "patient_label": label,
		"added": []string{"App^Written", "APP-0001", "Results Hospital", "APP-ACC"}})
	if err != nil {
		t.Fatal(err)
	}
	sf := filepath.Join(dir, "join.json")
	if err := os.WriteFile(sf, spec, 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join("..", "..", "scripts", "check", "join-pydicom.py")
	out, err := exec.CommandContext(t.Context(), py, "-I", script, "check", sf).CombinedOutput() // #nosec G204 G702 -- the operator's interpreter and the test's own files.
	t.Logf("pydicom: %s", out)
	if err != nil || !strings.Contains(string(out), "joined result: 0 differences") {
		t.Fatalf("pydicom does not see the result joined: %v", err)
	}
}

// TestJoinKeepsNoUIDItCannotVouchFor guards what a joined result keeps: a
// reference to an instance archived as received, and one to a UID the
// tenant does not hold (another tenant's, or none's), are remapped like any
// other UID, never kept, while the result still joins its de-identified
// study.
func TestJoinKeepsNoUIDItCannotVouchFor(t *testing.T) {
	e := newEnv(t, joinOptions())
	src := archiveSource(t, e)
	e.addRawReceiver()
	raw := corpus(t, rawStudyFile)
	out := e.p.Accept(e.ctx, Arrival{Receiver: "raw", Body: bytesReader(raw), Caller: tenant.Caller{CallingAETitle: "SCANNER", Address: "192.0.2.7:40000"}})
	if out.Status != Received {
		t.Fatalf("the file as received: %v (%s)", out.Status, out.Reason)
	}
	e.settle(2)
	_, _, rawInstance := fileUIDs(t, raw)
	const elsewhere = "1.2.826.0.1.3680043.10.999.77"
	e.setJoin(true, tenant.JoinUnknownRefuse)
	e.sendBytes(resultOf(t, src, func(ds *dataset.Dataset) {
		items := []*dataset.Dataset{}
		for _, u := range []string{rawInstance, elsewhere} {
			item := dataset.NewDataset()
			_ = item.SetTextValue(tagUIDValue, dataelem.UI, u)
			items = append(items, item)
		}
		if err := ds.SetSequence(tagOtherUIDsSeq, items...); err != nil {
			t.Fatal(err)
		}
	}), Received)
	e.settle(3)
	got, ok := e.archivedFiles()[remapped(resultInstance)]
	if !ok {
		t.Fatal("the result is not archived")
	}
	elem, _ := got.ds.Get(tagOtherUIDsSeq)
	s, _ := elem.GetValue().(*sequence.Sequence)
	if s == nil || len(s.Items()) != 2 {
		t.Fatal("the result's sequence of UIDs is gone")
	}
	for i, want := range []string{remapped(rawInstance), remapped(elsewhere)} {
		item, _ := s.Items()[i].(*dataset.Dataset)
		if v := dsUID(item, tagUIDValue); v != want {
			t.Errorf("UID %d of the result is %s, want its remapping %s", i, v, want)
		}
	}
	if dsUID(got.ds, dsStudyUID) != src.study {
		t.Error("the result did not join its study")
	}
}

// heldJoin returns the cause of the one join_refused record, or fails.
func heldJoin(t *testing.T, e *env) string {
	t.Helper()
	var cause string
	e.waitFor("a join_refused hold", time.Second, func() bool {
		for _, q := range e.held() {
			if q.Reason == tenant.QuarantineJoinRefused {
				cause = q.Details["cause"]
				return true
			}
		}
		return false
	})
	return cause
}

// TestJoinRefusesWhatNamesNoArchivedStudy guards the files a receiver that
// joins refuses at once, its sender told Failed and the file held with its
// bytes (join_refused, with its cause): a result naming a study the tenant
// does not hold, one naming a study archived as received (which a key that
// sees only de-identified data cannot read either), and one replaying the
// SOP Instance UID of an instance the study holds.
func TestJoinRefusesWhatNamesNoArchivedStudy(t *testing.T) {
	for _, c := range []struct {
		name, cause string
		change      func(t *testing.T, e *env, src archivedSource) func(ds *dataset.Dataset)
	}{
		{"unknown study", tenant.JoinRefusedStudyUnknown, func(*testing.T, *env, archivedSource) func(ds *dataset.Dataset) {
			return func(ds *dataset.Dataset) {
				_ = ds.SetTextValue(tagStudyUID, dataelem.UI, "1.2.826.0.1.3680043.10.999.50")
			}
		}},
		{"study archived as received", tenant.JoinRefusedStudyAsReceived, func(t *testing.T, e *env, _ archivedSource) func(ds *dataset.Dataset) {
			e.addRawReceiver()
			raw := corpus(t, rawStudyFile)
			if out := e.p.Accept(e.ctx, Arrival{Receiver: "raw", Body: bytesReader(raw)}); out.Status != Received {
				t.Fatalf("the file as received: %v", out.Status)
			}
			e.settle(2)
			rawStudy, _, _ := fileUIDs(t, raw)
			return func(ds *dataset.Dataset) { _ = ds.SetTextValue(tagStudyUID, dataelem.UI, rawStudy) }
		}},
		{"replayed instance", tenant.JoinRefusedInstanceExists, func(_ *testing.T, _ *env, src archivedSource) func(ds *dataset.Dataset) {
			return func(ds *dataset.Dataset) { _ = ds.SetTextValue(tagSOPInstanceUID, dataelem.UI, src.instance) }
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, joinOptions())
			src := archiveSource(t, e)
			change := c.change(t, e, src)
			e.setJoin(true, tenant.JoinUnknownRefuse)
			out := e.sendBytes(resultOf(t, src, change), Failed)
			if out.Reason != ReasonJoinRefused {
				t.Errorf("the sender is told %q, want %q", out.Reason, ReasonJoinRefused)
			}
			if got := heldJoin(t, e); got != c.cause {
				t.Errorf("held with cause %q, want %q", got, c.cause)
			}
		})
	}
}

// TestJoinFilesAnUnknownStudyAsNewUnderNewStudy guards join_unknown
// new_study: a result naming a study the tenant does not hold is received
// and filed as a new study under its remapped UIDs, as at a receiver that
// does not join, and nothing is held.
func TestJoinFilesAnUnknownStudyAsNewUnderNewStudy(t *testing.T) {
	e := newEnv(t, joinOptions())
	src := archiveSource(t, e)
	e.setJoin(true, tenant.JoinUnknownNewStudy)
	const other = "1.2.826.0.1.3680043.10.999.51"
	e.sendBytes(resultOf(t, src, func(ds *dataset.Dataset) { _ = ds.SetTextValue(tagStudyUID, dataelem.UI, other) }), Received)
	e.settle(2)
	got, ok := e.archivedFiles()[remapped(resultInstance)]
	if !ok {
		t.Fatal("the result is not archived")
	}
	if v := dsUID(got.ds, dsStudyUID); v != remapped(other) {
		t.Errorf("the result's study is %s, want the remapping of its own", v)
	}
	for _, q := range e.held() {
		t.Errorf("a file is held: %s %v", q.Reason, q.Details)
	}
}

// TestJoinHoldsAResultOfTooManyUIDs guards the bound of the look-up: a
// result holding more distinct UIDs than one look-up takes is held
// (join_refused, too_many_uids), never joined in part.
func TestJoinHoldsAResultOfTooManyUIDs(t *testing.T) {
	e := newEnv(t, joinOptions())
	src := archiveSource(t, e)
	e.setJoin(true, tenant.JoinUnknownRefuse)
	e.sendBytes(resultOf(t, src, func(ds *dataset.Dataset) {
		items := make([]*dataset.Dataset, 0, tenant.MaxArchivedLookup)
		for i := range tenant.MaxArchivedLookup {
			item := dataset.NewDataset()
			_ = item.SetTextValue(tagUIDValue, dataelem.UI, fmt.Sprintf("1.2.826.0.1.3680043.10.998.%d", i+1))
			items = append(items, item)
		}
		if err := ds.SetSequence(tagOtherUIDsSeq, items...); err != nil {
			t.Fatal(err)
		}
	}), Received)
	if got := heldJoin(t, e); got != tenant.JoinRefusedTooManyUIDs {
		t.Errorf("held with cause %q, want %q", got, tenant.JoinRefusedTooManyUIDs)
	}
	if _, ok := e.archivedFiles()[remapped(resultInstance)]; ok {
		t.Error("a result of too many UIDs was archived")
	}
}

// TestReceiverThatDoesNotJoinRemapsAResult guards that the join is the
// receiver's choice: with it off, a result naming an archived study is
// filed as a new study, every UID remapped, as before.
func TestReceiverThatDoesNotJoinRemapsAResult(t *testing.T) {
	e := newEnv(t, joinOptions())
	src := archiveSource(t, e)
	e.sendBytes(resultOf(t, src, nil), Received)
	e.settle(2)
	got, ok := e.archivedFiles()[remapped(resultInstance)]
	if !ok {
		t.Fatal("the result is not archived")
	}
	if v := dsUID(got.ds, dsStudyUID); v != remapped(src.study) {
		t.Errorf("the result's study is %s, want the remapping of the UID it named", v)
	}
}
