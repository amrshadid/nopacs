// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"bytes"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// seriesDevices returns the store's tenant.SeriesDevices, failing the test
// when it keeps none.
func seriesDevices(e *penv) tenant.SeriesDevices {
	e.Helper()
	sd, ok := e.p.(tenant.SeriesDevices)
	if !ok {
		e.Fatal("the store keeps no series devices")
	}
	return sd
}

// keepDevice keeps sealed as the series' device at second 400 and returns
// what the store answers.
func keepDevice(e *penv, uid, sealed string) string {
	e.Helper()
	got, err := seriesDevices(e).KeepSeriesDevice(e.ctx, uid, []byte(sealed), at(400))
	e.ok("KeepSeriesDevice", err)
	return string(got)
}

// wantDevice fails unless the series' device is want, or is not kept when
// want is empty.
func wantDevice(e *penv, when, uid, want string) {
	e.Helper()
	got, found, err := seriesDevices(e).SeriesDevice(e.ctx, uid)
	e.ok("SeriesDevice", err)
	if found != (want != "") || string(got) != want {
		e.Errorf("%s the series' device is %q (kept %v), want %q", when, got, found, want)
	}
}

// testSeriesDeviceGoesWithThePurge guards the sealed devices of series:
// one is kept once, the first writer's winning and a second answered with
// it; a malformed UID, an empty seal and one too long are refused; a
// delete of a study keeps its series' rows through the grace, so an undo
// finds them, and the purge's end removes them with the series, while
// another study's series keep theirs.
func testSeriesDeviceGoesWithThePurge(e *cenv) {
	sd := seriesDevices(e.penv)
	a, b := e.setupTwo()
	kept, gone := a.files[0].SeriesUID, b.files[0].SeriesUID
	if got := keepDevice(e.penv, kept, "first seal"); got != "first seal" {
		e.Fatalf("the first seal kept answers %q", got)
	}
	if got := keepDevice(e.penv, kept, "second seal"); got != "first seal" {
		e.Fatalf("a second seal answers %q, want the first writer's", got)
	}
	keepDevice(e.penv, gone, "other seal")
	for name, c := range map[string]struct {
		uid    string
		sealed []byte
	}{
		"a malformed UID": {"not a uid", []byte("x")},
		"an empty seal":   {kept, nil},
		"a seal too long": {kept, bytes.Repeat([]byte{1}, tenant.MaxSealedSeriesDevice+1)},
	} {
		_, err := sd.KeepSeriesDevice(e.ctx, c.uid, c.sealed, at(400))
		e.wantKind("KeepSeriesDevice of "+name, err, fault.Invalid)
	}
	_, _, err := sd.SeriesDevice(e.ctx, "not a uid")
	e.wantKind("SeriesDevice of a malformed UID", err, fault.Invalid)
	c := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2"}, 500)
	c = e.commit(c.ID, 600, nil)
	wantDevice(e.penv, "in the delete's grace", gone, "other seal")
	_, err = e.p.StartPurge(e.ctx, c.ID, c.PurgeAfter, nil, nil)
	e.ok("StartPurge", err)
	_, err = e.p.FinishPurge(e.ctx, tenant.PurgeFinish{ID: c.ID, Now: at(900)})
	e.ok("FinishPurge", err)
	wantDevice(e.penv, "after the purge", gone, "")
	wantDevice(e.penv, "after the purge", kept, "first seal")
}

// testRebuildDropsGoneDevices guards a rebuild's activation: a series the
// new catalog does not show (its files were not found) loses its sealed
// device, and a series it shows keeps it.
func testRebuildDropsGoneDevices(e *renv) {
	e.rebuildSetup()
	live := e.liveSeries()
	if len(live) < 2 {
		e.Fatalf("%d series archived, want at least 2", len(live))
	}
	kept, gone := live[0].series.SeriesUID, live[1].series.SeriesUID
	keepDevice(e.penv, kept, "kept seal")
	keepDevice(e.penv, gone, "gone seal")
	var found []liveSeries
	for _, s := range live {
		if s.series.SeriesUID != gone {
			found = append(found, s)
		}
	}
	e.createRebuild("rb-1", tenant.RebuildReplace)
	w := e.claimRebuild(at(10))
	e.build(w, found, 1000)
	_, err := e.p.ActivateCatalog(e.ctx, w.Fence(), at(30))
	e.ok("ActivateCatalog", err)
	wantDevice(e.penv, "after the activation", kept, "kept seal")
	wantDevice(e.penv, "after the activation", gone, "")
}
