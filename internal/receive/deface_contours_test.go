// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"fmt"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// withReferences replaces the series rs's contours reference (PS3.3
// C.8.8.5) with series, in one RT Referenced Study item naming study.
func withReferences(t *testing.T, rs *dataset.Dataset, study string, series []string) {
	t.Helper()
	uid := func(v string) *dataelem.DataElement {
		if len(v)%2 == 1 {
			v += "\x00"
		}
		return dataelem.NewDataElement(tag.New(0x0020, 0x000E), dataelem.UI, []byte(v))
	}
	seq := func(items ...*dataset.Dataset) *sequence.Sequence {
		s := sequence.New()
		for _, it := range items {
			if err := s.Append(it); err != nil {
				t.Fatal(err)
			}
		}
		return s
	}
	var items []*dataset.Dataset
	for _, u := range series {
		it := dataset.NewDataset()
		if err := it.Add(uid(u)); err != nil {
			t.Fatal(err)
		}
		items = append(items, it)
	}
	studyItem := dataset.NewDataset()
	ref := study
	if len(ref)%2 == 1 {
		ref += "\x00"
	}
	if err := studyItem.Add(dataelem.NewDataElement(tag.New(0x0008, 0x1155), dataelem.UI, []byte(ref))); err != nil {
		t.Fatal(err)
	}
	if err := studyItem.AddSequence(tag.New(0x3006, 0x0014), seq(items...)); err != nil {
		t.Fatal(err)
	}
	frame := dataset.NewDataset()
	if err := frame.AddSequence(tag.New(0x3006, 0x0012), seq(studyItem)); err != nil {
		t.Fatal(err)
	}
	rs.Remove(tag.New(0x3006, 0x0010))
	if err := rs.AddSequence(tag.New(0x3006, 0x0010), seq(frame)); err != nil {
		t.Fatal(err)
	}
}

// TestDefaceRequiredHoldsContoursItCannotCheck guards RT Structure Sets
// whose references cannot be checked where defacing is required (PS3.3
// C.8.8: a file is never trusted to be well formed): one naming more series
// than one lookup reads, and one none of whose references is a valid UID,
// are each held contours_unreadable, a cause of its own so a person sees
// that no defaced series was found. Without the hold, the first
// would be checked against a part of its references only, and the second
// archived for want of any series to check.
func TestDefaceRequiredHoldsContoursItCannotCheck(t *testing.T) {
	spec := testkit.DefaultHead()
	many := make([]string, maxContourRefs+1)
	for i := range many {
		many[i] = fmt.Sprintf("2.25.88%d", i)
	}
	for _, c := range []struct {
		name   string
		series []string
	}{
		{"past the lookup's bound", many},
		{"no valid UID", []string{"not.a..uid", "x"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
			rs, err := testkit.StructureSet(spec, "2.25.7700330", "2.25.7700330.1")
			if err != nil {
				t.Fatal(err)
			}
			withReferences(t, rs, spec.StudyUID, c.series)
			e.sendAll([][]byte{datasetBytes(t, rs)})
			e.settle(1)
			held := e.heldNow()
			if len(held) != 1 || held[0].Cause() != tenant.DefaceCauseContoursUnreadable {
				t.Fatalf("held %v, want the structure set held contours_unreadable", held)
			}
		})
	}
}

// TestDefaceRequiredFindsContoursSeriesByItsUID guards an RT Structure Set
// that comes after the series its contours are drawn on, in a later
// reception, its RT Referenced Study item naming a study other than the
// one the series came in: the catalog finds the series by its Series
// Instance UID whatever study the set names, so the set is decided by that
// series (archived beside a series that is not a head) rather than held
// awaiting a series that has come. Without the catalog's lookup it is held
// awaiting_referenced_series for ever.
func TestDefaceRequiredFindsContoursSeriesByItsUID(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	spec := testkit.DefaultHead()
	spec.Slices = 20
	series, err := testkit.HeadSeries(spec)
	if err != nil {
		t.Fatal(err)
	}
	var files [][]byte
	for _, ds := range series {
		ds.Remove(tag.New(0x0018, 0x0015))
		if err := ds.Add(dataelem.NewDataElement(tag.New(0x0018, 0x0015), dataelem.CS, "PELVIS")); err != nil {
			t.Fatal(err)
		}
		files = append(files, datasetBytes(t, ds))
	}
	e.sendAll(files)
	e.settle(1)
	rs, err := testkit.StructureSet(spec, "2.25.7700340", "2.25.7700340.1")
	if err != nil {
		t.Fatal(err)
	}
	withReferences(t, rs, "2.25.99999", []string{spec.SeriesUID})
	e.clock.Advance(time.Hour)
	e.sendAll([][]byte{datasetBytes(t, rs)})
	e.settle(2)
	if held := e.heldNow(); len(held) != 0 {
		t.Fatalf("%d files held, the first %v; want the set archived beside its series", len(held), held[0].Details)
	}
	if _, ok := e.archivedFiles()["2.25.7700340.1"]; !ok {
		t.Fatal("the structure set is not archived")
	}
}

// TestDefaceRequiredHoldsContoursUntilTheirSeriesIsArchived guards an RT
// Structure Set that comes before the series its contours are drawn on
// (PS3.3 C.8.8.5) where defacing is required: it is held deface_failed,
// awaiting_referenced_series, the series named, since whether that series
// will be defaced is not known yet. When the series comes, the contours are
// taken into its reception and decided after it: archived beside a series
// that is not a head, held contours_reference_defaced beside a head that
// was defaced. Without the hold, contours that come first are archived
// whatever the head they outline turns out to be.
func TestDefaceRequiredHoldsContoursUntilTheirSeriesIsArchived(t *testing.T) {
	for _, c := range []struct {
		name   string
		head   bool
		slices int
	}{
		{"a series that is not a head", false, 20},
		{"a head defaced", true, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
			spec := testkit.DefaultHead()
			if c.slices > 0 {
				spec.Slices = c.slices
			}
			rs, err := testkit.StructureSet(spec, "2.25.7700310", "2.25.7700310.1")
			if err != nil {
				t.Fatal(err)
			}
			e.sendAll([][]byte{datasetBytes(t, rs)})
			e.settle(1)
			held := e.heldNow()
			if len(held) != 1 || held[0].Cause() != tenant.DefaceCauseAwaitingReferenced ||
				held[0].Details["series_instance_uid"] != spec.SeriesUID {
				t.Fatalf("held %v, want the structure set held awaiting series %s", held, spec.SeriesUID)
			}
			if n := len(e.archivedFiles()); n != 0 {
				t.Fatalf("%d files archived before the series came", n)
			}

			series, err := testkit.HeadSeries(spec)
			if err != nil {
				t.Fatal(err)
			}
			var files [][]byte
			for _, ds := range series {
				if !c.head {
					// Body Part Examined (0018,0015): a part defacing leaves.
					ds.Remove(tag.New(0x0018, 0x0015))
					if err := ds.Add(dataelem.NewDataElement(tag.New(0x0018, 0x0015), dataelem.CS, "PELVIS")); err != nil {
						t.Fatal(err)
					}
				}
				files = append(files, datasetBytes(t, ds))
			}
			e.clock.Advance(time.Hour)
			e.sendAll(files)
			e.settle(2)
			archived := e.archivedFiles()
			held = e.heldNow()
			if !c.head {
				if len(held) != 0 {
					t.Fatalf("%d files held, the first %s %v; want the contours archived after their series", len(held), held[0].Reason, held[0].Details)
				}
				if _, ok := archived["2.25.7700310.1"]; !ok || len(archived) != spec.Slices+1 {
					t.Fatalf("%d files archived, the structure set among them %v; want the series and the contours", len(archived), ok)
				}
				return
			}
			if got, err := e.store.SeriesDefacing(e.ctx, spec.SeriesUID); err != nil || got == nil || !got.Defaced {
				t.Fatalf("the head's defacing: %v, %v", got, err)
			}
			if len(held) != 1 || held[0].Cause() != tenant.DefaceCauseContours {
				t.Fatalf("held %v, want the structure set held for the defaced head's contours", held)
			}
			if _, ok := archived["2.25.7700310.1"]; ok {
				t.Fatal("the contours of a defaced head were archived")
			}
		})
	}
}
