// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/rebuild"
	"github.com/amrshadid/nopacs/internal/searchfill"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// fillStorages gives a search fill the rig's storages as they are.
type fillStorages struct{ e *Engine }

// Get returns the storage named name.
func (s fillStorages) Get(ctx context.Context, name string) (blob.Store, error) {
	return s.e.cfg.OpenStorage(ctx, name)
}

// Close closes nothing: the rig does.
func (fillStorages) Close() {}

// addFilled adds the extra search attribute and returns the job that fills
// it, not run yet.
func (r *rig) addFilled(attribute string) tenant.Job {
	r.t.Helper()
	_, j, err := r.p.(tenant.SearchExtras).AddSearchExtra(r.ctx,
		tenant.SearchExtraAdd{JobID: "fill-1", Attribute: attribute, Now: time.Now()}, r.audit(), nil)
	if err != nil || j.ID == "" {
		r.t.Fatalf("adding %s answered job %q (%v), want one", attribute, j.ID, err)
	}
	return j
}

// fill runs the job over every series, as the server does.
func (r *rig) fill(e *Engine, j tenant.Job) {
	r.t.Helper()
	run, err := searchfill.New(searchfill.Config{Store: r.p.(searchfill.Store), Now: time.Now,
		Storages: func(context.Context) (searchfill.Storages, error) { return fillStorages{e}, nil }})
	if err != nil {
		r.t.Fatal(err)
	}
	if res, err := run.Run(r.ctx, j.ID); err != nil || !res.Ended {
		r.t.Fatalf("the fill answered %+v (%v), want it ended", res, err)
	}
}

// wantFound fails unless a search finds n series for the condition.
func (r *rig) wantFound(when, condition string, n int) {
	r.t.Helper()
	node, err := query.Parse(condition)
	if err != nil {
		r.t.Fatal(err)
	}
	res, err := r.p.(tenant.Searching).Search(r.ctx, tenant.SearchQuery{Level: query.LevelSeries, Condition: node, Page: master.Page{Limit: 10}, Now: time.Now()})
	if err != nil {
		r.t.Fatalf("%s: Search %s: %v", when, condition, err)
	}
	if len(res.Series) != n {
		r.t.Errorf("%s: %s finds %d series, want %d", when, condition, len(res.Series), n)
	}
}

// TestRebuildGivesNoValueOfADeletedFile guards a series' search values
// through a rebuild that replaces the catalog while the series' first file is
// deleted: the rebuilt series has the next file's value, never the deleted
// one's, whose line the metadata keeps until the purge; and the undo after it
// gives the series the restored file's; on each database type.
func TestRebuildGivesNoValueOfADeletedFile(t *testing.T) {
	const first, next = "SliceLocation == 8.7625", "SliceLocation == 6.2625"
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		r.archive(ctFiles...)
		s := r.seriesWith(5)
		e := r.engine()
		r.fill(e, r.addFilled("SliceLocation"))
		d, err := r.deleteNow(e, tenant.CorrectionTarget{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label, Instance: ctRefs(t)[0].sop})
		if err != nil {
			t.Fatal(err)
		}
		if j := r.runRebuildWith(t, r.createReplace(t), r.storage, nil, rebuild.ByRow); j.Rebuild == nil || !j.Rebuild.Activated {
			t.Fatalf("the rebuild ended %s (%s), not activated", j.State, j.Reason)
		}
		r.wantFound("rebuilt while the first file is deleted", first, 0)
		r.wantFound("rebuilt while the first file is deleted", next, 1)
		if _, err := e.Undo(r.ctx, d.ID, "the wrong file", r.audit(), nil); err != nil {
			t.Fatal(err)
		}
		r.wantFound("after the undo", first, 1)
		r.wantFound("after the undo", next, 0)
	})
}

// TestDeleteUndoneAfterAFillGivesTheFilesOwnValues guards a series' value of
// an attribute filled while the series' first file (the lowest SOP Instance
// UID, the one its values are read from) is deleted: while the delete
// stands the series answers with the next file's value, never the deleted
// one's, and the undo, after the fill ended and no job reads the series
// again, gives it the restored file's, never the next one's; on each
// database type. The five files of the corpus series each hold a Slice
// Location of their own.
func TestDeleteUndoneAfterAFillGivesTheFilesOwnValues(t *testing.T) {
	const first, next = "SliceLocation == 8.7625", "SliceLocation == 6.2625"
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		r.archive(ctFiles...)
		s := r.seriesWith(5)
		e := r.engine()
		target := tenant.CorrectionTarget{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label, Instance: ctRefs(t)[0].sop}
		j := r.addFilled("SliceLocation")
		d, err := r.deleteNow(e, target)
		if err != nil {
			t.Fatal(err)
		}
		r.fill(e, j)
		r.wantFound("while the first file is deleted", first, 0)
		r.wantFound("while the first file is deleted", next, 1)
		if _, err := e.Undo(r.ctx, d.ID, "the wrong file", r.audit(), nil); err != nil {
			t.Fatal(err)
		}
		r.wantFound("after the undo", first, 1)
		r.wantFound("after the undo", next, 0)
	})
}
