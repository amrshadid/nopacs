// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"bytes"
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A search backfill of the instance rows beside another writer, on a
// driver with several (SearchHooks.Hold): a correction or an arrival that
// writes an instance's row, and changes its series' manifest, while a page
// runs.

// holdFor is how long the other writer keeps its change open once the page
// began: long enough that the page reaches it first.
const holdFor = time.Second

// raceSetup archives setupTwo with its instance rows, applies before to
// the store (a delete, say), forgets every instance row, and queues a job
// for them. It returns the archive, the job and the page of every series,
// each with the lines its metadata gives, and the id of the first series.
func (e *penv) raceSetup(h SearchHooks, before func(c *cenv, a, b archived)) (archived, archived, tenant.Job, []tenant.SearchBackfillRow, int64) {
	e.Helper()
	if h.Hold == nil {
		e.Skip("the driver runs one writer at a time")
	}
	c := cenvOf(e)
	c.setInstanceRows()
	a, b := c.setupTwo()
	if before != nil {
		before(c, a, b)
	}
	e.forgetInstanceRows(h)
	j, err := e.p.QueueSearchBackfill(e.ctx, tenant.SearchBackfillQueue{ID: "sb-i", Field: search.InstanceRows, KeyID: "K1234567890a", Now: at(600)},
		e.audit(), nil)
	e.ok("QueueSearchBackfill of the instance rows", err)
	list, err := e.p.SearchBackfillSeries(e.ctx, 0, 100)
	e.ok("SearchBackfillSeries", err)
	var rows []tenant.SearchBackfillRow
	var first int64
	for _, s := range list {
		if s.Path.Series == "ser-"+uidOf(2, 100) && s.Correction == "" {
			first = s.ID
		}
		rows = append(rows, tenant.SearchBackfillRow{ID: s.ID, Correction: s.Correction, Manifest: s.Manifest, Row: search.Empty(),
			Instances: e.linesOf(lineRows(a, b), s.Path)})
	}
	if first == 0 {
		e.Fatal("the first series is not listed")
	}
	return a, b, j, rows, first
}

// writersRow is the statement the other writer inserts an instance's row
// with: the values of a line read after the page's.
func writersRow(seriesID int64, uid string) HeldStatement {
	return HeldStatement{Query: `INSERT INTO ` + search.InstanceTable + ` (series_id, sop_instance_uid, instance_number) VALUES (?, ?, 4242)`,
		Args: []any{seriesID, uid}}
}

// testInstanceRowsBackfillKeepsAWritersRow guards an instance whose row
// another writer inserts while a page runs, after the page found it without
// one: the page's write of that instance waits for the writer and then
// writes nothing, so the row the writer read later stays whole; every other
// instance is given its line's row.
func testInstanceRowsBackfillKeepsAWritersRow(e *penv, h SearchHooks) {
	a, b, j, rows, first := e.raceSetup(h, nil)
	uid := a.files[0].SOPInstanceUID
	wait := h.Hold(e.T, e.p, holdFor, writersRow(first, uid))
	_, err := e.p.ApplySearchBackfill(e.ctx, tenant.SearchBackfillApply{JobID: j.ID, After: 0, Rows: rows, Now: at(610)})
	wait()
	e.ok("ApplySearchBackfill beside a writer", err)
	want := archivedRows(a, b)
	want[uid] = "- 4242"
	e.wantInstanceRows(h, "backfilled beside a writer", "", want)
}

// testInstanceRowsBackfillWaitsForTheSeries guards a page that meets a
// writer in the middle of a change of its series (an instance's row
// inserted, the manifest changed): the page waits for the series' row,
// then finds the manifest it read under is gone and writes nothing, and
// the writer's row stays whole.
func testInstanceRowsBackfillWaitsForTheSeries(e *penv, h SearchHooks) {
	a, _, j, rows, first := e.raceSetup(h, nil)
	uid := a.files[0].SOPInstanceUID
	wait := h.Hold(e.T, e.p, holdFor, writersRow(first, uid),
		HeldStatement{Query: `UPDATE series SET manifest_sha256 = ? WHERE id = ?`, Args: []any{bytes.Repeat([]byte{7}, 32), first}})
	_, err := e.p.ApplySearchBackfill(e.ctx, tenant.SearchBackfillApply{JobID: j.ID, After: 0, Rows: rows, Now: at(610)})
	wait()
	if !errors.Is(err, tenant.ErrSearchBackfillStale) {
		e.Errorf("a page beside a change of its series ended %v, want it refused as stale", err)
	}
	e.wantInstanceRows(h, "a page beside a change of its series", "", map[string]string{uid: "- 4242"})
}

// testInstanceRowsBackfillHidesOnlyItsOwnRows guards an instance a delete
// hid whose UID another writer gives a row of the catalog's table while a
// page runs (archived again): the page's row for the hidden instance is not
// written, and the writer's row is not moved to the hidden tables, which
// take only the rows the page itself wrote.
func testInstanceRowsBackfillHidesOnlyItsOwnRows(e *penv, h SearchHooks) {
	var alone string
	a, b, j, rows, first := e.raceSetup(h, func(c *cenv, a, _ archived) {
		alone = a.files[1].SOPInstanceUID
		d := c.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100), Instance: alone}, 500)
		c.commit(d.ID, 510, nil)
	})
	wait := h.Hold(e.T, e.p, holdFor, writersRow(first, alone))
	_, err := e.p.ApplySearchBackfill(e.ctx, tenant.SearchBackfillApply{JobID: j.ID, After: 0, Rows: rows, Now: at(610)})
	wait()
	e.ok("ApplySearchBackfill beside a writer", err)
	want := archivedRows(a, b)
	want[alone] = "- 4242"
	e.wantInstanceRows(h, "backfilled beside a writer", "", want)
	e.wantInstanceRows(h, "backfilled beside a writer", search.HiddenPrefix, map[string]string{})
}
