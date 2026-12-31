// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
)

// fakeCounters numbers visits by patient and runs by base, as a store
// would, and records what it was asked.
type fakeCounters struct {
	visit    int64
	runs     map[string]int64
	patients []string
	bases    []string
	fail     error
}

func (f *fakeCounters) Visit(patient string) (int64, error) {
	f.patients = append(f.patients, patient)
	return f.visit, f.fail
}

func (f *fakeCounters) Run(base string) (int64, error) {
	f.bases = append(f.bases, base)
	if f.fail != nil {
		return 0, f.fail
	}
	if f.runs == nil {
		f.runs = map[string]int64{}
	}
	f.runs[base]++
	return f.runs[base], nil
}

// TestCounters guards {@visit} and {@run}: the visit asked once with the
// patient label made, padded to its width; the run asked with the series
// label's base (its run written as RunMark), so two series of one label
// but for the run get 01 and 02; a number wider than the width written
// whole.
func TestCounters(t *testing.T) {
	r, err := Parse(Spec{Patient: "sub-{PatientID}", Study: "ses-{@visit:2}", Series: "{SeriesNumber}_v{@visit}_run-{@run:2}"})
	if err != nil {
		t.Fatal(err)
	}
	if !r.UsesVisit() || !r.UsesRun() {
		t.Fatal("counters not reported")
	}
	c := &fakeCounters{visit: 3}
	a := studyAttrs(t)
	p, err := r.LabelsCounted(a, nil, nil, c)
	if err != nil {
		t.Fatal(err)
	}
	if p.Study != "ses-03" || p.Series != "3_v3_run-01" {
		t.Fatalf("%+v", p)
	}
	if len(c.patients) != 1 || c.patients[0] != "sub-SUB-001" {
		t.Errorf("visit asked %v", c.patients)
	}
	if len(c.bases) != 1 || c.bases[0] != "3_v3_run-"+RunMark {
		t.Errorf("run asked %v", c.bases)
	}
	p, _ = r.LabelsCounted(a, nil, nil, c)
	if p.Series != "3_v3_run-02" {
		t.Errorf("second run %q", p.Series)
	}
	c.visit = 1234
	p, _ = r.LabelsCounted(a, nil, nil, c)
	if p.Study != "ses-1234" {
		t.Errorf("wide visit %q", p.Study)
	}
	// No counters given: the caller's mistake, never a value of the file.
	if _, err := r.Labels(a, nil); !isFault(err, NoCounter) {
		t.Errorf("no counters: %v", err)
	}
	// A store that fails: a *CounterError, not an *Error a file is held for.
	c.fail = errors.New("database unavailable")
	_, err = r.LabelsCounted(a, nil, nil, c)
	var ce *CounterError
	var ne *Error
	if !errors.As(err, &ce) || errors.As(err, &ne) {
		t.Errorf("failed counter: %v", err)
	}
	// A rule without counters never asks.
	d := &fakeCounters{}
	if _, err := Default().LabelsCounted(a, nil, testHasher(t), d); err != nil || len(d.patients)+len(d.bases) != 0 {
		t.Errorf("default asked %v %v: %v", d.patients, d.bases, err)
	}
}

// TestCounterPlacement guards where a counter may stand: no counter in the
// patient template, {@run} only in the series template, and no part named
// as a counter.
func TestCounterPlacement(t *testing.T) {
	for _, s := range []Spec{
		{Patient: "p{@visit}", Study: "s", Series: "x"},
		{Patient: "p", Study: "s{@run}", Series: "x"},
		{Patient: "p{@run}", Study: "s", Series: "x"},
	} {
		_, err := Parse(s)
		var se *SyntaxError
		if !errors.As(err, &se) || se.Fix == "" {
			t.Errorf("%+v: %v", s, err)
		}
	}
	if _, err := Parse(Spec{Patient: "p", Study: "v{@visit}", Series: "{@visit}-{@run}"}); err != nil {
		t.Error(err)
	}
	if got := mustParse(t, Spec{Patient: "p", Study: "v{@visit}", Series: "x{@run}"}).Plain(); len(got) != 0 {
		t.Errorf("a counter is not a value the sender gave: %v", got)
	}
}

func mustParse(t *testing.T, s Spec) *Rule {
	t.Helper()
	r, err := Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestPresetsParse guards every preset: it parses, makes labels from a
// well-formed study, and is found by its name.
func TestPresetsParse(t *testing.T) {
	a := studyAttrs(t)
	a[kw(t, "SeriesDescription")] = "T1 MPRAGE"
	a[kw(t, "PatientComments")] = "SUB042^V2"
	for _, p := range Presets() {
		r, err := Parse(p.Spec)
		if err != nil {
			t.Errorf("%s: %v", p.Name, err)
			continue
		}
		got, err := r.LabelsCounted(a, nil, testHasher(t), &fakeCounters{visit: 1})
		if err != nil || got.Check() != nil {
			t.Errorf("%s: %+v %v", p.Name, got, err)
		}
		if s, ok := PresetSpec(p.Name); !ok || !s.Equal(p.Spec) {
			t.Errorf("%s not found by name", p.Name)
		}
		if p.About == "" {
			t.Errorf("%s says nothing of itself", p.Name)
		}
	}
	if _, ok := PresetSpec("nope"); ok {
		t.Error("an unknown preset found")
	}
	bids, _ := PresetSpec(PresetBIDS)
	got, _ := mustParse(t, bids).LabelsCounted(a, nil, testHasher(t), &fakeCounters{visit: 2})
	if !strings.HasPrefix(got.Patient, "sub-") || got.Study != "ses-02" || got.Series != "T1_MPRAGE_run-01" {
		t.Errorf("bids: %+v", got)
	}
	sv, _ := PresetSpec(PresetSubjectVisit)
	got, _ = mustParse(t, sv).LabelsCounted(a, nil, nil, &fakeCounters{visit: 1})
	if got.Patient != "SUB042" || got.Study != "SUB042_V2" || got.Series != "T1_MPRAGE_1" {
		t.Errorf("subject-visit: %+v", got)
	}
}

// TestBIDSPresetSaysWhereItFits guards the BIDS preset's word to a person:
// its series label holds the Series Description as received, which a
// receiver that de-identifies refuses (Rule.Plain), so its description
// names that and gives the series template to use there instead, which
// holds no plain value and still numbers the runs.
func TestBIDSPresetSaysWhereItFits(t *testing.T) {
	var about string
	for _, p := range Presets() {
		if p.Name == PresetBIDS {
			about = p.About
		}
	}
	bids, _ := PresetSpec(PresetBIDS)
	if plain := mustParse(t, bids).Plain(); len(plain) == 0 {
		t.Fatal("the BIDS preset holds no plain value; its description need not name a template for a receiver that de-identifies")
	}
	if !strings.Contains(about, "as received") || !strings.Contains(about, BIDSHashedSeries) {
		t.Errorf("the BIDS preset says %q, want it to name the receiver it suits and the series template %s", about, BIDSHashedSeries)
	}
	hashed := bids
	hashed.Series = BIDSHashedSeries
	r := mustParse(t, hashed)
	if plain := r.Plain(); len(plain) != 0 {
		t.Errorf("the series template for a receiver that de-identifies puts %v into a label as received", plain)
	}
	a := studyAttrs(t)
	got, err := r.LabelsCounted(a, nil, testHasher(t), &fakeCounters{visit: 1})
	if err != nil || got.Series != "series_run-01" {
		t.Errorf("the hashed BIDS rule gives %+v, %v; want the series series_run-01", got, err)
	}
}

// FuzzSeriesTemplate guards the parser of the whole placeholder grammar
// (filters, defaults, counters) and the labels it makes: it never panics,
// and a rule it accepts makes, from any values, either an error or three
// valid labels.
func FuzzSeriesTemplate(f *testing.F) {
	for _, s := range []string{"{SeriesDescription:clean}_run-{@run:2}", "{@visit}", "{x|y}", "{SeriesDescription:max=3:upper|none}",
		"{StudyDate:yyyy}", "{#SeriesInstanceUID:lower}", "{@run:0}", "{@run}{@run}", "{:}", "{|}", "{SeriesDescription:clean:clean:lower|_}",
		"a{@visit:9}.b", "{(0010,4000):clean|n}", "{#@visit}", "{@}"} {
		f.Add(s, "T1 MPRAGE", "20240101")
	}
	f.Fuzz(func(t *testing.T, tmpl, v1, v2 string) {
		r, err := Parse(Spec{Patient: "p", Study: "s{@visit}", Series: tmpl})
		if err != nil {
			var se *SyntaxError
			if !errors.As(err, &se) {
				t.Fatalf("%q: not a *SyntaxError: %v", tmpl, err)
			}
			return
		}
		p, err := r.LabelsCounted(anyValues{v1, v2}, nil, testHasher(t), &fakeCounters{visit: 7})
		if err == nil && p.Check() != nil {
			t.Fatalf("template %q made invalid labels %+v", tmpl, p)
		}
	})
}

// TestLabelsUnderGivenOnes guards labels that are not the rule's to make: a
// label given is taken and its template not run, so a file that lacks what
// the template reads is still named; a visit is counted for the patient
// given; and the series label, and a study label not given, are the rule's.
func TestLabelsUnderGivenOnes(t *testing.T) {
	r := mustParse(t, Spec{Patient: "sub-{PatientID}", Study: "ses-{@visit:2}", Series: "{SeriesNumber}_v{@visit}"})
	a := studyAttrs(t)
	delete(a, kw(t, "PatientID"))
	if _, err := r.LabelsCounted(a, nil, nil, &fakeCounters{visit: 3}); err == nil {
		t.Fatal("a file with no Patient ID was named by the rule")
	}
	c := &fakeCounters{visit: 3}
	p, err := r.LabelsUnder(label.Path{Patient: "cohort-7"}, a, nil, nil, c)
	if err != nil || p != (label.Path{Patient: "cohort-7", Study: "ses-03", Series: "3_v3"}) {
		t.Errorf("under a patient: %+v, %v", p, err)
	}
	if len(c.patients) != 1 || c.patients[0] != "cohort-7" {
		t.Errorf("the visit was asked for %v, want the patient given", c.patients)
	}
	p, err = r.LabelsUnder(label.Path{Patient: "cohort-7", Study: "visit-1"}, a, nil, nil, c)
	if err != nil || p != (label.Path{Patient: "cohort-7", Study: "visit-1", Series: "3_v3"}) {
		t.Errorf("under a study: %+v, %v", p, err)
	}
}
