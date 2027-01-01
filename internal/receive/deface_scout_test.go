// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// scoutsOf renders n scout images of the head s lays out, whose Body Part
// Examined is part.
func scoutsOf(t *testing.T, s testkit.HeadSpec, n int, part string) []*dataset.Dataset {
	t.Helper()
	out := make([]*dataset.Dataset, n)
	for i := range out {
		ds, err := testkit.HeadScout(s, i, part)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = ds
	}
	return out
}

// defacingOf returns the catalog's defacing record of the series s lays
// out, nil for none.
func (e *env) defacingOf(s testkit.HeadSpec) *tenant.SeriesDefacing {
	e.t.Helper()
	got, err := e.store.SeriesDefacing(e.ctx, s.SeriesUID)
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

// wantRecord fails the test unless the series s lays out is recorded not
// defaced for reason, with no voxel changed.
func (e *env) wantRecord(s testkit.HeadSpec, reason string) {
	e.t.Helper()
	got := e.defacingOf(s)
	if got == nil || got.Defaced || got.Reason != reason || got.VoxelsChanged != 0 || got.Method == "" {
		e.t.Fatalf("the series' defacing is %+v, want not defaced for %s", got, reason)
	}
}

// wantHeld fails the test unless n files are held, each deface_failed for
// cause.
func (e *env) wantHeld(n int, cause string) []tenant.QuarantinedFile {
	e.t.Helper()
	held := e.heldNow()
	if len(held) != n {
		e.t.Fatalf("%d files held, want %d for %s", len(held), n, cause)
	}
	for _, q := range held {
		if q.Reason != tenant.QuarantineDefaceFailed || q.Cause() != cause {
			e.t.Fatalf("a file is held %s %v, want deface_failed for %s", q.Reason, q.Details, cause)
		}
	}
	return held
}

// wantArchived fails the test unless n files are archived.
func (e *env) wantArchived(n int) map[string]archivedFile {
	e.t.Helper()
	got := e.archivedFiles()
	if len(got) != n {
		e.t.Fatalf("%d files archived, want %d", len(got), n)
	}
	return got
}

// wantFaceFilled fails the test unless every slice of files is archived
// with its face filled and its brain as it was.
func wantFaceFilled(t *testing.T, e *env, s testkit.HeadSpec, files [][]byte) {
	t.Helper()
	face, kept, brain := faceCount(t, e, s, files, 0, s.Slices)
	if face == 0 || brain != 0 || float64(kept) > 0.05*float64(face) {
		t.Fatalf("%d of the head's %d face voxels kept their tissue, and %d brain voxels changed", kept, face, brain)
	}
}

// TestDefaceTakesAHeadWithItsScout guards a head series that holds a scout
// image (Image Type LOCALIZER) of its own, as many scanners file one. The
// slices are defaced as a head without a scout is, to the same pixels. The
// scout, a sagittal plane that shows the profile, is held under required
// while the slices are archived and recorded defaced; under on it is
// archived as it came, and the series is recorded partly_defaced, never
// defaced, since it holds a picture of the face. Without the scout judged
// apart the one image leaves the whole head archived with its face and no
// record, under required too.
func TestDefaceTakesAHeadWithItsScout(t *testing.T) {
	spec := testkit.DefaultHead()
	files := headFiles(t, spec)
	scout := datasetBytes(t, scoutsOf(t, spec, 1, "HEAD")[0])
	plain := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	plain.sendAll(files)
	plain.settle(1)
	alone := plain.wantArchived(spec.Slices)

	for _, mode := range []tenant.DefaceMode{tenant.DefaceRequired, tenant.DefaceOn} {
		t.Run(string(mode), func(t *testing.T) {
			e := newEnv(t, envOptions{deface: mode})
			// The scout comes first, as a scanner sends it.
			e.sendAll(append([][]byte{scout}, files...))
			e.settle(1)
			got := e.defacingOf(spec)
			if mode == tenant.DefaceRequired {
				held := e.wantHeld(1, "localizer")
				if held[0].SOPInstanceUID != sopOf(t, scout) {
					t.Fatalf("the file held is %s, want the scout", held[0].SOPInstanceUID)
				}
				if got == nil || !got.Defaced || got.VoxelsChanged == 0 {
					t.Fatalf("the series' defacing is %+v, want defaced", got)
				}
			} else {
				e.wantHeld(0, "")
				if got == nil || got.Defaced || got.Reason != tenant.DefaceCausePartly || got.VoxelsChanged == 0 {
					t.Fatalf("the series' defacing is %+v, want partly_defaced", got)
				}
			}
			archived := e.archivedFiles()
			if mode == tenant.DefaceOn {
				a, ok := archived[sopOf(t, scout)]
				if !ok {
					t.Fatal("the scout is not archived")
				}
				c, err := header.Whole(bytes.NewReader(scout), int64(len(scout)), 1<<30)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(a.c.PixelValue(), c.PixelValue()) {
					t.Fatal("the scout's pixels changed")
				}
				delete(archived, sopOf(t, scout))
			}
			wantFaceFilled(t, e, spec, files)
			if len(archived) != len(alone) {
				t.Fatalf("%d slices archived, want %d", len(archived), len(alone))
			}
			for uid, a := range archived {
				if !bytes.Equal(a.c.PixelValue(), alone[uid].c.PixelValue()) {
					t.Fatalf("the slice %s is defaced to other pixels than in the series without a scout", uid)
				}
			}
		})
	}
}

// TestDefaceJudgesASeriesOfScouts guards a series of scout images alone:
// those that may show a face (Body Part Examined names the head, or no
// part, or the cervical spine, whose scout runs up over the face) are held
// under required and archived under on, and those that name another part are archived under both; every series archived is recorded
// localizer. Without it each is archived with no record.
func TestDefaceJudgesASeriesOfScouts(t *testing.T) {
	spec := testkit.DefaultHead()
	for _, c := range []struct {
		name, part string
		mode       tenant.DefaceMode
		held       bool
	}{
		{"head, required", "HEAD", tenant.DefaceRequired, true},
		{"no part, required", "", tenant.DefaceRequired, true},
		{"cervical spine, required", "CSPINE", tenant.DefaceRequired, true},
		{"spine, required", "SPINE", tenant.DefaceRequired, false},
		{"whole body, required", "WHOLEBODY", tenant.DefaceRequired, true},
		{"chest, required", "CHEST", tenant.DefaceRequired, false},
		{"head, on", "HEAD", tenant.DefaceOn, false},
		{"chest, on", "CHEST", tenant.DefaceOn, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, envOptions{deface: c.mode})
			var files [][]byte
			for _, ds := range scoutsOf(t, spec, 3, c.part) {
				files = append(files, datasetBytes(t, ds))
			}
			e.sendAll(files)
			e.settle(1)
			if c.held {
				e.wantHeld(3, "localizer")
				e.wantArchived(0)
				if got := e.defacingOf(spec); got != nil {
					t.Fatalf("a series held whole is recorded %+v", *got)
				}
				return
			}
			e.wantHeld(0, "")
			e.wantArchived(3)
			e.wantRecord(spec, "localizer")
		})
	}
}

// TestDefaceRecordsWhatItLeavesAlone guards the record of a series defacing
// looks at and leaves as it came: one labeled as another part of the body
// and one of a wider field of view than a head's, both too short to hold a
// head, are archived under on and required alike, recorded not_a_head; a wide
// one labeled as the head that shows none is recorded head_not_found_in_view
// under on, and a stack too short to be a volume not_a_volume. Without the record nothing tells such a
// series, which can show a face, from one defacing never saw.
func TestDefaceRecordsWhatItLeavesAlone(t *testing.T) {
	for _, c := range []struct {
		name, reason string
		modes        []tenant.DefaceMode
		spec         func(*testkit.HeadSpec)
		part         string
	}{
		{"labeled as the cervical spine", "not_a_head", []tenant.DefaceMode{tenant.DefaceOn, tenant.DefaceRequired}, func(*testkit.HeadSpec) {}, "CSPINE"},
		{"a field of view of 500 mm", "not_a_head", []tenant.DefaceMode{tenant.DefaceOn, tenant.DefaceRequired}, func(s *testkit.HeadSpec) {
			s.Rows, s.Cols, s.Pixel, s.Origin = 100, 100, 5, [3]float64{-247.5, -247.5, -95}
		}, ""},
		{"a head's 500 mm that show none", "head_not_found_in_view", []tenant.DefaceMode{tenant.DefaceOn}, func(s *testkit.HeadSpec) {
			s.Rows, s.Cols, s.Pixel, s.Origin = 100, 100, 5, [3]float64{-247.5, -247.5, -95}
		}, "HEAD"},
		{"five slices", "not_a_volume", []tenant.DefaceMode{tenant.DefaceOn}, func(s *testkit.HeadSpec) { s.Slices = 5 }, "HEAD"},
	} {
		for _, mode := range c.modes {
			t.Run(c.name+", "+string(mode), func(t *testing.T) {
				e := newEnv(t, envOptions{deface: mode})
				spec := testkit.DefaultHead()
				spec.Slices = 30
				c.spec(&spec)
				series, err := testkit.HeadSeries(spec)
				if err != nil {
					t.Fatal(err)
				}
				var files [][]byte
				for _, ds := range series {
					setText(t, ds, tag.New(0x0018, 0x0015), dataelem.CS, c.part)
					files = append(files, datasetBytes(t, ds))
				}
				e.sendAll(files)
				e.settle(1)
				e.wantHeld(0, "")
				e.wantArchived(spec.Slices)
				e.wantRecord(spec, c.reason)
			})
		}
	}
}

// TestDefaceHoldsAnUntypedImageOfAnotherPlane guards an image of another
// orientation and matrix in a head series that is not typed LOCALIZER: the
// series is held whole under required, mixed_geometry, since which of its
// planes are the head's is not said. Taking such an image out of the stack
// would archive the rest of a series that is held.
func TestDefaceHoldsAnUntypedImageOfAnotherPlane(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	spec := testkit.DefaultHead()
	spec.Slices = 30
	odd := scoutsOf(t, spec, 1, "HEAD")[0]
	setText(t, odd, tag.New(0x0008, 0x0008), dataelem.CS, `ORIGINAL\PRIMARY\SAGITTAL `)
	e.sendAll(headFiles(t, spec, odd))
	e.settle(1)
	e.wantHeld(spec.Slices+1, "mixed_geometry")
	e.wantArchived(0)
}

// TestDefaceKeepsAHeldScoutOutOfLaterReceptions guards a head series whose
// first part, a scout and 19 slices, comes before the rest where defacing
// is required: the slices are held awaiting the series and taken into the
// reception of the rest, defaced as one volume, and the scout stays held
// as it is, since no later slice changes what it shows. Taken in too, it
// would be released and held again at each reception of its series.
func TestDefaceKeepsAHeldScoutOutOfLaterReceptions(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	spec := testkit.DefaultHead()
	files := headFiles(t, spec)
	scout := datasetBytes(t, scoutsOf(t, spec, 1, "")[0])
	e.sendAll(append([][]byte{scout}, files[:19]...))
	e.settle(1)
	causes := map[string]int{}
	var id string
	for _, q := range e.heldNow() {
		causes[q.Cause()]++
		if q.Cause() == "localizer" {
			id = q.ID
		}
	}
	if causes["localizer"] != 1 || causes[tenant.DefaceCauseAwaiting] != 19 || len(causes) != 2 {
		t.Fatalf("held for %v, want the scout and the 19 slices", causes)
	}
	e.clock.Advance(time.Hour)
	e.sendAll(files[19:])
	e.settle(2)
	if held := e.wantHeld(1, "localizer"); held[0].ID != id {
		t.Fatalf("the scout is held anew as %s, was %s", held[0].ID, id)
	}
	e.wantArchived(spec.Slices)
	wantFaceFilled(t, e, spec, files)
	if got := e.defacingOf(spec); got == nil || !got.Defaced {
		t.Fatalf("the series' defacing is %+v, want defaced", got)
	}
}

// TestDefaceLaterScoutJoinsADefacedHead guards a scout that comes after its
// head was archived defaced: under required it is held, whatever part it
// names, and the record stays defaced; under on it is archived, and the
// series no longer reads as defaced.
func TestDefaceLaterScoutJoinsADefacedHead(t *testing.T) {
	spec := testkit.DefaultHead()
	files := headFiles(t, spec)
	for _, c := range []struct {
		name, part, cause string
		mode              tenant.DefaceMode
	}{
		{"required", "HEAD", "localizer", tenant.DefaceRequired},
		{"required, another part", "CHEST", tenant.DefaceCausePartly, tenant.DefaceRequired},
		{"on", "HEAD", "", tenant.DefaceOn},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, envOptions{deface: c.mode})
			e.sendAll(files)
			e.settle(1)
			e.clock.Advance(time.Hour)
			e.sendAll([][]byte{datasetBytes(t, scoutsOf(t, spec, 1, c.part)[0])})
			e.settle(2)
			got := e.defacingOf(spec)
			if c.mode == tenant.DefaceOn {
				e.wantHeld(0, "")
				if got == nil || got.Defaced || got.Reason != tenant.DefaceCausePartly || got.VoxelsChanged == 0 {
					t.Fatalf("the series' defacing is %+v, want partly_defaced with the voxels its slices had filled", got)
				}
				return
			}
			e.wantHeld(1, c.cause)
			if got == nil || !got.Defaced {
				t.Fatalf("the series' defacing is %+v, want defaced", got)
			}
		})
	}
}

// TestDefaceResentHeadWithItsScoutIsADuplicate guards a head and its scout
// archived under on and sent again whole: the slices are compared with
// their defaced copies and the scout with itself, all duplicates. Without
// the scout judged apart in the comparison every slice is compared with its
// face and held as a different file.
func TestDefaceResentHeadWithItsScoutIsADuplicate(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceOn})
	spec := testkit.DefaultHead()
	files := headFiles(t, spec, scoutsOf(t, spec, 1, "HEAD")...)
	e.sendAll(files)
	e.settle(1)
	e.wantArchived(len(files))
	e.clock.Advance(time.Hour)
	// In another transfer syntax, so that no file is the same by the checksum
	// it was received with and each is compared with the one archived.
	e.sendAll(headFilesIn(t, spec, implicitLittle, scoutsOf(t, spec, 1, "HEAD")...))
	rs := e.settle(2)
	e.wantHeld(0, "")
	for _, r := range rs {
		if r.Arrival == 2 && r.Counts.FilesDuplicate != int64(len(files)) {
			t.Fatalf("the re-sent reception counts %+v, want %d duplicates", r.Counts, len(files))
		}
	}
}

// TestDefaceKeepsAnUnrecordedSeriesUnrecorded guards a series archived while
// defacing was off, which a later part joins once it is on: a part too
// short to judge, or a scout that may show a face. The series keeps no
// record, so a list of the series without one still finds the instances
// defacing never looked at; recorded localizer, a head with its face would
// read as a series of scouts.
func TestDefaceKeepsAnUnrecordedSeriesUnrecorded(t *testing.T) {
	spec := testkit.DefaultHead()
	spec.Slices = 30
	files := headFiles(t, spec)
	t.Run("ten slices", func(t *testing.T) { laterPartOfAnUnjudgedSeries(t, spec, files[:20], files[20:]) })
	t.Run("a scout", func(t *testing.T) {
		laterPartOfAnUnjudgedSeries(t, spec, files, [][]byte{datasetBytes(t, scoutsOf(t, spec, 1, "HEAD")[0])})
	})
}

// laterPartOfAnUnjudgedSeries archives first while defacing is off and
// later once it is on, and fails the test unless all are archived and the
// series s lays out has no record.
func laterPartOfAnUnjudgedSeries(t *testing.T, s testkit.HeadSpec, first, later [][]byte) {
	t.Helper()
	e := newEnv(t, envOptions{deface: tenant.DefaceOn})
	setMode := func(m tenant.DefaceMode) {
		if _, err := e.store.UpdateReceiver(e.ctx, tenant.Receiver{Name: "dimse", Deface: m, DefaceByInstallation: m != tenant.DefaceFollow},
			[]tenant.ReceiverField{tenant.FieldDeface}, t0, e.audit(), nil); err != nil {
			t.Fatal(err)
		}
	}
	setMode(tenant.DefaceOff)
	e.sendAll(first)
	e.settle(1)
	setMode(tenant.DefaceFollow)
	e.clock.Advance(time.Hour)
	e.sendAll(later)
	e.settle(2)
	e.wantArchived(len(first) + len(later))
	if got := e.defacingOf(s); got != nil {
		t.Fatalf("the series is recorded %+v, want no record", *got)
	}
}

// TestDefaceRecordsWhatFollowsAScout guards the record of a series whose
// scout, of another part of the body, came before its head under on: once
// the head arrives and cannot be defaced (a slice is missing) the record
// names that. Left at localizer it would say the series holds scouts alone,
// and a masked key, which is not told of a localizer, would read no record
// of a head archived with its face.
func TestDefaceRecordsWhatFollowsAScout(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceOn})
	spec := testkit.DefaultHead()
	spec.Slices = 40
	files := headFiles(t, spec)
	e.sendAll([][]byte{datasetBytes(t, scoutsOf(t, spec, 1, "KNEE")[0])})
	e.settle(1)
	e.wantRecord(spec, "localizer")
	e.clock.Advance(time.Hour)
	e.sendAll(slices.Delete(files, 20, 21))
	e.settle(2)
	e.wantArchived(spec.Slices)
	e.wantRecord(spec, "gap")
}

// TestDefaceHoldsAScoutOfAnotherModality guards a series whose scout is of
// another modality than its slices, where defacing is required: which of
// the two the series is cannot be told, so it is held whole, as a series
// that mixes MR and CT is. Judged apart, the slices of a wide field of view
// would be archived with whatever face they show, and so would the scout
// that names another part.
func TestDefaceHoldsAScoutOfAnotherModality(t *testing.T) {
	for _, c := range []struct {
		name, part string
		spec       func(*testkit.HeadSpec)
	}{
		{"slices of a field of view of 500 mm", "HEAD", func(s *testkit.HeadSpec) {
			s.Rows, s.Cols, s.Pixel, s.Origin = 100, 100, 5, [3]float64{-247.5, -247.5, -95}
		}},
		{"a scout of the knee", "KNEE", func(*testkit.HeadSpec) {}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
			spec := testkit.DefaultHead()
			spec.Slices = 30
			c.spec(&spec)
			ct := spec
			ct.Modality = "CT"
			e.sendAll(headFiles(t, spec, scoutsOf(t, ct, 1, c.part)...))
			e.settle(1)
			e.wantHeld(spec.Slices+1, tenant.DefaceCauseAwaiting)
			e.wantArchived(0)
		})
	}
}

// TestDefaceReleasedScoutKeepsWhatWasDefaced guards a head archived defaced
// whose held scout an admin of the installation then releases with its
// face: the series is recorded partly_defaced with the measures of the
// slices defaced before, which nothing else keeps; and the slices sent
// again alone, in another transfer syntax, are the instances held, compared
// with their defaced copies although the series is no longer defaced whole.
func TestDefaceReleasedScoutKeepsWhatWasDefaced(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	spec := testkit.DefaultHead()
	scout := datasetBytes(t, scoutsOf(t, spec, 1, "HEAD")[0])
	e.sendAll(append(headFiles(t, spec), scout))
	e.settle(1)
	held := e.wantHeld(1, "localizer")
	before := e.defacingOf(spec)
	if before == nil || !before.Defaced || before.VoxelsChanged == 0 {
		t.Fatalf("the head's defacing is %+v, want defaced", before)
	}
	e.clock.Advance(time.Hour)
	e.releaseUndefaced(held, sopOf(t, scout))
	e.settle(2)
	e.wantArchived(spec.Slices + 1)
	want := *before
	want.Defaced, want.Reason = false, tenant.DefaceCausePartly
	if got := e.defacingOf(spec); got == nil || *got != want {
		t.Fatalf("the series' defacing is %+v, want %+v", got, want)
	}
	e.clock.Advance(time.Hour)
	e.sendAll(headFilesIn(t, spec, implicitLittle))
	e.settle(3)
	if n := len(e.heldNow()); n != 0 {
		t.Fatalf("%d of the slices sent again are held as different files", n)
	}
	e.wantArchived(spec.Slices + 1)
}

// TestDefaceReleasedSliceSentAgainIsADuplicate guards a slice released with
// its face into a head whose other slices were then defaced: when the head
// is sent again in another transfer syntax, that slice is the instance held
// as it came. Compared only as the engine would deface it now, it would be
// held as a different file.
func TestDefaceReleasedSliceSentAgainIsADuplicate(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	spec := testkit.DefaultHead()
	spec.Origin[2] = -65 // the first slice goes through the face
	files := headFiles(t, spec)
	e.sendAll(files[:19])
	e.settle(1)
	e.clock.Advance(time.Hour)
	released := e.releaseUndefaced(e.heldNow(), sopOf(t, files[0]))
	e.settle(2)
	e.clock.Advance(time.Hour)
	e.sendAll(files[19:])
	e.settle(3)
	e.wantArchived(spec.Slices)
	if face, kept, _ := faceCount(t, e, spec, files, 0, 1); face == 0 || kept != face {
		t.Fatalf("the released slice has %d face voxels and keeps %d, want a face kept whole", face, kept)
	}
	if got := e.defacingOf(spec); got == nil || got.Reason != tenant.DefaceCausePartly || got.VoxelsChanged == 0 {
		t.Fatalf("the series' defacing is %+v, want partly_defaced with voxels changed", got)
	}
	e.clock.Advance(time.Hour)
	e.sendAll(headFilesIn(t, spec, implicitLittle))
	e.settle(4)
	for _, q := range e.heldNow() {
		if q.SOPInstanceUID == released.SOPInstanceUID {
			t.Fatalf("the released slice sent again is held (%s), want a duplicate", q.Reason)
		}
	}
	e.wantArchived(spec.Slices)
}

// TestDefaceFindsAHeadLabeledAsAnotherPart guards a head whose Body Part
// Examined names another part of the body, as technologists leave it from the
// scan before: under required each slice is archived with its face filled and
// the series recorded defaced. Judged by the label it was archived with its
// face, recorded not_a_head.
func TestDefaceFindsAHeadLabeledAsAnotherPart(t *testing.T) {
	spec := testkit.DefaultHead()
	series, err := testkit.HeadSeries(spec)
	if err != nil {
		t.Fatal(err)
	}
	var files [][]byte
	for _, ds := range series {
		setText(t, ds, tag.New(0x0018, 0x0015), dataelem.CS, "CHEST ")
		files = append(files, datasetBytes(t, ds))
	}
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	e.sendAll(files)
	e.settle(1)
	e.wantHeld(0, "")
	wantFaceFilled(t, e, spec, files)
	if got := e.defacingOf(spec); got == nil || !got.Defaced || got.VoxelsChanged == 0 {
		t.Fatalf("the series' defacing is %+v, want defaced", got)
	}
}

// TestDefaceHoldsAWideHeadViewThatShowsNoHead guards a series labeled as the
// head whose field of view is a body's and in which none is found: under
// required it is held whole, head_not_found_in_view, since a label that says
// head is not overruled by a look that found nothing.
func TestDefaceHoldsAWideHeadViewThatShowsNoHead(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	spec := testkit.DefaultHead()
	spec.Slices, spec.Rows, spec.Cols, spec.Pixel, spec.Origin = 30, 100, 100, 5, [3]float64{-247.5, -247.5, -95}
	e.sendAll(headFiles(t, spec))
	e.settle(1)
	e.wantArchived(0)
	e.wantHeld(spec.Slices, "head_not_found_in_view")
}

// TestDefaceLaterPartWithoutAHeadIsHeld guards a series of the whole body that
// comes in two receptions, the part with the head first: that part is defaced
// and recorded, and the later part, in which no head is, is held under
// required as partly_defaced, since a series recorded defaced would otherwise
// hold images that were not. The later part sent alone, before any head, is
// archived: it shows none.
func TestDefaceLaterPartWithoutAHeadIsHeld(t *testing.T) {
	spec := testkit.DefaultHead()
	labeled := func(s testkit.HeadSpec, uids string) [][]byte {
		series, err := testkit.HeadSeries(s)
		if err != nil {
			t.Fatal(err)
		}
		var out [][]byte
		for i, ds := range series {
			setText(t, ds, tag.New(0x0018, 0x0015), dataelem.CS, "WHOLEBODY ")
			setText(t, ds, tag.New(0x0008, 0x0018), dataelem.UI, fmt.Sprintf("2.25.%s%04d", uids, i))
			out = append(out, datasetBytes(t, ds))
		}
		return out
	}
	// The later part lies below the head, in air alone, and its instances
	// have UIDs of their own.
	below := spec
	below.Slices, below.Origin[2] = 30, spec.Origin[2]-600
	later := labeled(below, "7700401")
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	e.sendAll(labeled(spec, "7700301"))
	e.settle(1)
	e.clock.Advance(time.Hour)
	e.sendAll(later)
	e.settle(2)
	e.wantHeld(below.Slices, tenant.DefaceCausePartly)
	if got := e.defacingOf(spec); got == nil || !got.Defaced {
		t.Fatalf("the series' defacing is %+v, want defaced", got)
	}

	alone := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	alone.sendAll(later)
	alone.settle(1)
	alone.wantHeld(0, "")
	alone.wantArchived(below.Slices)
	alone.wantRecord(spec, "not_a_head")
}
