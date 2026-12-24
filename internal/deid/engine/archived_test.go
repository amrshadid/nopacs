// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
)

// TestArchivedUIDsAreKeptAndAreNoNeedles guards Reception.Archived: a UID
// the caller proved is the archive's own stays as it is wherever the UID
// action meets it, at the top level and inside a reference sequence, and is
// no needle of the check after, even where the profile removes another copy
// of it; every other UID of the same file is remapped as always.
func TestArchivedUIDsAreKeptAndAreNoNeedles(t *testing.T) {
	const study, source, fresh = "2.25.111", "2.25.222", "2.25.333"
	en := newTestEngine(t, testKeys, Options{},
		rule("study", kw("StudyInstanceUID"), aUID),
		rule("sop", kw("SOPInstanceUID"), aUID),
		rule("ref", kw("ReferencedSOPInstanceUID"), aUID),
		rule("drop", kw("RequestedProcedureID"), aRemove))
	mk := func() *dataset.Dataset {
		return build(t,
			el{0x0020000D, "UI", study},
			el{0x00080018, "UI", fresh},
			el{0x00081140, "SQ", []*dataset.Dataset{build(t, el{0x00081155, "UI", source})}},
			el{0x00401001, "SH", "x"},
		)
	}
	ds := mk()
	rec, err := en.Apply(context.Background(), ds, Reception{Archived: map[string]bool{study: true, source: true}})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := text(ds, 0x0020000D); v != study {
		t.Errorf("the archived Study Instance UID became %q", v)
	}
	if v, _ := text(item(t, ds, 0x00081140, 0), 0x00081155); v != source {
		t.Errorf("the archived reference became %q", v)
	}
	if v, _ := text(ds, 0x00080018); v != RemapUID(testKeys.UID, fresh) {
		t.Errorf("a UID not archived is %q, not remapped", v)
	}
	for _, n := range rec.Needles {
		if n.Kind == NeedleUID && (n.Value == study || n.Value == source) {
			t.Errorf("the archived UID %s is a needle", n.Value)
		}
	}
	// Without the set, the same file is remapped whole: the set alone keeps.
	ds = mk()
	if _, err := en.Apply(context.Background(), ds, Reception{}); err != nil {
		t.Fatal(err)
	}
	if v, _ := text(ds, 0x0020000D); v == study {
		t.Error("with no archived set the Study Instance UID was kept")
	}
}

// TestJoinedFilesOwnSeriesIsRemapped guards the one exception to
// Reception.Archived: the file's own Series Instance UID is remapped even
// when the archive holds the value, so a result is a new series of its study
// and never an instance of a source series, while the same value named as a
// reference (Referenced Series Sequence) stays the archive's.
func TestJoinedFilesOwnSeriesIsRemapped(t *testing.T) {
	const series = "2.25.444"
	en := newTestEngine(t, testKeys, Options{},
		rule("series", kw("SeriesInstanceUID"), aUID))
	ds := build(t,
		el{0x0020000E, "UI", series},
		el{0x00081115, "SQ", []*dataset.Dataset{build(t, el{0x0020000E, "UI", series})}},
	)
	if _, err := en.Apply(context.Background(), ds, Reception{Archived: map[string]bool{series: true}}); err != nil {
		t.Fatal(err)
	}
	if v, _ := text(ds, 0x0020000E); v != RemapUID(testKeys.UID, series) {
		t.Errorf("the file's own Series Instance UID is %q, want its remapping", v)
	}
	if v, _ := text(item(t, ds, 0x00081115, 0), 0x0020000E); v != series {
		t.Errorf("the archived series named as a reference became %q", v)
	}
}

// TestRemovedArchivedUIDIsNoNeedle guards the needle rule for the archive's
// own UIDs: a Frame of Reference UID the archive holds, removed by a rule
// where the file holds it, is no needle, so the check after does not hold
// the file for the same value kept where the file names it as a reference.
func TestRemovedArchivedUIDIsNoNeedle(t *testing.T) {
	const frame = "2.25.555"
	en := newTestEngine(t, testKeys, Options{},
		rule("frame", kw("FrameOfReferenceUID"), aRemove),
		rule("ref", kw("ReferencedSOPInstanceUID"), aUID))
	ds := build(t,
		el{0x00200052, "UI", frame},
		el{0x00081140, "SQ", []*dataset.Dataset{build(t, el{0x00081155, "UI", frame})}},
	)
	rec, err := en.Apply(context.Background(), ds, Reception{Archived: map[string]bool{frame: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ds.Get(0x00200052); ok {
		t.Error("the Frame of Reference UID was not removed")
	}
	for _, n := range rec.Needles {
		if n.Value == frame {
			t.Errorf("the archived Frame of Reference UID removed by a rule is a needle at %s", n.Path)
		}
	}
}

// TestUIDValuesWalksEveryDepthAndIsBounded guards UIDValues: every
// unregistered UI value of a data set is returned once, those inside
// sequences and multi-valued ones included, registered ones left out, and
// a file holding more than the bound is refused rather than cut.
func TestUIDValuesWalksEveryDepthAndIsBounded(t *testing.T) {
	ds := build(t,
		el{0x0020000D, "UI", "2.25.1"},
		el{0x00080016, "UI", ctImageStorage},
		el{0x00081115, "SQ", []*dataset.Dataset{build(t,
			el{0x0020000E, "UI", "2.25.2"},
			el{0x00081140, "SQ", []*dataset.Dataset{build(t, el{0x00081155, "UI", `2.25.3\2.25.1`})}},
		)}},
	)
	got, ok := UIDValues(ds, 10)
	if !ok || strings.Join(got, ",") != "2.25.1,2.25.2,2.25.3" {
		t.Fatalf("UIDValues = %v, %v", got, ok)
	}
	if _, ok := UIDValues(ds, 2); ok {
		t.Error("three UIDs passed a bound of two")
	}
}
