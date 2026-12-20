// SPDX-License-Identifier: Apache-2.0

package rebuild

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// longFile writes MR_small.dcm with a data set longer than a metadata file's
// line keeps and returns its path as archive takes it.
func longFile(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(corpusDir, "MR_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "long.dcm")
	if err := os.WriteFile(p, testkit.LongHeader(t, b, 6000), 0o600); err != nil { // #nosec G703 -- the test's own directory.
		t.Fatal(err)
	}
	rel, err := filepath.Rel(mustAbs(t, corpusDir), p)
	if err != nil {
		t.Fatal(err)
	}
	return rel
}

// mustAbs returns p as an absolute path.
func mustAbs(t *testing.T, p string) string {
	t.Helper()
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

// seriesValues returns every value the search tables hold of each series
// that matches cond, one line a series.
func (r *rig) seriesValues(cond string) string {
	r.t.Helper()
	node, err := query.Parse(cond)
	if err != nil {
		r.t.Fatal(err)
	}
	var fields []string
	for _, a := range search.Attributes() {
		fields = append(fields, a.Keyword)
	}
	got, err := r.p.Search(r.ctx, tenant.SearchQuery{Level: query.LevelSeries, Condition: node, Fields: fields, Page: master.Page{Limit: 100}, Now: time.Now()})
	if err != nil {
		r.t.Fatal(err)
	}
	var lines []string
	for i, s := range got.Series {
		lines = append(lines, fmt.Sprint(s.SeriesUID, " ", got.Values[i]))
	}
	return strings.Join(lines, "\n")
}

// TestRebuildOfAHeaderPastTheLineBound guards the search rows of a series
// whose metadata file omitted the data set its values are read from, longer
// than a line keeps: a rebuild reads them from the instance's file, so the
// series is found by its patient's name and its row, and its instance's, are
// those the archive wrote. With that header past the header limit, or the
// file gone, the rebuild still ends and catalogs the series, without values,
// as the archive step does with a header it cannot read.
func TestRebuildOfAHeaderPastTheLineBound(t *testing.T) {
	const byName = `PatientName prefix "CompressedSamples"`
	drivers(t, func(t *testing.T, postgres bool) {
		r := newRig(t, postgres)
		r.archive(longFile(t), "ct2n-6293.dcm")
		want, instances := r.seriesValues(byName), r.instanceRows()
		if want == "" || strings.Contains(want, "\n") || !strings.Contains(want, "StudyTime:[185059]") {
			t.Fatalf("the archive wrote the row %q, want one series with its Study Time", want)
		}
		catalog := r.catalogText()
		var writes atomic.Int64
		replace := func(limit int64) {
			t.Helper()
			r.forgetCatalog()
			cfg := r.config(&writes)
			cfg.HeaderLimit = func(context.Context) (int64, error) { return limit, nil }
			if j, _ := r.run(cfg, tenant.RebuildReplace); j.State != tenant.JobDone || j.Rebuild == nil || !j.Rebuild.Activated {
				t.Fatalf("the replace ended %+v", j)
			}
			if got := r.catalogText(); strings.Count(got, "\n") != strings.Count(catalog, "\n") {
				t.Errorf("the catalog after the replace is\n%s\nwant the rows of\n%s", got, catalog)
			}
			if got := r.instanceRows(); got != instances {
				t.Errorf("the instance rows are\n%s\nthe archive wrote\n%s", got, instances)
			}
		}
		replace(0)
		if got := r.seriesValues(byName); got != want {
			t.Errorf("the rebuilt row is %q, the archive wrote %q", got, want)
		}
		replace(1 << 20)
		if got := r.seriesValues(byName); got != "" {
			t.Errorf("a header past the limit gave the row %q", got)
		}
		for _, p := range r.seriesPaths() {
			held, _, err := r.p.ListHeldInstances(r.ctx, p, pageOf(1))
			if err != nil {
				t.Fatal(err)
			}
			if held[0].Size > 1<<20 {
				if err := r.storage.Delete(r.ctx, held[0].Key); err != nil {
					t.Fatal(err)
				}
			}
		}
		replace(0)
	})
}
