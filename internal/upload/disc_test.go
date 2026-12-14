// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/fileset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/dicomdir"
)

// TestDiscTreeShowsHandlesUIDsAndCountsNeverNames guards the tree a person or
// an assistant reads before any byte is sent: patients, studies and series
// with ordinals, UIDs, a date, a modality and the counts of records, files
// and bytes, and none of the Patient's Name, Patient ID or descriptions the
// index holds (it holds them: they are found in its bytes).
func TestDiscTreeShowsHandlesUIDsAndCountsNeverNames(t *testing.T) {
	root, files := discOf(t)
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.corpus
	}
	secrets := patientValues(t, names...)
	idx, err := os.ReadFile(filepath.Join(root, "DICOMDIR"))
	if err != nil {
		t.Fatal(err)
	}
	held := 0
	for _, s := range secrets {
		if strings.Contains(string(idx), s) {
			held++
		}
	}
	if held == 0 {
		t.Fatalf("the index holds none of the values %q, so the test proves nothing", secrets)
	}
	d, err := OpenDisc(t.Context(), root, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() }) // Windows cannot remove a folder a handle holds open.
	tr := d.Tree
	if len(tr.Patients) != 3 || tr.Images != 4 || tr.Files != 4 || tr.Bytes == 0 || tr.MissingCount != 0 || tr.BadFileIDs != 0 || tr.NotNamed != 0 {
		t.Fatalf("tree = %+v, want 3 patients and 4 records with 4 files and no problem", tr)
	}
	p1 := tr.Patients[0]
	if p1.Ordinal != "P1" || len(p1.Studies) == 0 || !strings.HasPrefix(p1.Studies[0].Ordinal, "P1.ST1") || p1.Studies[0].UID == "" ||
		len(p1.Studies[0].Series) == 0 || p1.Studies[0].Series[0].UID == "" || !strings.HasPrefix(p1.Studies[0].Series[0].Ordinal, "P1.ST1.SE1") {
		t.Errorf("first patient = %+v, want ordinals and UIDs", p1)
	}
	if p1.Studies[0].Date == "" || len(p1.Studies[0].Modalities) == 0 {
		t.Errorf("first study = %+v, want its date and modality", p1.Studies[0])
	}
	js, err := json.Marshal(tr)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range secrets {
		if strings.Contains(string(js), s) {
			t.Errorf("the tree shows %q, a value of the patient", s)
		}
	}
}

// TestTreeValuesAreCheckedNotCopied guards the one place text of a record
// could reach a tree: a UID or a date that is not what its attribute holds (a
// name put there by a hostile index) is left out, and a modality that is not
// a defined term of PS3.3 C.7.3.1.1.1 is shown only as "other", even one
// shaped as a code string.
func TestTreeValuesAreCheckedNotCopied(t *testing.T) {
	ds := dataset.NewDataset()
	for _, tg := range []tag.Tag{tag.New(0x0020, 0x000D), tag.New(0x0020, 0x000E)} {
		if err := ds.SetTextValue(tg, dataelem.UI, "SEEDED^NAME"); err != nil {
			t.Fatal(err)
		}
	}
	if err := ds.SetTextValue(tag.New(0x0008, 0x0020), dataelem.DA, "SEEDED^NAME"); err != nil {
		t.Fatal(err)
	}
	if err := ds.SetTextValue(tag.New(0x0008, 0x0060), dataelem.CS, "seeded^name"); err != nil {
		t.Fatal(err)
	}
	r := &fileset.Record{Dataset: ds}
	if got := uidValue(r, tagStudyUID) + uidValue(r, tagSeriesUID) + dateValue(r); got != "" {
		t.Errorf("values %q were taken from a record that holds a name", got)
	}
	for _, v := range []string{"seeded^name", "SMITHJOHN", "MRN_0012345", "19700101"} {
		if got := Modality(v); got != ModalityOther {
			t.Errorf("Modality(%q) = %q, want %q", v, got, ModalityOther)
		}
	}
	good := dataset.NewDataset()
	_ = good.SetTextValue(tag.New(0x0020, 0x000D), dataelem.UI, "1.2.840.113619.2.1")
	_ = good.SetTextValue(tag.New(0x0008, 0x0020), dataelem.DA, "20240131")
	_ = good.SetTextValue(tag.New(0x0008, 0x0060), dataelem.CS, "CT")
	gr := &fileset.Record{Dataset: good}
	if uidValue(gr, tagStudyUID) != "1.2.840.113619.2.1" || dateValue(gr) != "20240131" || Modality(gr.StringValue(tagModality)) != "CT" {
		t.Errorf("a UID, a date and a modality of a record were not kept")
	}
	for _, term := range []string{"CT", "MR", "SEG", "SM", "OT", "RTSTRUCT"} {
		if Modality(term) != term {
			t.Errorf("Modality(%q) is not kept: the defined terms were not read from the standard's table", term)
		}
	}
	if Modality("") != "" {
		t.Errorf("an absent modality was shown")
	}
}

// TestSelectionNamesByOrdinalOrUID guards the handles: a patient, study or
// series by the ordinal the tree printed (in any case) or a Study or Series
// Instance UID, and the refusal of a token that names nothing, so a typo
// never uploads less than was asked.
func TestSelectionNamesByOrdinalOrUID(t *testing.T) {
	root, _ := discOf(t)
	d, err := OpenDisc(t.Context(), root, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() }) // Windows cannot remove a folder a handle holds open.
	study := d.Tree.Patients[1].Studies[0]
	for name, tokens := range map[string][]string{
		"patient ordinal": {"p2"}, "study ordinal": {strings.ToLower(study.Ordinal)}, "series ordinal": {study.Series[0].Ordinal},
		"study UID": {study.UID}, "series UID": {study.Series[0].UID},
	} {
		sel, err := d.Select(tokens)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if records, files, _ := d.Counts(sel); records != 1 || files != 1 {
			t.Errorf("%s: selected %d records and %d files, want the one of the second patient", name, records, files)
		}
	}
	for _, bad := range []string{"P9", "P1.ST9", "1.2.3.4.5", "no such thing", "P2 ; rm"} {
		if _, err := d.Select([]string{bad}); err == nil {
			t.Errorf("%q was taken as a selection", bad)
		}
	}
	if _, err := d.Select(nil); err == nil {
		t.Errorf("an empty selection was taken")
	}
}

// TestScanDiscsSendsOnlyTheChosenRecords guards the selection: only the files
// of the chosen records are planned, the DICOM files the index does not name
// are left out and listed, and without a selection the same files are sent
// with the DICOM file no record names counted.
func TestScanDiscsSendsOnlyTheChosenRecords(t *testing.T) {
	root, _ := discOf(t)
	copyCorpus(t, root, "rtplan.dcm=notes/plan")
	d, err := OpenDisc(t.Context(), root, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() }) // Windows cannot remove a folder a handle holds open.
	if d.Tree.NotNamed != 1 {
		t.Fatalf("the file with no extension that no record names was counted %d times, want 1", d.Tree.NotNamed)
	}
	sel, err := d.Select([]string{"P2"})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := ScanDiscs(t.Context(), []string{root}, []*Disc{d}, sel, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Files() != 1 || !plan.Disc.Selected || plan.Disc.Records != 1 || plan.Disc.NotNamed != 1 {
		t.Fatalf("selection plan: %d files, disc %+v, want 1 file of 1 record", plan.Files(), plan.Disc)
	}
	if got := plan.SkippedBy()[SkipNotInDICOMDIR]; got != 1 {
		t.Errorf("not_in_dicomdir skips = %d, want the unnamed file listed as left out", got)
	}
	whole, err := ScanDiscs(t.Context(), []string{root}, []*Disc{d}, nil, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if whole.Files() != 5 || whole.Disc.Selected || len(whole.Disc.NotNamedFiles) != 1 || whole.Disc.NotNamedFiles[0] != "notes/plan" {
		t.Errorf("whole plan: %d files, disc %+v, want 5 files with the unnamed one listed as sent", whole.Files(), whole.Disc)
	}
	if _, err := ScanDiscs(t.Context(), []string{root, t.TempDir()}, []*Disc{d}, sel, ScanOptions{}); err == nil {
		t.Errorf("a selection was planned together with another folder")
	}
}

// TestMissingBadAndLinkedFileIDsAreReportedNotFollowed guards the three ways
// a record's file cannot be taken: the disc lacks it, its File ID is not one
// PS3.10 8.5 allows (here one that climbs out of the disc, with a DICOM file
// waiting outside), and it is, or lies behind, a symbolic link. Each is
// counted and listed, none is followed, and the file outside never enters
// the plan.
func TestMissingBadAndLinkedFileIDsAreReportedNotFollowed(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "disc")
	files := []discFile{
		{"DICOM/P0000001/S0000001/R0000001/I0000001", "ct2n-6293.dcm"},
		{"DICOM/P0000002/S0000001/R0000001/I0000001", "MR_small.dcm"},
		{"DICOM/P0000003/S0000001/R0000001/I0000001", "liver_1frame.dcm"},
		{"DICOM/P0000004/S0000001/R0000001/I0000001", "rtplan.dcm"},
	}
	idx := makeDisc(t, root, files)
	// A DICOM file beside the disc, which a File ID with ".." would reach.
	copyCorpus(t, parent, "CT_small.dcm=outside")
	// The second record's File ID component P0000002 becomes "..AAAAAA".
	if !strings.Contains(string(idx), "P0000002") {
		t.Fatal("the index does not hold the File ID component")
	}
	writeFile(t, filepath.Join(root, "DICOMDIR"), []byte(strings.Replace(string(idx), "P0000002", "..AAAAAA", 1)))
	// The first file is missing; the third is a link to the file outside; the
	// fourth's folder is a link.
	if err := os.Remove(filepath.Join(root, "DICOM/P0000001/S0000001/R0000001/I0000001")); err != nil {
		t.Fatal(err)
	}
	third := filepath.Join(root, "DICOM/P0000003/S0000001/R0000001/I0000001")
	if err := os.Remove(third); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(parent, "outside"), third); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	fourth := filepath.Join(root, "DICOM/P0000004/S0000001")
	if err := os.Rename(fourth, filepath.Join(parent, "elsewhere")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(parent, "elsewhere"), fourth); err != nil {
		t.Fatal(err)
	}
	d, err := OpenDisc(t.Context(), root, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() }) // Windows cannot remove a folder a handle holds open.
	tr := d.Tree
	if tr.MissingCount != 1 || tr.BadFileIDs != 1 || tr.Links != 2 || tr.Files != 0 {
		t.Fatalf("tree: missing %d, bad %d, links %d, files %d; want 1, 1, 2 and no file to take", tr.MissingCount, tr.BadFileIDs, tr.Links, tr.Files)
	}
	if len(tr.Missing) != 1 || tr.Missing[0] != "DICOM/P0000001/S0000001/R0000001/I0000001" {
		t.Errorf("missing = %q, want the File ID the disc lacks", tr.Missing)
	}
	plan, err := ScanDiscs(t.Context(), []string{root}, []*Disc{d}, nil, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	by := plan.SkippedBy()
	if by[SkipMissingFile] != 1 || by[SkipBadFileID] != 1 || by[SkipLink] < 2 {
		t.Errorf("skips = %v, want one missing file, one bad File ID and the links", by)
	}
	// The file of the record whose File ID is not allowed lies on the disc
	// and is found by its prefix as a file no record names; nothing reached
	// through a link or by climbing out is planned.
	if plan.Files() != 1 || tr.NotNamed != 1 || len(plan.Disc.NotNamedFiles) != 1 {
		t.Errorf("planned %d files, %d not named; want only the disc's own file that no valid record names", plan.Files(), tr.NotNamed)
	}
	for _, s := range plan.Studies {
		for _, f := range s.Files {
			if strings.Contains(f.Path, "outside") || strings.Contains(f.Path, "elsewhere") || f.Path == third {
				t.Errorf("file %s, reached through a link or out of the disc, was planned", f.Path)
			}
		}
	}
	sel, err := d.Select([]string{"P1", "P2", "P3", "P4"})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := ScanDiscs(t.Context(), []string{root}, []*Disc{d}, sel, ScanOptions{}); err != nil || p.Files() != 0 {
		t.Errorf("a selection of records whose files were refused planned %v files, %v", p, err)
	}
}

// TestAnIndexThatIsALinkOrTooLargeIsRefused guards the bounds on the index
// itself: a DICOMDIR that is a symbolic link is not followed, and one past
// the size the import receiver reads is refused with that reason before any
// of it is parsed.
func TestAnIndexThatIsALinkOrTooLargeIsRefused(t *testing.T) {
	root, _ := discOf(t)
	big := filepath.Join(root, "BIG")
	if err := os.Mkdir(big, 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(big, "DICOMDIR")) // #nosec G304 -- in the test's own directory.
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(dicomdir.MaxBytes + 1); err != nil {
		_ = f.Close()
		t.Skipf("no sparse files here: %v", err)
	}
	_ = f.Close()
	if _, err := OpenDisc(t.Context(), big, ""); err == nil || !strings.Contains(err.Error(), "DICOMDIR is larger than") {
		t.Errorf("an index past the bound: %v, want it refused as larger than the bound", err)
	}
	other := t.TempDir()
	if err := os.Symlink(filepath.Join(root, "DICOMDIR"), filepath.Join(other, "DICOMDIR")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if _, err := OpenDisc(t.Context(), other, ""); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Errorf("an index that is a link: %v, want it refused as a symbolic link", err)
	}
	if _, err := OpenDisc(t.Context(), t.TempDir(), ""); err == nil {
		t.Errorf("a folder with no DICOMDIR was opened as a disc")
	}
}

// TestATreeOfADeepChainTakesLinearTime guards the tree against an index that
// chains every record under the one before it: each record is placed by the
// nearest patient, study and series carried down to it, so a chain twice as
// long takes about twice as long (looking up the records above each one
// along its whole path made 80,000 records take 15 seconds), and the records
// past the hierarchy's depth are counted as too deep.
func TestATreeOfADeepChainTakesLinearTime(t *testing.T) {
	build := func(n int) time.Duration {
		recs := make([]*fileset.Record, n)
		for i := n - 1; i >= 0; i-- {
			recs[i] = &fileset.Record{Type: fileset.RecordImage, InUse: true, ReferencedFileID: []string{"I"}}
			if i < n-1 {
				recs[i].Children = []*fileset.Record{recs[i+1]}
			}
		}
		r, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		d := &Disc{Root: "chain", Index: "DICOMDIR", root: r}
		defer func() { _ = d.Close() }()
		start := time.Now()
		if err := d.place(t.Context(), &fileset.DICOMDIR{Roots: recs[:1], Records: recs}); err != nil {
			t.Fatal(err)
		}
		took := time.Since(start)
		if d.Tree.Images != n || d.Tree.MissingCount != n || d.Tree.TooDeep != n-dicomdir.MaxDepth {
			t.Fatalf("a chain of %d: %d images, %d missing, %d too deep", n, d.Tree.Images, d.Tree.MissingCount, d.Tree.TooDeep)
		}
		return took
	}
	small, large := build(25_000), build(50_000)
	t.Logf("a chain of 25,000 records: %v; of 50,000: %v", small, large)
	// Linear work doubles; the square would quadruple. 50,000 records take
	// about 10 ms here, and took 5 seconds when each record's ancestors were
	// looked up along its whole path.
	if large > 3*small+250*time.Millisecond || large > 3*time.Second {
		t.Errorf("a chain of 50,000 took %v, one of 25,000 %v: not linear", large, small)
	}
}

// TestFileIDsMatchTheDiscsRealNames guards the matching shared with the import
// receiver: a disc whose names are lower case or carry an ISO 9660 version
// suffix still resolves, and the index is found under such a name.
func TestFileIDsMatchTheDiscsRealNames(t *testing.T) {
	root, _ := discOf(t)
	if err := os.Rename(filepath.Join(root, "DICOMDIR"), filepath.Join(root, "dicomdir;1")); err != nil {
		t.Fatal(err)
	}
	last := filepath.Join(root, "DICOM/P0000003/S0000001/R0000001")
	if err := os.Rename(filepath.Join(last, "I0000001"), filepath.Join(last, "i0000001.")); err != nil {
		t.Fatal(err)
	}
	d, err := OpenDisc(t.Context(), root, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() }) // Windows cannot remove a folder a handle holds open.
	if d.Tree.Files != 4 || d.Tree.MissingCount != 0 {
		t.Errorf("tree = %+v, want all four files matched to the names the disc holds", d.Tree)
	}
}
