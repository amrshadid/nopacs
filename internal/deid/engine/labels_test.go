// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/naming"
)

// The Clinical Trial Subject and Study elements a profile writes the
// archive's labels into (PS3.3 C.7.1.3, C.7.2.3).
const (
	tClinicalTrialSubjectID   = 0x00120040
	tClinicalTrialTimePointID = 0x00120050
)

// aSetTemplate is a set action whose value is a template.
func aSetTemplate(t string) *v1.ProfileAction {
	return &v1.ProfileAction{Kind: &v1.ProfileAction_Set{Set: &v1.SetAction{Value: &v1.SetAction_Template{Template: t}}}}
}

// TestTemplatesWriteTheLabelsGiven guards the label and visit
// placeholders: each writes the value the caller gave (Reception.Labels),
// the visit padded to its width, beside a hashed placeholder and literal
// text, into an element a set rule makes and one a replace rule changes.
func TestTemplatesWriteTheLabelsGiven(t *testing.T) {
	en := newTestEngine(t, testKeys, Options{},
		rule("subject", kw("ClinicalTrialSubjectID"), aSetTemplate("{label:patient}")),
		rule("visit", kw("ClinicalTrialTimePointID"), aSetTemplate("ses-{@visit:2}")),
		rule("comments", kw("PatientComments"), aTemplate("{label:study}/{label:series}/{@visit}/{#PatientID}")),
	)
	if !en.ReadsLabels() {
		t.Fatal("an engine whose templates write labels says it reads none")
	}
	ds := build(t, el{tPatientID, "LO", "PAT001"}, el{0x00104000, "LT", "said something"})
	labels := &Labels{Patient: "sub-7f3a", Study: "ses-01", Series: "T1w", Visit: 3}
	if _, err := en.Apply(context.Background(), ds, Reception{Labels: labels}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		tag  uint32
		want string
	}{
		{tClinicalTrialSubjectID, "sub-7f3a"},
		{tClinicalTrialTimePointID, "ses-03"},
		{0x00104000, "ses-01/T1w/3/" + naming.HashText(testKeys.Hash, []byte("PAT001"))},
	} {
		if got := mustText(t, ds, c.tag); got != c.want {
			t.Errorf("%08X holds %q, want %q", c.tag, got, c.want)
		}
	}
	plain := newTestEngine(t, testKeys, Options{}, rule("comments", kw("PatientComments"), aTemplate("S-{#PatientID}")))
	if plain.ReadsLabels() {
		t.Error("an engine whose templates write no label says it reads them")
	}
}

// TestTemplatesRefuseLabelsNotGiven guards that the engine never makes a
// label: with no labels given, an empty label, an unknown visit number, or
// a label too long for its element, the file is refused as a bad value and
// left as it was.
func TestTemplatesRefuseLabelsNotGiven(t *testing.T) {
	en := newTestEngine(t, testKeys, Options{},
		rule("subject", kw("ClinicalTrialSubjectID"), aSetTemplate("{label:patient}")),
		rule("visit", kw("ClinicalTrialTimePointID"), aSetTemplate("V{@visit}")),
		rule("accession", kw("AccessionNumber"), aTemplate("{label:series}")),
	)
	for _, c := range []struct {
		name   string
		labels *Labels
		rule   string
	}{
		// Elements present are worked before set rules make the absent.
		{"none given", nil, "accession"},
		{"empty patient label", &Labels{Study: "s", Series: "x", Visit: 1}, "subject"},
		{"unknown visit", &Labels{Patient: "p", Study: "s", Series: "x"}, "visit"},
		// Accession Number is SH, at most 16 characters (PS3.5 6.2).
		{"label too long for SH", &Labels{Patient: "p", Study: "s", Series: strings.Repeat("x", 17), Visit: 1}, "accession"},
	} {
		ds := build(t, el{tPatientID, "LO", "PAT001"}, el{0x00080050, "SH", "ACC1"})
		_, err := en.Apply(context.Background(), ds, Reception{Labels: c.labels})
		var f *Failure
		if !errors.As(err, &f) || f.Cause != CauseBadValue || f.Rule != c.rule {
			t.Errorf("%s: %v, want bad_value by rule %s", c.name, err, c.rule)
		}
		if ds.Contains(tClinicalTrialSubjectID) || mustText(t, ds, 0x00080050) != "ACC1" {
			t.Errorf("%s: a refused file was changed", c.name)
		}
	}
}

// TestPlaceholdersAreTheHashedElementsOnly guards Placeholders: a label or
// a visit number reads no element of the file, so a profile re-run, which
// asks what a template reads, finds only the hashed ones.
func TestPlaceholdersAreTheHashedElementsOnly(t *testing.T) {
	got := Placeholders("{label:patient}-{#00100020}-{@visit:3}-{{x}}-{#00100021}")
	if want := []uint32{0x00100020, 0x00100021}; !slices.Equal(got, want) {
		t.Errorf("placeholders %08X, want %08X", got, want)
	}
}
