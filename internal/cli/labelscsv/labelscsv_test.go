// SPDX-License-Identifier: Apache-2.0

package labelscsv_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/cli/labelscsv"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// header is the first line of a file of labels.
const header = "study_instance_uid,patient_label,study_label\n"

// TestRead guards the forms of a file of labels that are read: with and
// without a byte order mark, with CR LF or LF ends (RFC 4180 2), quoted
// values, an empty study label and empty lines; each study keeps the number of
// its line.
func TestRead(t *testing.T) {
	want := []tenant.GivenLabels{{StudyUID: "1.2.3", Patient: "Quince-01", Study: "Mango-1"}, {StudyUID: "1.2.4", Patient: "Quince-01"}}
	body := header + "1.2.3,Quince-01,Mango-1\n\n\"1.2.4\",\"Quince-01\",\n"
	for what, text := range map[string]string{"plain": body, "a byte order mark": "\ufeff" + body, "CR LF": strings.ReplaceAll(body, "\n", "\r\n"),
		"no last line end": strings.TrimSuffix(body, "\n")} {
		f, err := labelscsv.Read(strings.NewReader(text), "labels.csv")
		if err != nil {
			t.Errorf("%s: %v", what, err)
			continue
		}
		if !slices.Equal(f.Labels, want) || f.Line(0) != 2 || f.Line(1) != 4 {
			t.Errorf("%s: read %+v, of the lines %d and %d", what, f.Labels, f.Line(0), f.Line(1))
		}
	}
}

// TestReadRefusals guards what a wrong file is told: the line and the column,
// and never a value of it, which may be an original UID or a person's name;
// and the bounds in lines and in bytes.
func TestReadRefusals(t *testing.T) {
	row := func(i int) string { return fmt.Sprintf("1.2.%d,Quince-01,\n", i) }
	var many strings.Builder
	for i := range tenant.MaxRetrieveLabels + 1 {
		many.WriteString(row(i))
	}
	for _, tt := range []struct{ what, text, want string }{
		{"empty", "", "does not begin with the line study_instance_uid,patient_label,study_label"},
		{"no header", "1.2.3,Quince-01,\n", "does not begin with the line"},
		{"the columns in another order", "patient_label,study_instance_uid,study_label\nQuince-01,1.2.3,\n", "does not begin with the line"},
		{"the header alone", header, "names no study"},
		{"two columns", header + "1.2.3,Quince-01\n", "line 2: has 2 columns"},
		{"a quote not closed", header + row(1) + "1.2.3,\"Quince-01,\n", "line 3: "},
		{"not a UID", header + row(1) + "1.2.x,Quince-01,\n", "line 3, column study_instance_uid: "},
		{"no patient label", header + "1.2.3,,Mango-1\n", "line 2, column patient_label: "},
		{"a name", header + "1.2.3,QUINCE^MANGO,\n", "line 2, column patient_label: "},
		{"a wrong study label", header + "1.2.3,Quince-01,Mango 1\n", "line 2, column study_label: "},
		{"a study twice", header + row(3) + row(4) + row(3), "line 4, column study_instance_uid: names the study of labels.csv line 2 again"},
		{"a study label twice", header + "1.2.3,Quince-01,Mango-1\n1.2.4,quince-01,mango-1\n", "line 3, column study_label: is the label labels.csv line 2 gives another study"},
		{"not UTF-8", header + "1.2.3,Qu\xefnce,\n", "is not UTF-8"},
		{"too many", header + many.String(), "holds more than 200 studies, the most one retrieve gives labels: split the file"},
		{"too large", header + strings.Repeat("\n", 1<<20), "is larger than 1 MiB"},
	} {
		_, err := labelscsv.Read(strings.NewReader(tt.text), "labels.csv")
		if fault.KindOf(err) != fault.Invalid || !strings.HasPrefix(fault.Message(err), "labels.csv ") || !strings.Contains(fault.Message(err), tt.want) {
			t.Errorf("%s: %v, want it to say %q", tt.what, err, tt.want)
		}
		for _, v := range []string{"1.2.", "uince", "QUINCE", "ango", "MANGO"} {
			if strings.Contains(fmt.Sprint(err), v) {
				t.Errorf("%s: the refusal holds a value of the file: %v", tt.what, err)
			}
		}
	}
}
