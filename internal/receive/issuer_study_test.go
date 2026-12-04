// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// archivedDate returns the Study Date of the archived object of the
// instance of original UID u, and whether it is archived.
func archivedDate(t *testing.T, e *env, r tenant.Reception, u string) (string, bool) {
	t.Helper()
	obj, ok := archivedObjects(t, e, r)[remapped(u)]
	if !ok {
		return "", false
	}
	h, err := header.Read(bytes.NewReader(obj), int64(len(obj)))
	if err != nil {
		t.Fatal(err)
	}
	v, _ := h.Lookup(0x00080020)
	return v, true
}

// identifiedAs is issuedAs with the Patient ID given, so a test can send
// a file of another patient into a study.
func identifiedAs(t *testing.T, studyUID, seriesUID, instance, patientID, issuer string) []byte {
	t.Helper()
	return rewrite(t, issuedAs(t, studyUID, seriesUID, instance, issuer, "LO"), "", func(ds *dataset.Dataset) {
		ds.Remove(tag.New(0x0010, 0x0020))
		if err := ds.Add(dataelem.NewDataElement(tag.New(0x0010, 0x0020), dataelem.VR("LO"), []byte(patientID))); err != nil {
			t.Fatal(err)
		}
	})
}

// heldBy returns the held files, by their remapped SOP Instance UID.
func heldBy(e *env) map[string]tenant.QuarantinedFile {
	held := map[string]tenant.QuarantinedFile{}
	for _, q := range e.held() {
		held[q.SOPInstanceUID] = q
	}
	return held
}

// TestStudyMixingIssuersIsOnePatient guards one patient, one date shift
// per study when its files carry the issuer unevenly: a study one of whose
// series carries Issuer of Patient ID HOSP_A and the other none, of one
// Patient ID, is named from one file of one series (which one goes by the
// remapped Series Instance UIDs), and every file is archived under that
// patient with its dates shifted by that patient's one offset, whichever
// series named it; none is held.
func TestStudyMixingIssuersIsOnePatient(t *testing.T) {
	e := newEnv(t, envOptions{deid: &deidOptions{doc: shiftingProfile()}})
	const studyUID = "2.25.301"
	e.sendTo("dimse", "SCANNER",
		issuedAs(t, studyUID, "2.25.3011", "2.25.30111", "HOSP_A", "LO"),
		issuedAs(t, studyUID, "2.25.3011", "2.25.30112", "HOSP_A", "LO"),
		issuedAs(t, studyUID, "2.25.3012", "2.25.30121", "", "LO"))
	r := e.settle(1)[0]
	hospA := "pat-" + e.cfg.Hasher.Hash((naming.PatientIdentity{PatientID: issuerPatientID, Issuer: "HOSP_A"}).Key())
	none := "pat-" + e.cfg.Hasher.Hash([]byte(issuerPatientID))
	if r.PatientLabel != hospA && r.PatientLabel != none {
		t.Fatalf("the study's patient %s is neither HOSP_A's nor the Patient ID's alone", r.PatientLabel)
	}
	dates := map[string]bool{}
	for _, u := range []string{"2.25.30111", "2.25.30112", "2.25.30121"} {
		d, ok := archivedDate(t, e, r, u)
		if !ok {
			t.Errorf("%s, of the study's Patient ID, was not archived", u)
		}
		dates[d] = true
	}
	if len(dates) != 1 {
		t.Errorf("the files of the study's patient have %d date shifts, want 1: %v", len(dates), dates)
	}
	if held := heldBy(e); len(held) != 0 {
		t.Errorf("files held: %+v", held)
	}
}

// TestStudyOfAnotherPatientIsHeld guards that de-identification still
// fails closed for a file that truly names another patient in a study: a
// file of another Patient ID, and one of the same Patient ID from another
// issuer, are each held deid_failed with cause patient_mismatch, never
// archived under the study's patient; the study's own files are archived.
func TestStudyOfAnotherPatientIsHeld(t *testing.T) {
	e := newEnv(t, envOptions{deid: &deidOptions{doc: shiftingProfile()}})
	const studyUID = "2.25.302"
	// One series, so the study is named from its first file, of HOSP_A.
	e.sendTo("dimse", "SCANNER",
		identifiedAs(t, studyUID, "2.25.3021", "2.25.30211", issuerPatientID, "HOSP_A"),
		identifiedAs(t, studyUID, "2.25.3021", "2.25.30212", issuerPatientID, ""),
		identifiedAs(t, studyUID, "2.25.3021", "2.25.30213", "PAT-OTHER-2", ""),
		identifiedAs(t, studyUID, "2.25.3021", "2.25.30214", "PAT-OTHER-2", "HOSP_A"),
		identifiedAs(t, studyUID, "2.25.3021", "2.25.30215", issuerPatientID, "HOSP_B"))
	r := e.settle(1)[0]
	held := heldBy(e)
	for _, u := range []string{"2.25.30213", "2.25.30214", "2.25.30215"} {
		if _, ok := archivedDate(t, e, r, u); ok {
			t.Errorf("%s, of another patient, was archived under the study's patient", u)
		}
		if q, ok := held[remapped(u)]; !ok || q.Reason != tenant.QuarantineDeidFailed || q.Details["cause"] != patientMismatch {
			t.Errorf("%s held as %+v, want deid_failed patient_mismatch", u, q)
		}
	}
	for _, u := range []string{"2.25.30211", "2.25.30212"} {
		if _, ok := archivedDate(t, e, r, u); !ok {
			t.Errorf("%s, of the study's patient, was not archived (held: %+v)", u, held[remapped(u)])
		}
	}
	if len(held) != 3 {
		t.Errorf("%d files held, want 3", len(held))
	}
}

// TestLaterArrivalWithTheIssuerJoinsTheStudy guards a study named from a
// file with no issuer that a later reception adds a file to which names
// one, of the same Patient ID, through the same receiver: it is archived
// under the study's patient with the study's date shift, not held.
func TestLaterArrivalWithTheIssuerJoinsTheStudy(t *testing.T) {
	e := newEnv(t, envOptions{deid: &deidOptions{doc: shiftingProfile()}})
	const studyUID = "2.25.303"
	e.sendTo("dimse", "SCANNER", issuedAs(t, studyUID, "2.25.3031", "2.25.30311", "", "LO"))
	first := e.settle(1)[0]
	e.clock.Advance(time.Minute)
	e.sendTo("dimse", "SCANNER", issuedAs(t, studyUID, "2.25.3032", "2.25.30321", "HOSP_A", "LO"))
	rs := e.settle(2)
	want, ok := archivedDate(t, e, first, "2.25.30311")
	if !ok {
		t.Fatal("the first file was not archived")
	}
	for _, r := range rs {
		if r.ID == first.ID {
			continue
		}
		if !done(r) || r.PatientLabel != first.PatientLabel || r.Counts.FilesArchived != 1 {
			t.Errorf("the later arrival: %s under %s, %d archived; want done under %s", r.State, r.PatientLabel, r.Counts.FilesArchived, first.PatientLabel)
		}
		if got, ok := archivedDate(t, e, r, "2.25.30321"); !ok || got != want {
			t.Errorf("the later file's Study Date is %q (archived %v), want the study's %q", got, ok, want)
		}
	}
	if held := heldBy(e); len(held) != 0 {
		t.Errorf("files held: %+v", held)
	}
}

// TestLaterArrivalWithoutTheIssuerJoinsTheStudy guards the study's sealed
// identity: a study named from a file of HOSP_A keeps that identity, sealed,
// once its file is committed, and a later reception's file of the same
// Patient ID that names no issuer (a workstation's derived series) is
// archived under the study's patient with the study's date shift; a later
// file of another Patient ID is still held as patient_mismatch.
func TestLaterArrivalWithoutTheIssuerJoinsTheStudy(t *testing.T) {
	e := newEnv(t, envOptions{deid: &deidOptions{doc: shiftingProfile()}})
	const studyUID = "2.25.304"
	e.sendTo("dimse", "SCANNER", issuedAs(t, studyUID, "2.25.3041", "2.25.30411", "HOSP_A", "LO"))
	first := e.settle(1)[0]
	want, ok := archivedDate(t, e, first, "2.25.30411")
	if !ok {
		t.Fatal("the first file was not archived")
	}
	si, ok := e.store.(tenant.StudyIdentities)
	if !ok {
		t.Fatal("the store keeps no study identities")
	}
	sealed, found, err := si.StudyIdentity(e.ctx, remapped(studyUID), tenant.StudyIdentityNamed)
	if err != nil || !found || bytes.Contains(sealed, []byte(issuerPatientID)) || bytes.Contains(sealed, []byte("HOSP_A")) {
		t.Fatalf("the study's identity kept %v (%v), or readable in the store", found, err)
	}
	e.clock.Advance(time.Minute)
	e.sendTo("dimse", "SCANNER",
		identifiedAs(t, studyUID, "2.25.3042", "2.25.30421", issuerPatientID, ""),
		identifiedAs(t, studyUID, "2.25.3042", "2.25.30422", "PAT-OTHER-4", ""))
	var later tenant.Reception
	for _, r := range e.settle(2) {
		if r.ID != first.ID {
			later = r
		}
	}
	if got, ok := archivedDate(t, e, later, "2.25.30421"); !ok || got != want || later.PatientLabel != first.PatientLabel {
		t.Errorf("the later file without the issuer: archived %v, Study Date %q under %s; want the study's %q under %s",
			ok, got, later.PatientLabel, want, first.PatientLabel)
	}
	held := heldBy(e)
	if q, ok := held[remapped("2.25.30422")]; !ok || q.Reason != tenant.QuarantineDeidFailed || q.Details["cause"] != patientMismatch {
		t.Errorf("the later file of another Patient ID held as %+v, want deid_failed patient_mismatch", q)
	}
	if len(held) != 1 {
		t.Errorf("%d files held, want 1", len(held))
	}
}

// TestBrokenStudySealHoldsTheFile guards that a kept study identity that
// does not open is never taken: a study whose row holds bytes no seal of
// the tenant's made (written for another study, or changed since) keeps
// them, since the first writer wins, and a later file of the same Patient
// ID without the issuer is held as patient_mismatch, not archived under
// an identity read from it.
func TestBrokenStudySealHoldsTheFile(t *testing.T) {
	e := newEnv(t, envOptions{deid: &deidOptions{doc: shiftingProfile()}})
	const studyUID = "2.25.305"
	si := e.store.(tenant.StudyIdentities)
	other, err := sealStudyIdentity(testDeidKeys, remapped("2.25.999"), tenant.StudyIdentityNamed, naming.PatientIdentity{PatientID: issuerPatientID, Issuer: "HOSP_A"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := si.KeepStudyIdentity(e.ctx, remapped(studyUID), tenant.StudyIdentityNamed, other, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	e.sendTo("dimse", "SCANNER", issuedAs(t, studyUID, "2.25.3051", "2.25.30511", "HOSP_A", "LO"))
	first := e.settle(1)[0]
	e.clock.Advance(time.Minute)
	e.sendTo("dimse", "SCANNER", issuedAs(t, studyUID, "2.25.3052", "2.25.30521", "", "LO"))
	e.settle(2)
	if _, ok := archivedDate(t, e, first, "2.25.30511"); !ok {
		t.Errorf("the study's own file was not archived")
	}
	held := heldBy(e)
	if q, ok := held[remapped("2.25.30521")]; !ok || q.Reason != tenant.QuarantineDeidFailed || q.Details["cause"] != patientMismatch {
		t.Errorf("the later file held as %+v, want deid_failed patient_mismatch", q)
	}
}

// TestEngineTakesTheIdentityTheReceptionRead guards the identity the
// pipeline hands the engine: a file with no issuer through a receiver of
// namespace site-b is filed under the patient of its Patient ID in site-b,
// and its dates are shifted by exactly the offset of that identity
// (engine.ShiftDays over its key under the tenant's date key), never by the
// Patient ID alone, which an engine left to read the identity itself
// without the receiver's namespace would key on.
func TestEngineTakesTheIdentityTheReceptionRead(t *testing.T) {
	e := newEnv(t, envOptions{deid: &deidOptions{doc: shiftingProfile()}})
	if _, err := e.store.UpdateReceiver(e.ctx, tenant.Receiver{Name: "dimse", Namespace: "site-b"},
		[]tenant.ReceiverField{tenant.FieldNamespace}, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	b := issuedAs(t, "2.25.401", "2.25.4011", "2.25.40111", "", "LO")
	sent, err := header.Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	original, _ := sent.Lookup(0x00080020)
	e.clock.Advance(2 * time.Second)
	e.sendTo("dimse", "SCANNER", b)
	r := e.settle(1)[0]
	id := naming.PatientIdentity{PatientID: issuerPatientID, Namespace: "site-b"}
	if want := "pat-" + e.cfg.Hasher.Hash(id.Key()); r.PatientLabel != want {
		t.Fatalf("the patient is %s, want site-b's %s", r.PatientLabel, want)
	}
	got, ok := archivedDate(t, e, r, "2.25.40111")
	if !ok {
		t.Fatal("the file was not archived")
	}
	day, err := time.Parse("20060102", original)
	if err != nil {
		t.Fatal(err)
	}
	want := day.AddDate(0, 0, -engine.ShiftDays(testDeidKeys.Date, string(id.Key()), 365)).Format("20060102")
	alone := day.AddDate(0, 0, -engine.ShiftDays(testDeidKeys.Date, issuerPatientID, 365)).Format("20060102")
	if got != want {
		t.Errorf("the archived Study Date is %s, want %s (site-b's identity); the Patient ID alone gives %s", got, want, alone)
	}
}

// TestRelabeledStudyKeepsReceiving guards that a study whose patient
// a committed relabel renamed keeps receiving its patient's files: a later
// arrival's own patient label is the one the relabel moved away from, and
// it is archived under the new one, not held as patient_mismatch.
func TestRelabeledStudyKeepsReceiving(t *testing.T) {
	e := newEnv(t, envOptions{deid: &deidOptions{doc: shiftingProfile()}})
	const studyUID = "2.25.501"
	e.sendTo("dimse", "SCANNER", issuedAs(t, studyUID, "2.25.5011", "2.25.50111", "", "LO"))
	first := e.settle(1)[0]
	c, ok := e.store.(tenant.Corrections)
	if !ok {
		t.Fatal("the tenant store does not take corrections")
	}
	id, err := tenant.NewCorrectionID(e.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	target := tenant.CorrectionTarget{Patient: first.PatientLabel}
	if _, _, err := c.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: id, Kind: record.KindRelabel, Target: target,
		ToLabel: "pat-renamed", Reason: "the patient's code in the study", Now: e.clock.Now()}, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	seriesList, err := c.CorrectionSeries(e.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	manifests := map[string]tenant.SHA256{}
	for _, s := range seriesList {
		manifests[s.SeriesUID] = tenant.SHA256{1}
	}
	if _, err := c.CommitCorrection(e.ctx, tenant.CorrectionCommit{ID: id, Now: e.clock.Now(), Grace: time.Hour, Manifests: manifests}); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Minute)
	e.sendTo("dimse", "SCANNER", issuedAs(t, studyUID, "2.25.5012", "2.25.50121", "", "LO"))
	rs := e.settle(2)
	for _, r := range rs {
		if r.ID == first.ID {
			continue
		}
		if !done(r) || r.PatientLabel != "pat-renamed" || r.Counts.FilesArchived != 1 {
			t.Errorf("the later arrival: %s under %s, %d archived; want done under pat-renamed", r.State, r.PatientLabel, r.Counts.FilesArchived)
		}
	}
	if held := e.held(); len(held) != 0 {
		t.Errorf("files held: %+v", held)
	}
}

// ownPath returns the labels a file filed by itself under the receiver's
// rule gets for its patient, with the study and series labels given: the
// path a test hands a step that de-identifies, whose file must agree with
// its study's patient (patientAgrees).
func ownPath(tb testing.TB, e *env, rcv tenant.Receiver, body []byte, study, series string) label.Path {
	tb.Helper()
	h, err := header.Read(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		tb.Fatal(err)
	}
	rule, err := rcv.NamingRule()
	if err != nil {
		tb.Fatal(err)
	}
	patient, err := rule.PatientWithParts(h, nil, e.cfg.Hasher)
	if err != nil {
		tb.Fatal(err)
	}
	return label.Path{Patient: patient, Study: study, Series: series}
}
