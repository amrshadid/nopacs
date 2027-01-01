// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// keptMRN is an identifier as received, kept by the older version in the
// tests below.
const keptMRN = "98890234"

// archivedWithMRN is the corpus file archived by a version whose Patient
// ID holds keptMRN, an identifier as received (written by an earlier build,
// or by hand), and, when other is set, Filter Type (0018,1160) too, which no
// rule of the versions takes out.
func archivedWithMRN(t *testing.T, other bool) []byte {
	t.Helper()
	archived := archivedByV1(t, tightenEngine(t, tenant.ProfileRef{Name: "r", Version: 1}))
	return rewrite(t, archived, "", func(ds *dataset.Dataset) {
		_ = ds.SetTextValue(tag.New(0x0010, 0x0020), "LO", keptMRN)
		if other {
			_ = ds.SetTextValue(tag.New(0x0018, 0x1160), "SH", keptMRN)
		}
	})
}

// TestTightenFileSearchesAReceivedPatientIDUnderTheLabel guards PS3.15
// E.1's fail-closed rule for an archived Patient ID that is neither a hash
// the older version made nor a dummy, which the newer version empties: the
// value is taken for the identifier received, so it stays searched for even
// when the patient label written in its place holds it (a label made from
// it by a naming rule with a plain placeholder, or a patient relabeled to
// it). Filter Type, which the rewrite leaves, still holds it, so the
// file is held as a residual value and nothing is written, as a reception
// under the newer version holds it. Without that copy a label that
// holds it holds the file too (at the patient's level), and a label that
// does not lets the file be written without it.
func TestTightenFileSearchesAReceivedPatientIDUnderTheLabel(t *testing.T) {
	v1ref, v2ref := tenant.ProfileRef{Name: "r", Version: 1}, tenant.ProfileRef{Name: "r", Version: 2}
	older := tightenEngine(t, v1ref, tightenRule("id", "PatientID", keepAction))
	newer := tightenEngine(t, v2ref, tightenRule("id", "PatientID", emptyAction))
	archived := archivedWithMRN(t, true)
	for _, lbl := range []string{"mrn-" + keptMRN, "pat-7"} {
		got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, keyedOptions(lbl))
		if err != nil || got.Hold == nil || got.Hold.Reason != tenant.QuarantineResidualValue || got.Written != nil {
			t.Errorf("label %q: hold %+v written %v (still holding the identifier %v) err %v, want held as %s", lbl, got.Hold,
				got.Written != nil, bytes.Contains(got.Written, []byte(keptMRN)), err, tenant.QuarantineResidualValue)
		}
	}
	alone := archivedWithMRN(t, false)
	got, err := TightenFile(t.Context(), newer, older, alone, engine.Reception{}, keyedOptions("mrn-"+keptMRN))
	if err != nil || got.Hold == nil || got.Hold.Reason != tenant.QuarantineResidualValue || got.Hold.Details["path"] != "patient" || got.Written != nil {
		t.Errorf("a label holding the identifier: hold %+v written %v err %v, want held at the patient's level", got.Hold, got.Written != nil, err)
	}
	got, err = TightenFile(t.Context(), newer, older, alone, engine.Reception{}, keyedOptions("pat-7"))
	if err != nil || got.Hold != nil || got.Written == nil {
		t.Fatalf("the identifier taken out under another label: hold %+v err %v", got.Hold, err)
	}
	if id, _ := textAt(t, got.Written, tag.New(0x0010, 0x0020)); id != "pat-7" || bytes.Contains(got.Written, []byte(keptMRN)) {
		t.Errorf("the new revision's Patient ID is %q, the identifier received left in it %v", id, bytes.Contains(got.Written, []byte(keptMRN)))
	}
}

// TestTightenFileTakesOutOtherPatientIDsLeft guards an identifier an earlier
// build left in Other Patient IDs (0010,1000), which every version takes out
// (PS3.15 Table E.1-1) whatever its rule says: a re-run takes it out with the
// one in Patient ID, and the file is written holding neither.
func TestTightenFileTakesOutOtherPatientIDsLeft(t *testing.T) {
	keepID := tightenRule("id", "OtherPatientIDs", keepAction)
	older, newer := tightenEngine(t, tenant.ProfileRef{Name: "r", Version: 1}, keepID), tightenEngine(t, tenant.ProfileRef{Name: "r", Version: 2}, keepID)
	archived := rewrite(t, archivedWithMRN(t, false), "", func(ds *dataset.Dataset) { _ = ds.SetTextValue(tag.New(0x0010, 0x1000), "LO", keptMRN) })
	got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, keyedOptions("pat-7"))
	if err != nil || got.Hold != nil || got.Written == nil || bytes.Contains(got.Written, []byte(keptMRN)) {
		t.Fatalf("hold %+v written %v err %v, want the identifier out of both elements", got.Hold, got.Written != nil, err)
	}
	if id, _ := textAt(t, got.Written, tag.New(0x0010, 0x0020)); id != "pat-7" {
		t.Errorf("the Patient ID is %q, want the label", id)
	}
}

// TestTightenFileHoldsALabelThatIsTheIdentifierReceived guards PS3.15 E.1's
// fail-closed rule when the patient label is exactly an archived Patient ID
// the archive did not write: the older version replaces Patient ID by a
// constant, so a reception under it never writes the label there, yet the
// file holds an identifier as received (left by an earlier build or by
// hand), and the patient was relabeled to that identifier. The label written
// in the Patient ID's place then equals the value it replaces, which is no
// proof the archive wrote it: the newer version's change is kept, the
// identifier is searched for in the labels, and the file is held as a
// residual value at the patient's level with nothing written, a copy left in
// another element or not, as a reception under the newer version holds it. A
// constant archived where the older version writes it, under another label,
// is the archive's own and is replaced by the label.
func TestTightenFileHoldsALabelThatIsTheIdentifierReceived(t *testing.T) {
	v1ref, v2ref := tenant.ProfileRef{Name: "r", Version: 1}, tenant.ProfileRef{Name: "r", Version: 2}
	replaceAnon := &v1.ProfileAction{Kind: &v1.ProfileAction_Replace{Replace: &v1.ReplaceAction{Value: &v1.ReplaceAction_Constant{Constant: "ANON"}}}}
	older := tightenEngine(t, v1ref, tightenRule("id", "PatientID", replaceAnon))
	for _, newerID := range []struct {
		name   string
		action *v1.ProfileAction
	}{{"empty", emptyAction}, {"remove", removeAction}} {
		newer := tightenEngine(t, v2ref, tightenRule("id", "PatientID", newerID.action))
		for _, other := range []bool{false, true} {
			got, err := TightenFile(t.Context(), newer, older, archivedWithMRN(t, other), engine.Reception{}, keyedOptions(keptMRN))
			if err != nil || got.Hold == nil || got.Hold.Reason != tenant.QuarantineResidualValue || got.Hold.Details["path"] != "patient" || got.Written != nil {
				t.Errorf("newer %s, a copy %v: hold %+v changes %v written %v (holding the identifier %v) err %v, want held at the patient's level",
					newerID.name, other, got.Hold, got.Changes, got.Written != nil, bytes.Contains(got.Written, []byte(keptMRN)), err)
			}
		}
		archived := rewrite(t, archivedByV1(t, older), "", func(ds *dataset.Dataset) { _ = ds.SetTextValue(tag.New(0x0010, 0x0020), "LO", "ANON") })
		got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, keyedOptions("pat-7"))
		if err != nil || got.Hold != nil || got.Written == nil {
			t.Fatalf("newer %s over the older version's constant: hold %+v err %v, want written", newerID.name, got.Hold, err)
		}
		if id, _ := textAt(t, got.Written, tag.New(0x0010, 0x0020)); id != "pat-7" {
			t.Errorf("newer %s over the older version's constant: Patient ID %q, want the label", newerID.name, id)
		}
	}
}

// TestTightenFileSearchesTheLabels guards that a re-run searches the
// series' labels for the values it takes out, as a reception searches the
// labels it makes: a study label that holds a value the newer version
// removes would carry it into every path and answer, so the file is held
// as a residual value at the study's level, though the file written would
// not hold it.
func TestTightenFileSearchesTheLabels(t *testing.T) {
	older := tightenEngine(t, tenant.ProfileRef{Name: "r", Version: 1}, tightenRule("st", "StationName", keepAction))
	newer := tightenEngine(t, tenant.ProfileRef{Name: "r", Version: 2}, tightenRule("st", "StationName", removeAction))
	archived := rewrite(t, archivedByV1(t, older), "", func(ds *dataset.Dataset) { _ = ds.SetTextValue(tag.New(0x0008, 0x1010), "SH", "STA7781") })
	o := keyedOptions("pat-7")
	o.StudyLabel, o.SeriesLabel = "stu-sta7781", "ser-1"
	got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, o)
	if err != nil || got.Hold == nil || got.Hold.Reason != tenant.QuarantineResidualValue || got.Hold.Details["path"] != "study" || got.Written != nil {
		t.Fatalf("a study label holding a removed value: hold %+v written %v err %v", got.Hold, got.Written != nil, err)
	}
	o.StudyLabel = "stu-1"
	if got, err = TightenFile(t.Context(), newer, older, archived, engine.Reception{}, o); err != nil || got.Hold != nil || got.Written == nil {
		t.Fatalf("labels holding nothing removed: hold %+v err %v", got.Hold, err)
	}
}

// templateAction replaces an element by a template.
func templateAction(tmpl string) *v1.ProfileAction {
	return &v1.ProfileAction{Kind: &v1.ProfileAction_Replace{Replace: &v1.ReplaceAction{Value: &v1.ReplaceAction_Template{Template: tmpl}}}}
}

// TestTightenFileHoldsATemplateTheArchiveCannotGive guards that a replace
// by a template is not counted as free of keys: its placeholders are keyed
// hashes of values as received, so the re-run writes it only with the
// tenant's keys and when every placeholder reads an element the older
// version kept as received. A placeholder over an element the older version
// replaced, or over the Patient ID (hashed with the patient's identity),
// holds the file as needing the original; without the tenant's keys, or
// without the newer version's rules to tell a template from a constant, so
// does every template; a constant is written.
func TestTightenFileHoldsATemplateTheArchiveCannotGive(t *testing.T) {
	v1ref, v2ref := tenant.ProfileRef{Name: "r", Version: 1}, tenant.ProfileRef{Name: "r", Version: 2}
	replaceX := &v1.ProfileAction{Kind: &v1.ProfileAction_Replace{Replace: &v1.ReplaceAction{Value: &v1.ReplaceAction_Constant{Constant: "X"}}}}
	keepFilter := tightenRule("filter", "FilterType", keepAction)
	cases := []struct {
		name         string
		older, newer []*v1.ProfileRule
		unkeyed      bool
		noRules      bool
		written      bool
	}{
		{"a placeholder over a kept value", []*v1.ProfileRule{keepFilter, tightenRule("st", "StationName", keepAction)},
			[]*v1.ProfileRule{tightenRule("filter", "FilterType", templateAction("{#StationName}")), tightenRule("st", "StationName", keepAction)},
			false, false, true},
		{"the same without the tenant's keys", []*v1.ProfileRule{keepFilter, tightenRule("st", "StationName", keepAction)},
			[]*v1.ProfileRule{tightenRule("filter", "FilterType", templateAction("{#StationName}")), tightenRule("st", "StationName", keepAction)},
			true, false, false},
		{"the same without the newer version's rules", []*v1.ProfileRule{keepFilter, tightenRule("st", "StationName", keepAction)},
			[]*v1.ProfileRule{tightenRule("filter", "FilterType", templateAction("{#StationName}")), tightenRule("st", "StationName", keepAction)},
			false, true, false},
		{"a placeholder over a replaced value", []*v1.ProfileRule{keepFilter, tightenRule("st", "StationName", replaceX)},
			[]*v1.ProfileRule{tightenRule("filter", "FilterType", templateAction("{#StationName}")), tightenRule("st", "StationName", replaceX)},
			false, false, false},
		{"a placeholder over the Patient ID", []*v1.ProfileRule{keepFilter, tightenRule("id", "PatientID", keepAction)},
			[]*v1.ProfileRule{tightenRule("filter", "FilterType", templateAction("{#PatientID}")), tightenRule("id", "PatientID", keepAction)},
			false, false, false},
		{"a constant", []*v1.ProfileRule{keepFilter}, []*v1.ProfileRule{tightenRule("filter", "FilterType", replaceX)}, false, false, true},
	}
	for _, c := range cases {
		older := tightenEngine(t, v1ref, c.older...)
		newer := tightenEngine(t, v2ref, c.newer...)
		archived := archivedByV1(t, tightenEngine(t, v1ref))
		archived = rewrite(t, archived, "", func(ds *dataset.Dataset) {
			_ = ds.SetTextValue(tag.New(0x0008, 0x1010), "SH", "STA-7")
			_ = ds.SetTextValue(tag.New(0x0010, 0x0020), "LO", keptMRN)
		})
		filter, _ := textAt(t, archived, tag.New(0x0018, 0x1160))
		o := keyedOptions("")
		o.Keyed = !c.unkeyed
		if !c.noRules {
			o.Rules = tightenExpanded(t, v2ref, c.newer...).GetRules()
		}
		got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, o)
		switch {
		case err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.written && (got.Hold != nil || got.Written == nil):
			t.Errorf("%s: hold %+v, want written", c.name, got.Hold)
		case c.written:
			if now, _ := textAt(t, got.Written, tag.New(0x0018, 0x1160)); now == "" || now == filter {
				t.Errorf("%s: Filter Type is %q, was %q", c.name, now, filter)
			}
		case got.Hold == nil || got.Hold.Details["cause"] != TightenNeedsOriginal || got.Written != nil:
			t.Errorf("%s: hold %+v written %v, want held as %s", c.name, got.Hold, got.Written != nil, TightenNeedsOriginal)
		}
	}
}
