// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestRestoreReadsALongHeaderWithinTheHeaderLimit guards the search row a
// series has after a restore of a backup older than the delete of its first
// file, when the next file's header is longer than a metadata line keeps: it
// is read from the file within receiver.header-limit, as the rebuild that
// precedes it reads a header, so a header past the limit gives the series no
// value rather than being read whatever the limit says. With the limit as
// large as the header the value is the file's.
func TestRestoreReadsALongHeaderWithinTheHeaderLimit(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		for _, c := range []struct {
			name, limit string
			found       int
		}{{"a header past the limit", "1MiB", 0}, {"a header within the limit", "256MiB", 1}} {
			t.Run(c.name, func(t *testing.T) {
				r := newRig(t, pg)
				if _, _, err := r.p.(tenant.SearchExtras).AddSearchExtra(r.ctx,
					tenant.SearchExtraAdd{JobID: "fill-1", Attribute: "SliceLocation", Now: time.Now()}, r.audit(), nil); err != nil {
					t.Fatal(err)
				}
				second, err := os.ReadFile(filepath.Join(corpusDir, "ct5n-2392.dcm"))
				if err != nil {
					t.Fatal(err)
				}
				first, err := os.ReadFile(filepath.Join(corpusDir, "ct5n-2062.dcm"))
				if err != nil {
					t.Fatal(err)
				}
				r.arrive(first, testkit.LongHeader(t, second, 6000))
				page, err := r.p.ListSeries(r.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 10})
				if err != nil || len(page.Items) != 1 || page.Items[0].Instances != 2 {
					t.Fatalf("the catalog shows %+v (%v), want one series of two instances", page.Items, err)
				}
				s := page.Items[0]
				path := label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}
				held, _, err := r.p.ListHeldInstances(r.ctx, path, master.Page{Limit: 10})
				if err != nil || len(held) != 2 {
					t.Fatalf("the series holds %d instances (%v), want 2", len(held), err)
				}
				if err := r.m.SetSetting(r.ctx, settings.ReceiverHeaderLimit, c.limit, r.masterAudit(), master.Server()); err != nil {
					t.Fatal(err)
				}
				file, _ := r.backup()
				target := tenant.CorrectionTarget{Patient: path.Patient, Study: path.Study, Series: path.Series, Instance: held[0].SOPInstanceUID}
				r.deleteNow(r.engine(), target)
				if _, err := r.restoreFresh(file); err != nil {
					t.Fatalf("the restore failed: %v", err)
				}
				// The corpus' second file's value, which the first's is not.
				node, err := query.Parse("SliceLocation == 6.2625")
				if err != nil {
					t.Fatal(err)
				}
				res, err := r.p.Search(r.ctx, tenant.SearchQuery{Level: query.LevelSeries, Condition: node, Page: master.Page{Limit: 10}, Now: time.Now()})
				if err != nil {
					t.Fatal(err)
				}
				if len(res.Series) != c.found {
					t.Errorf("SliceLocation == 6.2625 finds %d series after the restore, want %d", len(res.Series), c.found)
				}
			})
		}
	})
}
