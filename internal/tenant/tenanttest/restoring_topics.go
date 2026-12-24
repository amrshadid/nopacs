// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testRestoreKeepsTopics guards topics through what a restore asks of the
// tenant's database after its copy is put back: a delete the storage
// records and the copy lacks, adopted from its record and made to hide what
// it deletes, hides its series' topics with it and leaves every other row's
// as they were; relinking the hidden rows, marking the quarantine lost and
// ending the rebuilds change no topic; and the delete undone gives the
// series its topics back.
func testRestoreKeepsTopics(e *xenv) {
	e.setupTwo()
	page, err := e.p.ListSeries(e.ctx, tenant.SeriesFilter{PatientLabel: "pat-01", StudyLabel: "stu-2", Order: tenant.OrderLabel}, master.Page{Limit: 10})
	e.ok("ListSeries", err)
	studies, err := e.p.ListStudies(e.ctx, tenant.StudyFilter{PatientLabel: "pat-01", Order: tenant.OrderLabel}, master.Page{Limit: 10})
	e.ok("ListStudies", err)
	if len(page.Items) == 0 || len(studies.Items) != 2 {
		e.Fatalf("the setup holds %d series of stu-2 and %d studies", len(page.Items), len(studies.Items))
	}
	gone := page.Items[0]
	gonePath := label.Path{Patient: "pat-01", Study: "stu-2", Series: gone.Label}
	kept := label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100)}
	stu, pat := label.Path{Patient: "pat-01", Study: "stu-1"}, label.Path{Patient: "pat-01"}
	for i, p := range []label.Path{gonePath, kept, stu, pat} {
		_, err := e.changeTopics(p, []string{"restored", "own-" + string(rune('a'+i))}, nil, 200+i)
		e.ok("ChangeTopics", err)
	}
	wantKept := func(when string) {
		e.Helper()
		e.wantTopics(when, kept, "own-b", "restored")
		e.wantTopics(when, stu, "own-c", "restored")
		e.wantTopics(when, pat, "own-d", "restored")
	}

	id := e.newID(300)
	e.adoptRecord(record.Correction{ID: id, Kind: record.KindDelete, Level: record.LevelSeries, Series: []record.Series{{Patient: "pat-01",
		Study: "stu-2", Series: gone.Label, StudyUID: studies.Items[1].StudyUID, SeriesUID: gone.SeriesUID}}}, 300)
	unhidden, err := e.rs.UnhiddenDeletes(e.ctx)
	e.ok("UnhiddenDeletes", err)
	hidden, err := e.rs.HideDeletes(e.ctx, []tenant.DeleteToHide{{ID: id}})
	e.ok("HideDeletes", err)
	if len(unhidden) != 1 || unhidden[0] != id || hidden.Series != 1 {
		e.Fatalf("the adopted delete is unhidden as %v and hid %+v, want it alone and its one series", unhidden, hidden)
	}
	_, err = e.p.TopicsOf(e.ctx, gonePath, false)
	e.wantKind("the topics of a series a restore's delete hid", err, fault.NotFound)
	wantKept("after the restore's delete")

	_, err = e.rs.RelinkHidden(e.ctx)
	e.ok("RelinkHidden", err)
	_, err = e.rs.MarkQuarantineLost(e.ctx, nil)
	e.ok("MarkQuarantineLost", err)
	_, err = e.rs.EndRebuilds(e.ctx, at(400))
	e.ok("EndRebuilds", err)
	wantKept("after the restore's steps")

	_, err = e.p.UndoCorrection(e.ctx, id, "the restore's delete was wrong", at(500), e.audit(), nil)
	e.ok("UndoCorrection of the adopted delete", err)
	e.wantTopics("the restore's delete undone", gonePath, "own-a", "restored")
	wantKept("the restore's delete undone")
}
