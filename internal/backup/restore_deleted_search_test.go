// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRestoreGivesNoValueOfADeletedFile guards a series' search values after
// a restore of a backup older than the deletes of the series' first two
// files, which the restore then makes from their records: while the deletes
// stand the series answers with the third file's value, never with a deleted
// one's; and each undo gives it the value of the lowest file it then shows;
// on each database type. The five files of the corpus series each hold a
// Slice Location of their own.
func TestRestoreGivesNoValueOfADeletedFile(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		if _, _, err := r.p.(tenant.SearchExtras).AddSearchExtra(r.ctx,
			tenant.SearchExtraAdd{JobID: "fill-1", Attribute: "SliceLocation", Now: time.Now()}, r.audit(), nil); err != nil {
			t.Fatal(err)
		}
		r.archive("ct5n-2062.dcm", "ct5n-2392.dcm", "ct5n-2693.dcm", "ct5n-3023.dcm", "ct5n-3353.dcm")
		page, err := r.p.ListSeries(r.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 10})
		if err != nil || len(page.Items) != 1 || page.Items[0].Instances != 5 {
			t.Fatalf("the catalog shows %+v (%v), want one series of five instances", page.Items, err)
		}
		s := page.Items[0]
		path := label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}
		held, _, err := r.p.ListHeldInstances(r.ctx, path, master.Page{Limit: 10})
		if err != nil || len(held) != 5 {
			t.Fatalf("the series holds %d instances (%v), want 5", len(held), err)
		}
		want := func(when, value string) {
			t.Helper()
			for _, v := range []string{"8.7625", "6.2625", "3.7625"} {
				n := 0
				if v == value {
					n = 1
				}
				node, err := query.Parse("SliceLocation == " + v)
				if err != nil {
					t.Fatal(err)
				}
				res, err := r.p.Search(r.ctx, tenant.SearchQuery{Level: query.LevelSeries, Condition: node, Page: master.Page{Limit: 10}, Now: time.Now()})
				if err != nil {
					t.Fatal(err)
				}
				if len(res.Series) != n {
					t.Errorf("%s: SliceLocation == %s finds %d series, want %d", when, v, len(res.Series), n)
				}
			}
		}
		want("archived", "8.7625")

		file, _ := r.backup()
		e := r.engine()
		target := tenant.CorrectionTarget{Patient: path.Patient, Study: path.Study, Series: path.Series}
		var deletes []string
		for _, in := range held[:2] {
			target.Instance = in.SOPInstanceUID
			deletes = append(deletes, r.deleteNow(e, target).ID)
		}
		want("deleted", "3.7625")

		if _, err := r.restoreFresh(file); err != nil {
			t.Fatalf("the restore failed: %v", err)
		}
		want("restored", "3.7625")
		if _, err := r.engine().Undo(r.ctx, deletes[1], "the wrong file", r.audit(), nil); err != nil {
			t.Fatal(err)
		}
		want("the second file shown again", "6.2625")
		if _, err := r.engine().Undo(r.ctx, deletes[0], "the wrong file", r.audit(), nil); err != nil {
			t.Fatal(err)
		}
		want("the first file shown again", "8.7625")
	})
}
