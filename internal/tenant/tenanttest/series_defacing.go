// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testSeriesDefacingGoesWithThePurge guards what defacing did to each
// series, kept with its commit: a defaced series and one not defaced read
// back as committed, one by one and a page at once, a series committed
// without a record reads none, a later commit of the series replaces its
// record, a malformed UID and a page past the bound are refused; a delete
// of the study keeps the records through its grace and the purge's end
// removes them with the series, while another study's stay.
func testSeriesDefacingGoesWithThePurge(e *cenv) {
	defaced := &tenant.SeriesDefacing{Defaced: true, Method: "NoPACs 0.2.0 defacing, MNI ICBM152 2009c", HeadOverlap: 0.97,
		MaskInView: 1, VoxelsChanged: 123456}
	tilted := &tenant.SeriesDefacing{Reason: "tilt", Method: defaced.Method}
	e.createReceiver("recv", "store", 11112)
	e.defacing = func(s int) *tenant.SeriesDefacing {
		if s == 0 {
			return defaced
		}
		return tilted
	}
	a := e.archive("recv", 1, 2, 3, 0, at(0), "stu-1")
	e.finish(a)
	e.defacing = func(int) *tenant.SeriesDefacing { return defaced }
	b := e.archive("recv", 2, 1, 2, 10000, at(100), "stu-2")
	e.finish(b)
	e.defacing = nil
	c := e.archive("recv", 3, 1, 2, 20000, at(200), "stu-3")
	e.finish(c)
	first, second, other, none := uidOf(2, 100), uidOf(2, 101), uidOf(2, 200), uidOf(2, 300)

	want := func(when, uid string, w *tenant.SeriesDefacing) {
		e.Helper()
		got, err := e.p.SeriesDefacing(e.ctx, uid)
		e.ok("SeriesDefacing", err)
		if (got == nil) != (w == nil) || got != nil && *got != *w {
			e.Errorf("%s the series %s's defacing is %+v, want %+v", when, uid, got, w)
		}
	}
	want("committed", first, defaced)
	want("committed", second, tilted)
	want("committed", other, defaced)
	want("committed without a record", none, nil)
	page, err := e.p.SeriesDefacings(e.ctx, []string{first, second, none})
	e.ok("SeriesDefacings", err)
	if len(page) != 2 || page[first] != *defaced || page[second] != *tilted {
		e.Errorf("the page of defacings is %+v", page)
	}
	_, err = e.p.SeriesDefacing(e.ctx, "not a uid")
	e.wantKind("SeriesDefacing of a malformed UID", err, fault.Invalid)
	_, err = e.p.SeriesDefacings(e.ctx, []string{first, "not a uid"})
	e.wantKind("SeriesDefacings with a malformed UID", err, fault.Invalid)
	_, err = e.p.SeriesDefacings(e.ctx, strings.Split(strings.Repeat(first+",", tenant.MaxDefacingBatch+1), ",")[:tenant.MaxDefacingBatch+1])
	e.wantKind("SeriesDefacings past the bound", err, fault.Invalid)

	del := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, 500)
	del = e.commit(del.ID, 600, nil)
	want("in the delete's grace", first, defaced)
	_, err = e.p.StartPurge(e.ctx, del.ID, del.PurgeAfter, nil, nil)
	e.ok("StartPurge", err)
	_, err = e.p.FinishPurge(e.ctx, tenant.PurgeFinish{ID: del.ID, Now: at(900)})
	e.ok("FinishPurge", err)
	want("after the purge", first, nil)
	want("after the purge", second, nil)
	want("after another study's purge", other, defaced)
}
