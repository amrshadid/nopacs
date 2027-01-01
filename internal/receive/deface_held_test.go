// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestNoDefacedRecordWhenTheCheckHoldsEverySlice guards a head volume that is
// defaced and whose every defaced copy the check after de-identification then
// holds, in a series that also brings an object of raw data: the raw data
// alone is archived, so no record says that the series is defaced. Without it
// the catalog answers a defaced series that holds no image, and contours drawn
// on it would be judged by that record.
func TestNoDefacedRecordWhenTheCheckHoldsEverySlice(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired, deid: &deidOptions{}})
	spec := testkit.DefaultHead()
	spec.Slices = 100
	// Each file passes the check as de-identified, and is held at its second
	// check, the one of its defaced copy.
	var mu sync.Mutex
	seen := map[string]int{}
	e.check.setFind(func(uid string) *check.Residual {
		mu.Lock()
		defer mu.Unlock()
		if seen[uid]++; seen[uid] < 2 {
			return nil
		}
		return &check.Residual{First: check.Finding{Path: "00100010", Kind: check.KindName}, Total: 1}
	})
	files := headFiles(t, spec)
	raw := rawDataOf(t, spec, files[0])
	e.sendAll(append(files, raw))
	e.settle(1)
	held := e.held()
	if len(held) != spec.Slices {
		t.Fatalf("%d files held, want all %d", len(held), spec.Slices)
	}
	for _, q := range held {
		if q.Reason != tenant.QuarantineResidualValue {
			t.Fatalf("a file is held %s %v, want what the check found", q.Reason, q.Details)
		}
	}
	if got := e.onlySeries(); got.SeriesUID != remapped(spec.SeriesUID) {
		t.Fatalf("the raw data is archived in series %s", got.SeriesUID)
	}
	got, err := e.store.SeriesDefacing(e.ctx, remapped(spec.SeriesUID))
	if err != nil || got != nil {
		t.Fatalf("the record of a series none of whose images was archived: %+v, %v; want none", got, err)
	}
	wantContoursAwaiting(t, e, spec, "2.25.7700360", remapped(spec.SeriesUID), 2)
}

// rawDataOf is an object of raw data of the series s lays out, made of file,
// a slice of it: what a scanner may file beside its images.
func rawDataOf(t *testing.T, s testkit.HeadSpec, file []byte) []byte {
	t.Helper()
	return rewrite(t, file, "", func(ds *dataset.Dataset) {
		for tg, v := range map[tag.Tag]string{tag.New(0x0008, 0x0016): "1.2.840.10008.5.1.4.1.1.66", tag.New(0x0008, 0x0018): s.SeriesUID + ".9999"} {
			ds.Remove(tg)
			if err := ds.Add(dataelem.NewDataElement(tg, dataelem.UI, v)); err != nil {
				t.Fatal(err)
			}
		}
		ds.Remove(tag.New(0x7FE0, 0x0010))
	})
}

// wantContoursAwaiting sends an RT Structure Set named uid, drawn on the
// series s lays out, as the n-th reception, and fails the test unless it is
// held awaiting that series, by the UID the archive gives it.
func wantContoursAwaiting(t *testing.T, e *env, s testkit.HeadSpec, uid, series string, n int) {
	t.Helper()
	rs, err := testkit.StructureSet(s, uid, uid+".1")
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Hour)
	e.sendAll([][]byte{datasetBytes(t, rs)})
	e.settle(n)
	e.wantContoursHeld(series)
}

// wantContoursHeld fails the test unless one RT Structure Set is held, awaiting
// the series.
func (e *env) wantContoursHeld(series string) {
	e.t.Helper()
	n := 0
	for _, q := range e.heldNow() {
		if q.SOPClassUID != rtStructureSetClass {
			continue
		}
		n++
		if q.Cause() != tenant.DefaceCauseAwaitingReferenced || q.Details["series_instance_uid"] != series {
			e.t.Fatalf("the contours are held %s %v, want awaiting the series %s", q.Reason, q.Details, series)
		}
	}
	if n != 1 {
		e.t.Fatalf("%d structure sets are held, want the one drawn on a series whose images are held", n)
	}
}

// TestContoursAwaitAHeadHeldBesideItsRawData guards an RT Structure Set drawn
// on a head whose slices are held, for a reason of the engine's, while another
// object of the series is archived: the catalog then holds the series, but no
// image of it, so the contours, whose outline of the body draws the face, are
// held awaiting it: with the slices, after them, and still once a person
// rejected the slices. Without it the series in the catalog is taken for an
// archived head that kept its face, and the contours are archived.
func TestContoursAwaitAHeadHeldBesideItsRawData(t *testing.T) {
	for _, c := range []struct {
		name, cause string
		files       func(t *testing.T, s testkit.HeadSpec) [][]byte
	}{
		{"a slice missing", "gap", func(t *testing.T, s testkit.HeadSpec) [][]byte {
			return slices.Delete(headFiles(t, s), 20, 21)
		}},
		{"a child", tenant.DefaceCauseOutsideProvenSize, func(t *testing.T, s testkit.HeadSpec) [][]byte {
			s.Slices = testkit.DefaultHead().Slices
			files := headFiles(t, s)
			files[0] = rewrite(t, files[0], "", func(ds *dataset.Dataset) {
				if err := ds.Add(dataelem.NewDataElement(tag.New(0x0010, 0x1010), dataelem.AS, "005Y")); err != nil {
					t.Fatal(err)
				}
			})
			return files
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			spec := testkit.DefaultHead()
			spec.Slices = 40
			files := c.files(t, spec)
			e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
			e.sendAll(append(files, rawDataOf(t, spec, files[1])))
			e.settle(1)
			held := e.wantHeld(len(files), c.cause)
			e.wantArchived(1)
			wantContoursAwaiting(t, e, spec, "2.25.7700361", spec.SeriesUID, 2)
			if c.cause != "gap" {
				return
			}
			for _, q := range append(held, e.heldNow()...) {
				if _, err := e.store.RejectQuarantined(e.ctx, q.ID, "not wanted", e.clock.Now(), e.audit(), nil); err != nil {
					t.Fatal(err)
				}
			}
			wantContoursAwaiting(t, e, spec, "2.25.7700362", spec.SeriesUID, 3)
		})
	}
	t.Run("in the same reception", func(t *testing.T) {
		spec := testkit.DefaultHead()
		spec.Slices = 40
		rs, err := testkit.StructureSet(spec, "2.25.7700363", "2.25.7700363.1")
		if err != nil {
			t.Fatal(err)
		}
		files := slices.Delete(headFiles(t, spec, rs), 20, 21)
		e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
		e.sendAll(append(files, rawDataOf(t, spec, files[1])))
		e.settle(1)
		e.wantContoursHeld(spec.SeriesUID)
	})
	t.Run("raw data alone, in the same reception", func(t *testing.T) {
		spec := testkit.DefaultHead()
		spec.Slices = 40
		rs, err := testkit.StructureSet(spec, "2.25.7700364", "2.25.7700364.1")
		if err != nil {
			t.Fatal(err)
		}
		e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
		e.sendAll([][]byte{rawDataOf(t, spec, headFiles(t, spec)[1]), datasetBytes(t, rs)})
		e.settle(1)
		e.wantContoursHeld(spec.SeriesUID)
	})
}

// TestContoursOfASeriesWithoutARecord guards what must stay as it was: the
// contours of a head archived with its face before defacing was required, which
// has no record, are archived, since the archive holds that face already; so
// are those of a series whose images are of another kind (PET), which defacing
// never looks at. Once a later part of such a head is held they wait for it.
func TestContoursOfASeriesWithoutARecord(t *testing.T) {
	const pet = "1.2.840.10008.5.1.4.1.1.128"
	spec := testkit.DefaultHead()
	spec.Slices = 40
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	setMode := func(m tenant.DefaceMode) {
		if _, err := e.store.UpdateReceiver(e.ctx, tenant.Receiver{Name: "dimse", Deface: m, DefaceByInstallation: m != tenant.DefaceFollow},
			[]tenant.ReceiverField{tenant.FieldDeface}, t0, e.audit(), nil); err != nil {
			t.Fatal(err)
		}
	}
	files := headFiles(t, spec)
	setMode(tenant.DefaceOff)
	e.sendAll(files[:10])
	e.settle(1)
	setMode(tenant.DefaceFollow)
	send := func(n int, files ...[]byte) {
		e.clock.Advance(time.Hour)
		e.sendAll(files)
		e.settle(n)
	}
	contours := func(s testkit.HeadSpec, uid string) []byte {
		rs, err := testkit.StructureSet(s, uid, uid+".1")
		if err != nil {
			t.Fatal(err)
		}
		return datasetBytes(t, rs)
	}
	send(2, contours(spec, "2.25.7700370"))
	e.wantArchived(11)

	other := spec
	other.SeriesUID, other.StudyUID = "2.25.7700380", "2.25.7700381"
	var pets [][]byte
	for _, b := range headFiles(t, other)[:3] {
		pets = append(pets, rewrite(t, b, "", func(ds *dataset.Dataset) {
			ds.Remove(tag.New(0x0008, 0x0016))
			if err := ds.Add(dataelem.NewDataElement(tag.New(0x0008, 0x0016), dataelem.UI, pet)); err != nil {
				t.Fatal(err)
			}
		}))
	}
	send(3, append(pets, contours(other, "2.25.7700371"))...)
	send(4, contours(other, "2.25.7700372"))
	e.wantArchived(16)

	send(5, slices.Delete(files[10:], 10, 11)...)
	e.wantHeld(29, "gap")
	wantContoursAwaiting(t, e, spec, "2.25.7700373", spec.SeriesUID, 6)
}
