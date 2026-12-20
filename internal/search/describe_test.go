// SPDX-License-Identifier: Apache-2.0

package search

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/query"
)

// TestDescriptionsCoverTheRegistry guards that every field a search can name
// is described once, in plain words and with an example a condition can
// carry: the field is one the registry holds, the text is one line that ends
// with a full stop, the kind is one the contract lists and matches the
// column's type, and the example is read by the condition language as a
// value of that kind in a comparison of the field.
func TestDescriptionsCoverTheRegistry(t *testing.T) {
	kinds := []string{KindText, KindCode, KindPersonName, KindNumber, KindDate, KindTime, KindDateTime, KindUID}
	seen := map[string]bool{}
	for _, d := range Descriptions() {
		if seen[d.Field] {
			t.Errorf("%s is described twice", d.Field)
		}
		seen[d.Field] = true
		f, err := query.ParseField(d.Field)
		if err != nil {
			t.Errorf("%s is not a field: %v", d.Field, err)
			continue
		}
		col, ok := Registry().Column(f)
		if !ok {
			t.Errorf("%s is described and the registry has no column for it", d.Field)
			continue
		}
		if !slices.Contains(kinds, d.Kind) {
			t.Errorf("%s has kind %q, not one of %v", d.Field, d.Kind, kinds)
		}
		if col.Type != query.TypeText && d.Kind != columnKind(col.Type) {
			t.Errorf("%s is held as %s and described as %s", d.Field, columnKind(col.Type), d.Kind)
		}
		if col.UID != (d.Kind == KindUID) {
			t.Errorf("%s is a UID column %v and described as %s", d.Field, col.UID, d.Kind)
		}
		if d.Text == "" || strings.ContainsAny(d.Text, "\n\t") || !strings.HasSuffix(d.Text, ".") || len(d.Text) > 120 {
			t.Errorf("%s has the description %q, want one short line ending with a full stop", d.Field, d.Text)
		}
		if d.Example == "" || d.Level == "" {
			t.Errorf("%s lacks an example or a level", d.Field)
			continue
		}
		if col.Type == query.TypeTimestamp {
			// No condition compares a moment of the catalog: its example is
			// the form an answer shows it in, RFC 3339 in UTC.
			if ts, err := time.Parse(time.RFC3339, d.Example); err != nil || ts.Location() != time.UTC {
				t.Errorf("the example %q of %s is not a moment in RFC 3339 in UTC (%v)", d.Example, d.Field, err)
			}
			continue
		}
		value := d.Example
		if col.Type == query.TypeText {
			value = strconv.Quote(value)
		}
		if _, err := query.Parse(d.Field + " == " + value); err != nil {
			t.Errorf("the example %q of %s is not read as a value: %v", d.Example, d.Field, err)
		}
		if col.Type != query.TypeText {
			if _, _, ok := query.ColumnValue(col.Type, strings.NewReplacer("-", "", ":", "", "T", "").Replace(d.Example)); !ok {
				t.Errorf("the example %q of %s is not a value its column holds", d.Example, d.Field)
			}
		}
	}
	for _, a := range Attributes() {
		if !seen[a.Keyword] {
			t.Errorf("the attribute %s is not described", a.Keyword)
		}
	}
	for _, f := range []string{"study.date", "study.receiver", "calling_ae", "called_ae", "patient.label"} {
		if !seen[f] {
			t.Errorf("the catalog field %s is not described", f)
		}
	}
}

// TestPatientAndStudyAttributesAreRegistered guards the attributes a DICOM
// query by patient or study needs: the patient's name is a person's name
// held with a value for each component group, the identifiers fold case, the
// study time is a time, and each is of the series' row or its values table as
// the registry's rules need.
func TestPatientAndStudyAttributesAreRegistered(t *testing.T) {
	want := map[string]struct {
		kind  string
		multi bool
	}{
		"PatientName":     {KindPersonName, true},
		"PatientID":       {KindText, false},
		"AccessionNumber": {KindText, false},
		"StudyID":         {KindText, false},
		"StudyTime":       {KindTime, false},
	}
	for _, a := range Attributes() {
		w, ok := want[a.Keyword]
		if !ok {
			continue
		}
		delete(want, a.Keyword)
		if a.Kind() != w.kind || a.Multi != w.multi {
			t.Errorf("%s is %s with several values %v, want %s and %v", a.Keyword, a.Kind(), a.Multi, w.kind, w.multi)
		}
	}
	for k := range want {
		t.Errorf("%s is not an attribute", k)
	}
}

// TestSeriesDescriptionIsDescribedAsTheFreeText guards the text of
// SeriesDescription: it names the series' own free text, not the series' UID,
// which a former wording said by mistake.
func TestSeriesDescriptionIsDescribedAsTheFreeText(t *testing.T) {
	for _, d := range Descriptions() {
		if d.Field == "SeriesDescription" {
			if strings.Contains(d.Text, "Instance UID") || !strings.Contains(d.Text, "Series Description") {
				t.Errorf("SeriesDescription is described as %q", d.Text)
			}
			return
		}
	}
	t.Fatal("SeriesDescription is not described")
}
