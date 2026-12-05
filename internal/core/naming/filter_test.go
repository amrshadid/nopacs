// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
)

// TestFilters guards each filter and the order they run in: value, then
// filters left to right, then the default when the result is empty.
func TestFilters(t *testing.T) {
	desc := kw(t, "SeriesDescription")
	for _, c := range []struct {
		tmpl, value, want string
	}{
		{"{SeriesDescription:clean}", " T1 MPRAGE^sag ", "T1_MPRAGE_sag"},
		{"{SeriesDescription:clean}", "a__b", "a__b"},
		{"{SeriesDescription:clean}", "Ölçüm 2", "l_m_2"},
		{"{SeriesDescription:clean:lower}", "T1 MPRAGE", "t1_mprage"},
		{"{SeriesDescription:upper}", "t1-x", "T1-X"},
		{"{SeriesDescription:max=4}", "MPRAGE", "MPRA"},
		{"{SeriesDescription:clean:max=3}", "  ab cd", "ab_"},
		{"{SeriesDescription:clean|none}", "^^^", "none"},
		{"{SeriesDescription|none}", "<missing>", "none"},
		{"{SeriesDescription|none}", "", "none"},
		{"{StudyDate:yyyy}", "<date>20240131", "2024"},
		{"{StudyDate:yyyymm}", "<date>20240131", "202401"},
		{"{StudyDate:yyyymmdd}", "<date>20240131120000", "20240131"},
		{"{StudyDate:yyyy|nodate}", "<date>", "nodate"},
		{"{StudyDate:yyyy|nodate}", "<date><missing>", "nodate"},
	} {
		r, err := Parse(Spec{Patient: "p", Study: "s", Series: c.tmpl})
		if err != nil {
			t.Fatalf("%s: %v", c.tmpl, err)
		}
		a := studyAttrs(t)
		tag, v := desc, c.value
		if rest, ok := strings.CutPrefix(v, "<date>"); ok {
			tag, v = kw(t, "StudyDate"), rest
		}
		if v == "<missing>" {
			delete(a, tag)
		} else {
			a[tag] = v
		}
		got, err := r.Labels(a, nil)
		if err != nil || got.Series != c.want {
			t.Errorf("%s over %q: got %q, %v; want %q", c.tmpl, c.value, got.Series, err, c.want)
		}
	}
	// A date filter over a value that is not a date holds the file, and a
	// value no filter cleaned is held for its characters as before.
	r := mustParse(t, Spec{Patient: "p", Study: "s", Series: "{(0008,103E):yyyy}"})
	a := studyAttrs(t)
	a[desc] = "T1"
	if _, err := r.Labels(a, nil); !isFault(err, NotADate) {
		t.Errorf("not a date: %v", err)
	}
	r, _ = Parse(Spec{Patient: "p", Study: "s", Series: "{SeriesDescription:lower}"})
	a[desc] = "T1 X"
	if _, err := r.Labels(a, nil); !isFault(err, BadCharacter) {
		t.Errorf("uncleaned: %v", err)
	}
}

// TestFilterRefusals guards each refusal of a filter, a default, a hashed
// placeholder with a filter and a counter's form, each with its fix.
func TestFilterRefusals(t *testing.T) {
	for tmpl, want := range map[string]string{
		"{SeriesDescription:nope}":    "is not a filter",
		"{SeriesDescription:max=0}":   "not a length",
		"{SeriesDescription:max=129}": "not a length",
		"{SeriesDescription:max=07}":  "not a length",
		"{SeriesNumber:yyyy}":         "is not one",
		"{SeriesDescription|}":        "empty default",
		"{SeriesDescription|V 1}":     "a default holds only",
		"{SeriesDescription|" + strings.Repeat("a", MaxDefaultLength+1) + "}": "at most 64",
		"{#SeriesInstanceUID:lower}":                                          "hashes a value and also filters",
		"{#SeriesInstanceUID|x}":                                              "hashes a value and also filters",
		"{#@run}":                                                             "hashes a counter",
		"{@visits}":                                                           "is not a counter",
		"{@run:0}":                                                            "width is one digit",
		"{@run:12}":                                                           "width is one digit",
		"{@run|1}":                                                            "gives a counter a default",
		"{@run}{@run}":                                                        "twice",
		strings.Repeat("{SeriesNumber}", MaxPlaceholders+1): "more than 16",
	} {
		_, err := Parse(Spec{Patient: "p", Study: "s", Series: tmpl})
		var se *SyntaxError
		if !errors.As(err, &se) || se.Field != "series" || !strings.Contains(se.Msg, want) || se.Fix == "" && want != "at most 64" {
			t.Errorf("%.60s: got %v, want %q", tmpl, err, want)
		}
	}
	// The fix of a default names the cleaned word, and the error holds the
	// rule's text only, at the placeholder's offset.
	_, err := Parse(Spec{Patient: "p", Study: "s", Series: "ser-{SeriesDescription|V 1}"})
	var se *SyntaxError
	if !errors.As(err, &se) || se.Fix != "write V_1" || se.Offset != 4 {
		t.Errorf("default fix: %#v", se)
	}
	if !strings.HasSuffix(err.Error(), "; write V_1") {
		t.Errorf("text: %v", err)
	}
}

// TestCleanMapsThroughAllowed guards that clean leaves only bytes a label
// may hold, whatever it is given.
func TestCleanMapsThroughAllowed(t *testing.T) {
	for _, s := range []string{"", "^", " a ", "a\x00b", "日本語", "..a..", "_a_", "a/b\\c:d"} {
		c := label.Clean(s)
		for i := 0; i < len(c); i++ {
			if !label.Allowed(c[i]) {
				t.Errorf("%q cleaned to %q", s, c)
			}
		}
		if strings.HasPrefix(c, "_") || strings.HasSuffix(c, "_") || strings.HasPrefix(c, ".") || strings.HasSuffix(c, ".") {
			t.Errorf("%q cleaned to %q, ends not trimmed", s, c)
		}
	}
}
