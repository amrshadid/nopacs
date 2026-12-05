// SPDX-License-Identifier: Apache-2.0

package check

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"

	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/filewriter"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// basicDeidentify runs PS3.15 Annex E's basic profile over a file of els,
// under fixed test keys, and returns the written result and the record.
func basicDeidentify(t *testing.T, els ...el) ([]byte, *engine.Record) {
	t.Helper()
	return deidentifyWith(t, &v1.ProfileDocument{Bases: []string{profile.AnnexE("basic")}}, els...)
}

// deidentifyWith runs the profile doc over a file of els, under fixed test
// keys, and returns the written result and the record.
func deidentifyWith(t *testing.T, doc *v1.ProfileDocument, els ...el) ([]byte, *engine.Record) {
	t.Helper()
	exp, problems := profile.Expand(doc, profile.Shipped())
	if problems != nil {
		t.Fatal(problems)
	}
	keys := engine.Keys{UID: bytes.Repeat([]byte{'u'}, 32), Date: bytes.Repeat([]byte{'d'}, 32), Hash: bytes.Repeat([]byte{'h'}, 32)}
	en, err := engine.New(exp, keys, engine.Options{})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(writeFile(t, els...)) //nolint:gosec // G304: the test's own temporary file.
	if err != nil {
		t.Fatal(err)
	}
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(raw)), filereader.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ds := df.GetDataset()
	rec, err := en.Apply(context.Background(), ds, engine.Reception{})
	if err != nil {
		t.Fatal(err)
	}
	// The file meta information names the instance by its remapped UID, as
	// the pipeline writes it.
	sop, _ := ds.Get(0x00080018)
	uid, _ := sop.Bytes()
	meta := filewriter.FileMetaInfo{MediaStorageSOPInstanceUID: string(bytes.TrimRight(uid, " \x00"))}
	out, err := os.ReadFile(writeDS(t, ds, meta)) //nolint:gosec // G304: the test's own temporary file.
	if err != nil {
		t.Fatal(err)
	}
	return out, rec
}

// TestAPlaceholderTheEngineWritesAgainIsNoFinding guards the false hold of
// public trial files (TCIA's RIDER presentation states and reports) whose
// Clinical Trial Subject Reading ID is the placeholder "DUMMY": the basic
// profile dummies it and the Clinical Trial Sponsor Name (PS3.15 Table
// E.1-1, D), and the engine's dummy text for LO is "DUMMY" too, so the
// removed value was found again in the sponsor's name, which the engine
// wrote. That text is the engine's, in every file it dummies, and says
// nothing of the patient: the file passes, with the form counted skipped.
func TestAPlaceholderTheEngineWritesAgainIsNoFinding(t *testing.T) {
	out, rec := basicDeidentify(t,
		el{0x00120010, "LO", "QIBA"}, el{0x00120040, "LO", "57"}, el{0x00120042, "LO", "DUMMY"})
	if !bytes.Contains(out, []byte("DUMMY")) {
		t.Fatal("the engine wrote no dummy text: the case guards nothing")
	}
	var reading bool
	for _, n := range rec.Needles {
		reading = reading || (n.Path == "00120042" && n.Value == "DUMMY")
	}
	if !reading {
		t.Fatal("the reading ID is not a needle: the case guards nothing")
	}
	rep, err := New(Options{}).CheckWritten(context.Background(), bytes.NewReader(out), int64(len(out)), rec.Needles, rec.Written, nil)
	if err != nil {
		t.Fatalf("the engine's own dummy text holds the file: %v %+v", err, rep.Findings)
	}
	if rep.Skipped == 0 {
		t.Error("the dummy text was not counted as a form skipped")
	}
}

// TestFormsHoldingADummyTextAreStillFound guards what the skip of the
// engine's dummy texts lets through: only a form that equals one. An
// institution named "Dummy Hospital", kept in another element, and a
// patient named Dummy^Jane, written "Jane Dummy" in a kept comment, are
// found as before; so is a removed date of 1 January 1900 written with
// dashes.
func TestFormsHoldingADummyTextAreStillFound(t *testing.T) {
	path := writeFile(t,
		el{0x00080070, "LO", "Dummy Hospital"}, el{0x00204000, "LT", "seen with Jane Dummy"}, el{0x00181030, "LO", "1900-01-01"})
	mustFind(t, path, KindIdentifier, "00080070", needle(engine.NeedleText, "Dummy Hospital"))
	mustFind(t, path, KindName, "00204000", needle(engine.NeedleName, "Dummy^Jane"))
	mustFind(t, path, KindDate, "00181030", needle(engine.NeedleDate, "19000101"))
	// A needle equal to the engine's dummy text is left out only of a file
	// the engine wrote that text into, as its record says; with no record it
	// is searched for and found.
	only, err := os.ReadFile(writeFile(t, el{0x00080070, "LO", "DUMMY"})) //nolint:gosec // G304: the test's own temporary file.
	if err != nil {
		t.Fatal(err)
	}
	rep, err := New(Options{}).CheckWritten(context.Background(), bytes.NewReader(only), int64(len(only)),
		engine.Needles{needle(engine.NeedleText, "dummy")}, engine.Written{Dummies: []string{"DUMMY"}}, nil)
	if err != nil || rep.Skipped != 1 {
		t.Errorf("a needle equal to the dummy text the engine wrote: %v, %d forms skipped, want a pass with 1", err, rep.Skipped)
	}
	mustFind(t, writeFile(t, el{0x00080070, "LO", "DUMMY"}), KindIdentifier, "00080070", needle(engine.NeedleText, "dummy"))
	if _, err := run(t, path, needle(engine.NeedleText, "DUMMY")); err == nil {
		t.Error("a needle equal to a dummy text, checked with no record of the engine's run, is not searched for")
	}
}

// TestADummyTextUnderAProfileThatDummiesNothingIsFound guards the skip of
// the engine's dummy texts: it holds only for a text the engine wrote into
// the file. Under a profile that dummies nothing, a patient named "DUMMY"
// and born 19000101, both removed and both kept elsewhere in the file, are
// found again and the file is held.
func TestADummyTextUnderAProfileThatDummiesNothingIsFound(t *testing.T) {
	remove := &v1.ProfileAction{Kind: &v1.ProfileAction_Remove{Remove: &v1.RemoveAction{}}}
	keep := &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}
	kw := func(k string) *v1.ProfileSelector {
		return &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: k}}
	}
	doc := &v1.ProfileDocument{Rules: []*v1.ProfileRule{
		{Name: "name", Selector: kw("PatientName"), Action: remove},
		{Name: "birth", Selector: kw("PatientBirthDate"), Action: remove},
		{Name: "desc", Selector: kw("StudyDescription"), Action: keep, Reason: "kept to show the value found again"},
		{Name: "comments", Selector: kw("ImageComments"), Action: keep, Reason: "kept to show the value found again"},
	}}
	out, rec := deidentifyWith(t, doc,
		el{0x00100010, "PN", "DUMMY"}, el{0x00100030, "DA", "19000101"},
		el{0x00081030, "LO", "DUMMY"}, el{0x00204000, "LT", "born 19000101"})
	if len(rec.Written.Dummies) != 0 {
		t.Fatalf("the profile dummied %v: the case guards nothing", rec.Written.Dummies)
	}
	rep, err := New(Options{}).CheckWritten(context.Background(), bytes.NewReader(out), int64(len(out)), rec.Needles, rec.Written, nil)
	var res *Residual
	if !errors.As(err, &res) {
		t.Fatalf("a removed DUMMY and 19000101 kept elsewhere passed: %v %+v", err, rep.Findings)
	}
	found := map[string]bool{}
	for _, f := range rep.Findings {
		found[f.Path] = true
	}
	if !found["00081030"] || !found["00204000"] {
		t.Errorf("findings %+v, want the name at 00081030 and the date at 00204000", rep.Findings)
	}
}
