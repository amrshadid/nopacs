// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// The Clinical Trial Subject ID (PS3.3 C.7.1.3) and Clinical Trial Time
// Point ID (C.7.2.3) a site's profile writes the archive's labels into.
var (
	tagTrialSubjectID   = tag.New(0x0012, 0x0040)
	tagTrialTimePointID = tag.New(0x0012, 0x0050)
)

// setTemplateAction is a set action whose value is a template.
func setTemplateAction(tmpl string) *v1.ProfileAction {
	return &v1.ProfileAction{Kind: &v1.ProfileAction_Set{Set: &v1.SetAction{Value: &v1.SetAction_Template{Template: tmpl}}}}
}

// labelsDoc is the basic profile writing the patient label into Clinical
// Trial Subject ID and the visit into Clinical Trial Time Point ID.
func labelsDoc() *v1.ProfileDocument {
	doc := basicProfile()
	doc.Rules = append(doc.Rules,
		tightenRule("subject", "ClinicalTrialSubjectID", setTemplateAction("{label:patient}")),
		tightenRule("visit", "ClinicalTrialTimePointID", setTemplateAction("ses-{@visit:2}")))
	return doc
}

// dcmdumpValue reads one element of a file with dcmtk's dcmdump, the
// outside reader of what the archive wrote; it skips the test when dcmtk
// is not installed (NOPACS_DCMTK names its directory).
func dcmdumpValue(t *testing.T, file []byte, at string) string {
	t.Helper()
	tool := "dcmdump"
	if d := os.Getenv("NOPACS_DCMTK"); d != "" {
		tool = filepath.Join(d, "dcmdump")
	}
	if _, err := exec.LookPath(tool); err != nil {
		testkit.NoDcmtk(t, "dcmtk's dcmdump is not installed; set NOPACS_DCMTK")
	}
	path := filepath.Join(t.TempDir(), "archived.dcm")
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, tool, "+P", at, path).CombinedOutput() //nolint:gosec // G204: a test's own tool and file.
	if err != nil {
		t.Fatalf("dcmdump: %v: %s", err, out)
	}
	m := regexp.MustCompile(`\[([^\]]*)\]`).FindSubmatch(out)
	if m == nil {
		t.Fatalf("dcmdump found no value of %s: %s", at, out)
	}
	return string(m[1])
}

// TestDeidentifyingReceiverWritesTheCatalogLabels guards labels in the
// files: a receiver whose profile writes {label:patient} into Clinical
// Trial Subject ID and ses-{@visit:2} into Clinical Trial Time Point ID
// archives each file holding the patient label and the study's visit
// number the catalog holds, read back by the DICOM library and by dcmtk;
// a second study of the patient is visit 2 in the file and the catalog.
func TestDeidentifyingReceiverWritesTheCatalogLabels(t *testing.T) {
	e := newEnv(t, envOptions{deid: &deidOptions{doc: labelsDoc()}})
	first := corpus(t, "MR_small.dcm")
	second := rewrite(t, first, "", func(ds *dataset.Dataset) {
		_ = ds.SetTextValue(tag.New(0x0020, 0x000D), "UI", "1.2.826.0.1.3680043.8.498.71")
		_ = ds.SetTextValue(tag.New(0x0020, 0x000E), "UI", "1.2.826.0.1.3680043.8.498.72")
		_ = ds.SetTextValue(tag.New(0x0008, 0x0018), "UI", "1.2.826.0.1.3680043.8.498.73")
	})
	e.sendBytes(first, Received)
	e.settle(1)
	e.clock.Advance(time.Minute)
	e.sendBytes(second, Received)
	rs := e.settle(2)
	if held := e.held(); len(held) != 0 {
		t.Fatalf("held %s %v", held[0].Reason, held[0].Details)
	}
	visits := map[int64]bool{}
	for _, r := range rs {
		if !done(r) || r.Counts.FilesArchived != 1 {
			t.Fatalf("reception %s, counts %+v", r.State, r.Counts)
		}
		study, err := e.store.CatalogStudy(e.ctx, r.PatientLabel, r.StudyLabel)
		if err != nil {
			t.Fatal(err)
		}
		visits[study.VisitNumber] = true
		obj := archivedOne(t, e, r)
		subject, _ := textAt(t, obj, tagTrialSubjectID)
		point, _ := textAt(t, obj, tagTrialTimePointID)
		wantPoint := fmt.Sprintf("ses-%02d", study.VisitNumber)
		if subject != r.PatientLabel || point != wantPoint {
			t.Errorf("the file holds subject %q and time point %q; the catalog %q and %q", subject, point, r.PatientLabel, wantPoint)
		}
		if got := dcmdumpValue(t, obj, "0012,0040"); got != r.PatientLabel {
			t.Errorf("dcmdump reads Clinical Trial Subject ID %q, want %q", got, r.PatientLabel)
		}
		if got := dcmdumpValue(t, obj, "0012,0050"); got != wantPoint {
			t.Errorf("dcmdump reads Clinical Trial Time Point ID %q, want %q", got, wantPoint)
		}
	}
	if !visits[1] || !visits[2] {
		t.Errorf("the two studies of the patient are visits %v, want 1 and 2", visits)
	}
}

// labelsTrial de-identifies MR_small in memory by a profile writing the
// patient label into Clinical Trial Subject ID, with the labels given, and
// runs the real check after.
func labelsTrial(t *testing.T, labels *engine.Labels) Trial {
	t.Helper()
	en := tightenEngine(t, tenant.ProfileRef{Name: "r", Version: 1},
		tightenRule("subject", "ClinicalTrialSubjectID", setTemplateAction("{label:patient}")))
	o := TrialOptions{Keys: testDeidKeys, HeaderLimit: header.MaxHeader, Check: func(n int64) Checker { return check.New(check.Options{MaxFileBytes: n}) }}
	tr, err := TryFile(t.Context(), en, corpus(t, "MR_small.dcm"), engine.Reception{Labels: labels}, o)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// TestCheckAfterTakesAWrittenLabelForTheArchives guards the check after
// over a label a profile writes: the archive's own label (made by a keyed
// hash, as a receiver that de-identifies makes it) is no residual, and the
// file is archived holding it; a label that is the Patient ID received
// (4MR1), as a naming rule putting a value as it is would make it, is
// still found by the check after where it was written, and the file is
// held, never archived with the identifier.
func TestCheckAfterTakesAWrittenLabelForTheArchives(t *testing.T) {
	tr := labelsTrial(t, &engine.Labels{Patient: "pat-tsf7ij4iejwvlbvq", Study: "s", Series: "x", Visit: 1})
	if tr.Hold != nil || tr.Written == nil {
		t.Fatalf("the archive's label held the file: %+v", tr.Hold)
	}
	if got, _ := textAt(t, tr.Written, tagTrialSubjectID); got != "pat-tsf7ij4iejwvlbvq" {
		t.Errorf("Clinical Trial Subject ID %q", got)
	}
	tr = labelsTrial(t, &engine.Labels{Patient: "4MR1", Study: "s", Series: "x", Visit: 1})
	if tr.Hold == nil || tr.Hold.Reason != tenant.QuarantineResidualValue || tr.Hold.Details["path"] != "00120040" || tr.Written != nil {
		t.Errorf("a label that is the Patient ID received: hold %+v written %v, want held as residual_value at 00120040", tr.Hold, tr.Written != nil)
	}
	if tr.Written != nil && bytes.Contains(tr.Written, []byte("4MR1")) {
		t.Error("a file holding the Patient ID received was written")
	}
}

// labelRerunRules are the expanded rules of the version labelsTrial runs,
// in the order its engine counts them.
func labelRerunRules(t *testing.T, extra ...*v1.ProfileRule) []*v1.ExpandedRule {
	t.Helper()
	return tightenExpanded(t, tenant.ProfileRef{Name: "r", Version: 1}, extra...).GetRules()
}

// TestRerunAfterARelabelWritesTheNewLabel guards a profile re-run over a
// file archived before a relabel: the version that wrote the old label,
// run again with the catalog's labels now, writes the new label (no key is
// needed: a label template reads nothing of the file), even when the new
// label holds the old one, which was the archive's own value and is not
// searched for; a file whose label is already the catalog's is not
// rewritten; and a value older kept as received there stays searched for,
// so a new label holding it holds the file.
func TestRerunAfterARelabelWritesTheNewLabel(t *testing.T) {
	subject := tightenRule("subject", "ClinicalTrialSubjectID", setTemplateAction("{label:patient}"))
	en := tightenEngine(t, tenant.ProfileRef{Name: "r", Version: 1}, subject)
	rules := labelRerunRules(t, subject)
	archived := labelsTrial(t, &engine.Labels{Patient: "pat-old", Study: "s", Series: "x", Visit: 1}).Written
	if archived == nil {
		t.Fatal("the file was not archived")
	}
	o := tightenOptions()
	o.Rules, o.OlderRules, o.PatientLabel, o.StudyLabel, o.SeriesLabel = rules, rules, "pat-old2", "s", "x"
	got, err := TightenFile(t.Context(), en, en, archived, engine.Reception{Labels: &engine.Labels{Patient: "pat-old2", Study: "s", Series: "x", Visit: 1}}, o)
	if err != nil || got.Hold != nil || got.Written == nil {
		t.Fatalf("the re-run after a relabel: hold %+v changes %v err %v, want written", got.Hold, got.Changes, err)
	}
	if v, _ := textAt(t, got.Written, tagTrialSubjectID); v != "pat-old2" {
		t.Errorf("Clinical Trial Subject ID %q after the re-run, want the new label", v)
	}
	if len(got.Changes) != 1 || got.Changes[0].Path != "00120040" {
		t.Errorf("changes %+v, want the label alone", got.Changes)
	}
	o.PatientLabel = "pat-old"
	same, err := TightenFile(t.Context(), en, en, archived, engine.Reception{Labels: &engine.Labels{Patient: "pat-old", Study: "s", Series: "x", Visit: 1}}, o)
	if err != nil || same.Hold != nil || same.Written != nil || len(same.Changes) != 0 {
		t.Errorf("a file whose label is the catalog's: hold %+v changes %v written %v err %v, want unchanged", same.Hold, same.Changes, same.Written != nil, err)
	}

	// The older version kept a Clinical Trial Subject ID received; the newer
	// writes the label over it.
	keepSubject := tightenRule("subject", "ClinicalTrialSubjectID", keepAction)
	older := tightenEngine(t, tenant.ProfileRef{Name: "r", Version: 1}, keepSubject)
	newer := tightenEngine(t, tenant.ProfileRef{Name: "r", Version: 2}, subject)
	sponsor := rewrite(t, archivedByV1(t, older), "", func(ds *dataset.Dataset) { _ = ds.SetTextValue(tagTrialSubjectID, "LO", "SPONSOR123") })
	o = tightenOptions()
	o.Rules, o.OlderRules, o.PatientLabel = rules, labelRerunRules(t, keepSubject), "x-SPONSOR123"
	held, err := TightenFile(t.Context(), newer, older, sponsor, engine.Reception{Labels: &engine.Labels{Patient: "x-SPONSOR123", Study: "s", Series: "x", Visit: 1}}, o)
	if err != nil || held.Hold == nil || held.Hold.Reason != tenant.QuarantineResidualValue || held.Written != nil {
		t.Errorf("a label holding a value kept as received: hold %+v written %v err %v, want held", held.Hold, held.Written != nil, err)
	}
}

// TestRerunAfterARelabelWritesTheNewLabelIntoPatientID guards the Patient
// ID of a file archived before a relabel: a reception wrote the patient
// label of then into Patient ID (the version's action there removes it),
// and a re-run of the same version, which writes {label:patient} into
// Clinical Trial Subject ID, rewrites the file with the current label in
// both elements, as a reception under that version writes it now, read
// back by the DICOM library and by dcmtk; the old label leaves the file.
// The old label is not known to be the archive's own once it is not the
// current one (PS3.15 E.1 fails closed), so it stays searched for: a new
// label holding it holds the file at the patient's level, and an
// identifier left in Patient ID by hand is replaced and searched for too.
func TestRerunAfterARelabelWritesTheNewLabelIntoPatientID(t *testing.T) {
	idTag := tag.New(0x0010, 0x0020)
	subject := tightenRule("subject", "ClinicalTrialSubjectID", setTemplateAction("{label:patient}"))
	en := tightenEngine(t, tenant.ProfileRef{Name: "r", Version: 1}, subject)
	rules := labelRerunRules(t, subject)
	written := labelsTrial(t, &engine.Labels{Patient: "pat-old", Study: "s", Series: "x", Visit: 1}).Written
	if written == nil {
		t.Fatal("the file was not archived")
	}
	// The Patient ID a reception under the version writes in place of the
	// one it removes (labelPatientID).
	archived := rewrite(t, written, "", func(ds *dataset.Dataset) { _ = ds.SetTextValue(idTag, "LO", "pat-old") })
	rerun := func(patient string, file []byte) Tightened {
		t.Helper()
		o := tightenOptions()
		o.Rules, o.OlderRules, o.PatientLabel, o.StudyLabel, o.SeriesLabel = rules, rules, patient, "s", "x"
		got, err := TightenFile(t.Context(), en, en, file, engine.Reception{Labels: &engine.Labels{Patient: patient, Study: "s", Series: "x", Visit: 1}}, o)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := rerun("pat-0042", archived)
	if got.Hold != nil || got.Written == nil {
		t.Fatalf("the re-run after a relabel: hold %+v changes %v, want written", got.Hold, got.Changes)
	}
	if id, _ := textAt(t, got.Written, idTag); id != "pat-0042" {
		t.Errorf("Patient ID %q after the re-run, want the new label", id)
	}
	if v, _ := textAt(t, got.Written, tagTrialSubjectID); v != "pat-0042" {
		t.Errorf("Clinical Trial Subject ID %q after the re-run, want the new label", v)
	}
	if bytes.Contains(got.Written, []byte("pat-old")) {
		t.Error("the new revision still holds the old label")
	}
	if got := dcmdumpValue(t, got.Written, "0010,0020"); got != "pat-0042" {
		t.Errorf("dcmdump reads Patient ID %q, want pat-0042", got)
	}
	if got := dcmdumpValue(t, got.Written, "0012,0040"); got != "pat-0042" {
		t.Errorf("dcmdump reads Clinical Trial Subject ID %q, want pat-0042", got)
	}
	if same := rerun("pat-old", archived); same.Written != nil || len(same.Changes) != 0 {
		t.Errorf("a file whose labels are the catalog's: changes %v, want unchanged", same.Changes)
	}
	if held := rerun("pat-old2", archived); held.Hold == nil || held.Hold.Reason != tenant.QuarantineResidualValue ||
		held.Hold.Details["path"] != "patient" || held.Written != nil {
		t.Errorf("a new label holding the old Patient ID: hold %+v written %v, want held at the patient's level", held.Hold, held.Written != nil)
	}
	byHand := rewrite(t, written, "", func(ds *dataset.Dataset) { _ = ds.SetTextValue(idTag, "LO", keptMRN) })
	if got := rerun("pat-0042", byHand); got.Hold != nil || got.Written == nil || bytes.Contains(got.Written, []byte(keptMRN)) {
		t.Errorf("an identifier left in Patient ID: hold %+v written %v, want written without it", got.Hold, got.Written != nil)
	}
}
