// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testCatalogValuesFilled guards FillSeriesValues, which gives a series
// archived before the catalog kept its header values the values its files
// say: a series and study archived with none are found by the lists that
// filter by them once filled (study date, modality, through the study's
// modalities too, and series description); a value held is never changed,
// by the fill of another series of the study or by a fill again; no total
// and no update time moves; and a series with no series is NotFound, values
// not of their kind Invalid.
func testCatalogValuesFilled(e *penv) {
	e.catalogTenant()
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-f", study: "stu-f", studyUID: 7, at: 200, seriesList: []seriesSpec{
		{label: "ser-old", instances: 2},
		{label: "ser-held", modality: "CT", description: "Held", instances: 1}}})
	old := label.Path{Patient: "pat-f", Study: "stu-f", Series: "ser-old"}
	held := label.Path{Patient: "pat-f", Study: "stu-f", Series: "ser-held"}
	read := func() (tenant.CatalogPatient, tenant.CatalogStudy, tenant.CatalogSeries, tenant.CatalogSeries, tenant.CatalogCounts) {
		e.Helper()
		sub, err := e.p.CatalogPatient(e.ctx, "pat-f")
		e.ok("CatalogPatient", err)
		ses, err := e.p.CatalogStudy(e.ctx, "pat-f", "stu-f")
		e.ok("CatalogStudy", err)
		a, err := e.p.CatalogSeries(e.ctx, old)
		e.ok("CatalogSeries", err)
		b, err := e.p.CatalogSeries(e.ctx, held)
		e.ok("CatalogSeries", err)
		totals, err := e.p.CatalogTotals(e.ctx)
		e.ok("CatalogTotals", err)
		return sub, ses, a, b, totals
	}
	sub0, ses0, old0, held0, totals0 := read()
	if old0.Values != (tenant.SeriesValues{}) || ses0.StudyDate != "" {
		e.Fatalf("a series archived without values: %+v, its study's date %q", old0.Values, ses0.StudyDate)
	}
	mrStudies := func() []string {
		got, _ := catalogPages(e, 10, func(p master.Page) (tenant.CatalogPage[tenant.CatalogStudy], error) {
			return e.p.ListStudies(e.ctx, tenant.StudyFilter{Modality: "OT"}, p)
		})
		return studyPaths(got)
	}
	e.wantList("the studies of a modality before the fill", mrStudies(), []string{})

	e.ok("FillSeriesValues", e.p.FillSeriesValues(e.ctx, seriesOf(7, 0), tenant.SeriesValuesOf("20190607", "OT", "Old Series", "12")))
	e.ok("FillSeriesValues", e.p.FillSeriesValues(e.ctx, seriesOf(7, 1), tenant.SeriesValuesOf("20010101", "MR", "other", "4")))

	sub1, ses1, old1, held1, totals1 := read()
	if old1.Values != (tenant.SeriesValues{Modality: "OT", SeriesDescription: "Old Series", SeriesNumber: 12, HasSeriesNumber: true}) {
		e.Errorf("a series' values after the fill: %+v", old1.Values)
	}
	if held1.Values != (tenant.SeriesValues{Modality: "CT", SeriesDescription: "Held", SeriesNumber: 4, HasSeriesNumber: true}) {
		e.Errorf("a series' held values after a fill with others: %+v, want them kept and the number filled", held1.Values)
	}
	if ses1.StudyDate != "20190607" || !slices.Equal(ses1.Modalities, []string{"CT", "OT"}) {
		e.Errorf("the study after the fills: study date %q, modalities %q; want the first date given and both modalities",
			ses1.StudyDate, ses1.Modalities)
	}
	if sub1 != sub0 || totals1 != totals0 || old1.Instances != old0.Instances || old1.Bytes != old0.Bytes || !old1.Updated.Equal(old0.Updated) ||
		held1.Instances != held0.Instances || !held1.Updated.Equal(held0.Updated) || ses1.Instances != ses0.Instances ||
		ses1.Series != ses0.Series || ses1.Bytes != ses0.Bytes || !ses1.Updated.Equal(ses0.Updated) {
		e.Errorf("a fill moved a total or an update time:\npatient %+v -> %+v\nstudy %+v -> %+v\ntotals %+v -> %+v",
			sub0, sub1, ses0, ses1, totals0, totals1)
	}
	e.wantList("the studies of a modality after the fill", mrStudies(), []string{"pat-f/stu-f"})
	dated, _ := catalogPages(e, 10, func(p master.Page) (tenant.CatalogPage[tenant.CatalogStudy], error) {
		return e.p.ListStudies(e.ctx, tenant.StudyFilter{Order: tenant.OrderStudyDate, StudyDateStart: "20190101", StudyDateEnd: "20191231"}, p)
	})
	e.wantList("a study date filled", studyPaths(dated), []string{"pat-f/stu-f"})
	seriesList, _ := catalogPages(e, 10, func(p master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error) {
		return e.p.ListSeries(e.ctx, tenant.SeriesFilter{Modality: "OT"}, p)
	})
	e.wantList("the series of a modality filled", seriesPaths(seriesList), []string{"pat-f/stu-f/ser-old"})
	described, _ := catalogPages(e, 10, func(p master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error) {
		return e.p.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderSeriesDescription, DescriptionPrefix: "old s"}, p)
	})
	e.wantList("a description filled", seriesPaths(described), []string{"pat-f/stu-f/ser-old"})

	e.ok("FillSeriesValues", e.p.FillSeriesValues(e.ctx, seriesOf(7, 0), tenant.SeriesValuesOf("20240101", "US", "again", "1")))
	e.ok("FillSeriesValues", e.p.FillSeriesValues(e.ctx, seriesOf(7, 0), tenant.SeriesValues{}))
	if _, ses2, old2, _, totals2 := read(); old2.Values != old1.Values || ses2.StudyDate != ses1.StudyDate ||
		!slices.Equal(ses2.Modalities, ses1.Modalities) || totals2 != totals1 {
		e.Errorf("a fill again changed what was filled: %+v, study %+v", old2.Values, ses2)
	}
	e.wantTotalsRecounted("after the fills")

	e.wantKind("a series with no series", e.p.FillSeriesValues(e.ctx, seriesOf(7, 9), tenant.SeriesValuesOf("", "MR", "", "")), fault.NotFound)
	e.wantKind("a series UID not well formed", e.p.FillSeriesValues(e.ctx, "1.2..3", tenant.SeriesValues{}), fault.Invalid)
	e.wantKind("a value not of its kind", e.p.FillSeriesValues(e.ctx, seriesOf(7, 0), tenant.SeriesValues{Modality: "mr"}), fault.Invalid)
}
