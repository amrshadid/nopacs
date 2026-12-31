// SPDX-License-Identifier: Apache-2.0

package api

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// payloadFields returns the fields of an event's payload by the name they
// are stored under, those of an embedded struct among them.
func payloadFields(v reflect.Value) map[string]reflect.Value {
	out := map[string]reflect.Value{}
	for i := range v.NumField() {
		f := v.Type().Field(i)
		if f.Anonymous {
			for name, inner := range payloadFields(v.Field(i)) {
				out[name] = inner
			}
			continue
		}
		if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "" {
			out[name] = v.Field(i)
		}
	}
	return out
}

// rowFields are the fields of a payload that name a row of the catalog by
// its stable id, each with a maker of one; a field that ends in one of
// rowLabels names a row by its label.
var (
	rowFields = map[string]func() string{
		"patient_id": tenant.NewPatientID, "from_patient_id": tenant.NewPatientID, "to_patient_id": tenant.NewPatientID,
		"study_id": tenant.NewStudyID, "series_id": tenant.NewSeriesID,
	}
	rowLabels = []string{"_label", "from_patient", "to_patient"}
)

// namesRowField says whether a payload's field names a row of the catalog.
func namesRowField(name string) bool {
	if _, ok := rowFields[name]; ok || strings.HasSuffix(name, "patient_id") || strings.HasSuffix(name, "study_id") || strings.HasSuffix(name, "series_id") {
		return true
	}
	return slices.ContainsFunc(rowLabels, func(l string) bool { return strings.HasSuffix(name, l) })
}

// TestEveryEventTypeHasAMaskedRule guards a masked key's stream against an
// event type added without a decision: every type has a rule; one whose
// payload names a row of the catalog, a reception or a quarantined file is
// never carried unjudged; each judged payload, every field that names a row
// set, names its rows to the judge (the deepest of a path, all three of a
// move), and is hidden when they have no ids, a reception's labels among
// them; and one of a receiver is hidden unless the event says the receiver
// de-identified.
func TestEveryEventTypeHasAMaskedRule(t *testing.T) {
	t.Parallel()
	for _, typ := range tenant.EventTypes() {
		rule, ok := maskedRules[typ]
		if !ok {
			t.Errorf("%s has no rule: say in maskedRules whether a masked key's stream carries it", typ)
			continue
		}
		p := tenant.NewEventPayload(typ)
		if p == nil {
			t.Errorf("%s has no payload", typ)
			continue
		}
		fields := payloadFields(reflect.ValueOf(p).Elem())
		var named []string
		for name := range fields {
			if namesRowField(name) || name == "file" || name == "reception" {
				named = append(named, name)
			}
		}
		if rule == maskedPlain && len(named) > 0 {
			t.Errorf("%s is carried unjudged, and its payload names %v", typ, named)
		}
		if rule != maskedJudged {
			continue
		}
		ids := map[string]string{}
		for name, v := range fields {
			switch id := rowFields[name]; {
			case id != nil:
				ids[name] = id()
				v.SetString(ids[name])
			case namesRowField(name):
				v.SetString("a-label")
			case name == "deidentified":
				v.SetBool(true)
			case name == "job":
				v.SetString("job1")
			case name == "level":
				v.SetString(tenant.TopicSeries)
			}
		}
		got := maskedNamesOf(p)
		if got.hidden {
			t.Errorf("%s with every row it names given its id is hidden", typ)
		}
		for _, want := range mustName(ids) {
			if !slices.Contains(got.rows, want) {
				t.Errorf("%s names the rows %v to the judge, want %s of %v among them", typ, got.rows, want, ids)
			}
		}
		if flag, ok := fields["deidentified"]; ok {
			flag.SetBool(false)
			if !maskedNamesOf(p).hidden {
				t.Errorf("%s of a receiver not known to de-identify is not hidden", typ)
			}
			flag.SetBool(true)
		}
		for name := range ids {
			fields[name].SetString("")
		}
		if len(ids) > 0 && !maskedNamesOf(p).hidden {
			t.Errorf("%s, which names rows by labels with no ids, is not hidden", typ)
		}
	}
	for typ := range maskedRules {
		if !typ.Valid() {
			t.Errorf("a rule is kept for %s, which is no event type", typ)
		}
	}
	if maskedRules["a_type_of_a_later_version"] != maskedNever {
		t.Error("an event of a type without a rule is carried")
	}
	if maskedRules[tenant.EventFilesDropped] != maskedNever {
		t.Error("files_dropped is carried: its counts are those GetRouteHits withholds from a masked key")
	}
	if !maskedNamesOf(nil).hidden {
		t.Error("an event whose payload could not be read back is carried")
	}
	move := &tenant.CatalogChanged{Kind: record.KindMove, PatientLabel: "p", StudyLabel: "s", ToLabel: "q", PatientID: tenant.NewPatientID(), StudyID: tenant.NewStudyID()}
	if !maskedNamesOf(move).hidden {
		t.Error("a move's catalog_changed, which names the patient moved to by label alone, is not hidden")
	}
}

// mustName returns the ids, of those a payload was given, its judge must be
// told: the deepest row of a path, whose place the rows above it are, and
// both patients of a move.
func mustName(ids map[string]string) []string {
	var out []string
	for _, deepest := range []string{"series_id", "study_id", "patient_id"} {
		if id, ok := ids[deepest]; ok {
			out = append(out, id)
			break
		}
	}
	for _, patient := range []string{"from_patient_id", "to_patient_id"} {
		if id, ok := ids[patient]; ok {
			out = append(out, id)
		}
	}
	return out
}

// TestAMaskedKeyIsToldNoCountOfAPatient guards what a masked key is told of a
// merge and of a correction of a whole patient: every count left out, the
// rest as it is, and the payload other streams share unchanged; a correction
// of a study keeps its count.
func TestAMaskedKeyIsToldNoCountOfAPatient(t *testing.T) {
	t.Parallel()
	merged := &tenant.PatientMerged{Correction: "c", FromPatient: "p", ToPatient: "q", Studies: 2, Series: 3, Instances: 4}
	whole := &tenant.CatalogChanged{Correction: "c", PatientLabel: "p", Instances: 5}
	study := &tenant.CatalogChanged{Correction: "c", PatientLabel: "p", StudyLabel: "s", Instances: 6}
	if got := maskedPayload(merged).(*tenant.PatientMerged); *got != (tenant.PatientMerged{Correction: "c", FromPatient: "p", ToPatient: "q"}) {
		t.Errorf("a merge is told as %+v, want it without counts", got)
	}
	if got := maskedPayload(whole).(*tenant.CatalogChanged); *got != (tenant.CatalogChanged{Correction: "c", PatientLabel: "p"}) {
		t.Errorf("a patient's correction is told as %+v, want it without its count", got)
	}
	if got := maskedPayload(study); got != tenant.EventPayload(study) {
		t.Errorf("a study's correction is told as %+v, want it as it is", got)
	}
	if merged.Studies != 2 || merged.Series != 3 || merged.Instances != 4 || whole.Instances != 5 {
		t.Errorf("the events themselves changed: %+v, %+v", merged, whole)
	}
}
