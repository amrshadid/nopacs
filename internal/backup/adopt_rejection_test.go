// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/correct"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// notingCommit is the tenant's database that records a rejection note with
// the first series it commits, as the archive of a note's file does: the
// note's instance is that series' first.
type notingCommit struct {
	tenant.Pipeline
	note *tenant.RejectionNote
}

// CommitSeries adds the note to the first commit.
func (n notingCommit) CommitSeries(ctx context.Context, c tenant.SeriesCommit) (tenant.Series, error) {
	n.note.SOPInstanceUID = c.Instances[0].SOPInstanceUID
	c.Notes = []tenant.RejectionNote{*n.note}
	return n.Pipeline.CommitSeries(ctx, c)
}

// TestRestoreKeepsARejectionsDeletes guards a series a rejection hid whole,
// by an instance's delete and the series' delete beside it, through a
// restore, whether its backup was taken after the deletes or between the
// note and them (the restore then makes them from their records alone): the
// restored catalog leaves the series out, each delete names its rejection
// and waits for a person's purge, and an undo of the rejection shows every
// instance again, on each database type.
func TestRestoreKeepsARejectionsDeletes(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		for name, late := range map[string]bool{"deletes in the backup": false, "deletes after the backup": true} {
			t.Run(name, func(t *testing.T) { restoreARejection(t, pg, late) })
		}
	})
}

// restoreARejection is one case of TestRestoreKeepsARejectionsDeletes: late
// takes the backup before the rejection's deletes.
func restoreARejection(t *testing.T, pg, late bool) {
	r := newRig(t, pg)
	r.archive(studyFiles[:4]...)
	page, err := r.p.ListSeries(r.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 10})
	if err != nil || len(page.Items) != 2 || page.Items[0].Instances != 2 {
		t.Fatalf("the catalog shows %+v (%v), want two series of two instances", page.Items, err)
	}
	s := page.Items[0]
	path := label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}
	held, _, err := r.p.ListHeldInstances(r.ctx, path, master.Page{Limit: 10})
	if err != nil || len(held) != 2 {
		t.Fatalf("the series holds %d instances (%v), want 2", len(held), err)
	}
	recv, _, err := r.p.Reception(r.ctx, held[0].ReceptionID)
	if err != nil {
		t.Fatal(err)
	}
	id, err := tenant.NewCorrectionID(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	note := &tenant.RejectionNote{ID: id, Title: tenant.TitleQuality, Scope: tenant.ScopeTenant, BeforeStorage: time.Hour}
	for _, in := range held {
		note.Targets = append(note.Targets, tenant.RejectionRef{StudyUID: recv.StudyUID, SeriesUID: s.SeriesUID, InstanceUID: in.SOPInstanceUID})
	}
	store := r.p
	r.p = notingCommit{Pipeline: store, note: note}
	r.archive("MR_small.dcm")
	r.p = store

	var file string
	if late {
		file, _ = r.backup()
	}
	e := r.engine()
	var deletes []string
	for i, in := range held {
		target := tenant.CorrectionTarget{Patient: path.Patient, Study: path.Study, Series: path.Series, Instance: in.SOPInstanceUID}
		p, err := e.Preview(r.ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		c, err := e.Delete(r.ctx, correct.DeleteRequest{Target: target, Reason: "rejected for quality", Confirm: p.Confirm,
			Rejection: &tenant.RejectionOrigin{ID: id, Ords: []int{i + 1}, ManualPurge: true}, Audit: r.audit()})
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{record.LevelInstance, record.LevelSeries}[i]; c.Level != want {
			t.Fatalf("delete %d is of a %s, want of a %s", i, c.Level, want)
		}
		deletes = append(deletes, c.ID)
	}
	if !late {
		file, _ = r.backup()
	}

	if _, err := r.restoreFresh(file); err != nil {
		t.Fatalf("the restore failed: %v", err)
	}
	if _, err := r.p.CatalogSeries(r.ctx, path); fault.KindOf(err) != fault.NotFound {
		t.Errorf("after the restore the rejected series is read as %v, want NotFound", err)
	}
	for _, d := range deletes {
		c, err := r.p.Correction(r.ctx, d)
		if err != nil || c.State != record.StateCommitted || c.RejectionID != id || !c.ManualPurge {
			t.Errorf("after the restore delete %s is %s of rejection %q, manual purge %v (%v); want committed, of %s, true", d, c.State,
				c.RejectionID, c.ManualPurge, err, id)
		}
	}
	rejections, ok := r.p.(tenant.Rejections)
	if !ok {
		t.Fatal("the tenant's database keeps no rejections")
	}
	undone, err := r.engine().UndoRejection(r.ctx, rejections, id, "rejected by mistake",
		func(tenant.Rejection, string, time.Time) master.AuditEntry { return r.audit() }, nil)
	if err != nil || undone.State != tenant.RejectionUndone {
		t.Fatalf("after the restore the rejection's undo is %s (%v), want undone", undone.State, err)
	}
	after, _, err := r.p.ListHeldInstances(r.ctx, path, master.Page{Limit: 10})
	if err != nil || len(after) != 2 {
		t.Errorf("after the undo the series shows %d instances (%v), want 2", len(after), err)
	}
}
