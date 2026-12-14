// SPDX-License-Identifier: Apache-2.0

package dicomdir

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/fileset"

	"github.com/amrshadid/nopacs/internal/testkit/disc"
)

// TestFindIndexAndNormalName guards how a disc's index and names are found
// as a disc writes them: DICOMDIR in any case, with an ISO 9660 version
// suffix or the dot a Level 1 name without extension ends in, and nothing
// else taken for it.
func TestFindIndexAndNormalName(t *testing.T) {
	for names, want := range map[string]string{
		"AUTORUN.INF dicomdir;1": "dicomdir;1", "DICOMDIR": "DICOMDIR", "DICOMDIR.": "DICOMDIR.", "dicomdir": "dicomdir",
		"DICOM readme": "", "DICOMDIR.BAK": "", "DICOMDIR;X": "", "": "",
	} {
		if got := FindIndex(strings.Fields(names)); got != want {
			t.Errorf("FindIndex(%q) = %q, want %q", names, got, want)
		}
	}
	for in, want := range map[string]string{"i0000001;1": "I0000001", "I0000001.": "I0000001", "x.dcm;12": "X.DCM", "a;b": "A;B", ";1": ";1", "a;": "A;"} {
		if got := NormalName(in); got != want {
			t.Errorf("NormalName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestFileIDsResolveToTheNamesOnTheDisc guards the matching of a File ID to a
// disc's names: each component without regard to case or version suffix, the
// exact name winning when two spell alike, and a component the disc lacks
// resolving to nothing.
func TestFileIDsResolveToTheNamesOnTheDisc(t *testing.T) {
	dirs := map[string][]string{
		"":                {"dicom", "DICOMDIR"},
		"dicom":           {"p0000001"},
		"dicom/p0000001":  {"i0000001;1", "I0000002", "i0000002"},
		"dicom/elsewhere": {"I0000001"},
	}
	pick := func(dir, c string) (string, bool) {
		exact, byName := Spell(dirs[dir])
		return Pick(exact, byName, c)
	}
	for id, want := range map[string]string{
		"DICOM/P0000001/I0000001": "dicom/p0000001/i0000001;1",
		"DICOM/P0000001/I0000002": "dicom/p0000001/I0000002",
		"DICOM/P0000001/I0000003": "",
		"DICOM/P0000002/I0000001": "",
	} {
		got, ok := Resolve(strings.Split(id, "/"), "", pick)
		if ok != (want != "") || got != want {
			t.Errorf("Resolve(%s) = %q %v, want %q", id, got, ok, want)
		}
	}
	if got, ok := Resolve([]string{"DICOM", "P0000001", "I0000002"}, "", pick); !ok || got != "dicom/p0000001/I0000002" {
		t.Errorf("the exact name did not win: %q", got)
	}
}

// TestReadKeepsItsBounds guards the reading of an index: a DICOMDIR is read
// whole, one with more directory records than the bound is refused with the
// library's own error, a file that is not a DICOM file is refused, and a
// read whose context has ended stops with that context's error.
func TestReadKeepsItsBounds(t *testing.T) {
	root := t.TempDir()
	src := func(n string) string { return filepath.Join("..", "receive", "testdata", n) }
	idx := disc.Make(t, root, []disc.File{
		{ID: "DICOM/I0000001", Source: src("ct2n-6293.dcm")},
		{ID: "DICOM/I0000002", Source: src("MR_small.dcm")},
	})
	dd, err := Read(t.Context(), bytes.NewReader(idx))
	if err != nil {
		t.Fatal(err)
	}
	if len(dd.Records) < 4 {
		t.Fatalf("read %d records, want a patient, study, series and image for each file", len(dd.Records))
	}
	if _, err := read(t.Context(), bytes.NewReader(idx), len(dd.Records)-1); !errors.Is(err, fileset.ErrTooManyRecords) {
		t.Errorf("an index past the record bound: %v, want ErrTooManyRecords", err)
	}
	if _, err := Read(t.Context(), bytes.NewReader([]byte(strings.Repeat("x", 400)))); err == nil {
		t.Errorf("a file that is not DICOM was read as an index")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Read(ctx, bytes.NewReader(idx)); !errors.Is(err, context.Canceled) {
		t.Errorf("a read after its context ended: %v, want context.Canceled", err)
	}
}

// record is a directory record of the type, in use, naming the File ID when
// one is given.
func record(typ string, children ...*fileset.Record) *fileset.Record {
	r := &fileset.Record{Type: typ, InUse: true, Children: children}
	if typ == fileset.RecordImage {
		r.ReferencedFileID = []string{"I"}
	}
	return r
}

// TestLeavesPlacesEachFileUnderItsNearestRecords guards the walk of an index:
// files in tree order with the nearest patient, study and series above each,
// a record not in use left out with everything below it, a record met twice
// walked once, and a record the tree does not reach still named, with
// nothing above it.
func TestLeavesPlacesEachFileUnderItsNearestRecords(t *testing.T) {
	img1, img2, img3, gone, loose := record(fileset.RecordImage), record(fileset.RecordImage), record(fileset.RecordImage), record(fileset.RecordImage), record(fileset.RecordImage)
	series := record(fileset.RecordSeries, img1, img2)
	deleted := record(fileset.RecordSeries, gone)
	deleted.InUse = false
	study := record(fileset.RecordStudy, series, deleted, img3)
	patient := record(fileset.RecordPatient, study)
	series.Children = append(series.Children, img1) // met twice
	dd := &fileset.DICOMDIR{Roots: []*fileset.Record{patient}, Records: []*fileset.Record{patient, study, series, img1, img2, deleted, gone, img3, loose}}
	var got []*fileset.Record
	var above []Above
	Leaves(dd, func(r *fileset.Record, a Above) { got, above = append(got, r), append(above, a) })
	want := []*fileset.Record{img1, img2, img3, loose}
	if len(got) != len(want) {
		t.Fatalf("named %d files, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("file %d is not in tree order", i)
		}
	}
	if above[0] != (Above{Patient: patient, Study: study, Series: series}) || above[2] != (Above{Patient: patient, Study: study}) || above[3] != (Above{}) {
		t.Errorf("records above = %+v", above)
	}
}

// TestLeavesOfADeepChainTakeLinearTime guards the walk against an index that
// chains every record under the one before it: the records past MaxDepth are
// named as too deep, with nothing above them, and a chain twice as long takes
// about twice as long, not four times.
func TestLeavesOfADeepChainTakeLinearTime(t *testing.T) {
	chain := func(n int) *fileset.DICOMDIR {
		recs := make([]*fileset.Record, n)
		for i := n - 1; i >= 0; i-- {
			recs[i] = record(fileset.RecordImage)
			if i < n-1 {
				recs[i].Children = []*fileset.Record{recs[i+1]}
			}
		}
		return &fileset.DICOMDIR{Roots: recs[:1], Records: recs}
	}
	walk := func(n int) time.Duration {
		dd := chain(n)
		start := time.Now()
		named, deep := 0, 0
		Leaves(dd, func(_ *fileset.Record, a Above) {
			named++
			if a.TooDeep {
				deep++
			}
		})
		took := time.Since(start)
		if named != n || deep != n-MaxDepth {
			t.Fatalf("a chain of %d: named %d, %d too deep; want %d and %d", n, named, deep, n, n-MaxDepth)
		}
		return took
	}
	small, large := walk(50_000), walk(100_000)
	if large > 8*small+500*time.Millisecond {
		t.Errorf("a chain of 100,000 took %v, one of 50,000 %v: not linear", large, small)
	}
	if large > 10*time.Second {
		t.Errorf("a chain of 100,000 took %v", large)
	}
}
