// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/receive/frames"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// valuesUnkept is a tenant's store as one before the catalog kept the
// header values of a series: each commit's values are dropped, and nothing
// fills them in, so the reception's own pass of frame tables leaves them
// for the pass the test runs.
type valuesUnkept struct{ tenant.Pipeline }

func (v valuesUnkept) CommitSeries(ctx context.Context, c tenant.SeriesCommit) (tenant.Series, error) {
	c.Values = tenant.SeriesValues{}
	return v.Pipeline.CommitSeries(ctx, c)
}

func (valuesUnkept) FillSeriesValues(context.Context, string, tenant.SeriesValues) error { return nil }

// TestQIDOFindsAnUpgradedArchiveOnceFilled guards an archive whose series
// and studies were made before the catalog kept their header values, as
// one upgraded is: QIDO-RS's StudyDate and ModalitiesInStudy filters do
// not find its study, which the pass over the series then fills from the
// files' headers (frames.Run), after which both filters find it, a series
// search by Modality finds its series, and the series holds the values
// pydicom reads from the file (Study Date 20010101, Modality CT, Series
// Description "Scout", Series Number 4).
func TestQIDOFindsAnUpgradedArchiveOnceFilled(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	file := corpusFile(t, "ct2n-6293.dcm")
	h, err := header.Read(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	studyUID, _ := h.UID(header.StudyUID)
	const date, modality = "20010101", "CT"
	a := receiveArchiveVia(t, f, [][]byte{file}, func(p tenant.Pipeline) tenant.Pipeline { return valuesUnkept{p} })
	s := serveWeb(t, f.env)
	studyUIDs := func(query string) []string {
		t.Helper()
		ans := s.get(t, http.MethodGet, webPath("studies?"+query), f.lab1Reader)
		if ans.status == http.StatusNoContent {
			return nil
		}
		var out []string
		for _, r := range results(t, ans) {
			out = append(out, value(r, "0020000D"))
		}
		return out
	}
	byDate, byModality := "StudyDate="+date, "ModalitiesInStudy="+modality
	if got := studyUIDs(byDate); slices.Contains(got, studyUID) {
		t.Fatalf("before the fill, %s found the study: the archive was made with its values", byDate)
	}
	if got := studyUIDs(byModality); slices.Contains(got, studyUID) {
		t.Fatalf("before the fill, %s found the study", byModality)
	}

	rep, err := frames.Run(context.Background(), frames.Config{
		Catalog:     a.p,
		OpenStorage: func(context.Context, string) (blob.Store, error) { return a.store, nil },
		Lock:        func(string, label.Path) func() { return func() {} },
		Clock:       &fakeClock{},
	})
	if err != nil || rep.SeriesFilled != 1 {
		t.Fatalf("the pass: %+v, %v; want one series filled", rep, err)
	}
	if got := studyUIDs(byDate); !slices.Equal(got, []string{studyUID}) {
		t.Errorf("after the fill, %s found %q, want the study", byDate, got)
	}
	if got := studyUIDs(byModality); !slices.Equal(got, []string{studyUID}) {
		t.Errorf("after the fill, %s found %q, want the study", byModality, got)
	}
	seriesUID := results(t, s.get(t, http.MethodGet, webPath("series?Modality="+modality), f.lab1Reader))
	if len(seriesUID) != 1 || value(seriesUID[0], "00080060") != modality {
		t.Errorf("after the fill, a series search by Modality answered %v", seriesUID)
	}
	seriesList := a.seriesList(t)
	if len(seriesList) != 1 {
		t.Fatalf("lab1 holds series %v", seriesList)
	}
	sc, err := a.p.CatalogSeries(context.Background(), seriesList[0])
	if err != nil || sc.Values != (tenant.SeriesValues{Modality: "CT", SeriesDescription: "Scout", SeriesNumber: 4, HasSeriesNumber: true}) {
		t.Errorf("the series' values after the fill: %+v, %v", sc.Values, err)
	}
}
