// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"strings"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The undo of a correction published while an attribute, extra or built
// in, was being filled, once the fill has passed the series: the row the
// correction kept was read before the fill wrote the attribute's value, so
// it holds none, and an undo that gave it back as it was would wipe the
// value the fill wrote, for good, since no job reads the series again.

// undoFill is the tenant of the undo-after-fill cases: setupTwo, each
// series' file holding a contrast agent and an Echo Time of its own, the
// rows archived without the Echo Time (as before the attribute was added),
// and the attribute of the case being filled by a queued job.
type undoFill struct {
	*cenv
	// b is study 2's archive, its one series of two instances.
	b archived
	// files is each series' file's header by Series Instance UID.
	files map[string][]byte
	// field is the attribute being filled; job the id of the job filling it.
	field, job string
}

// The series every case changes: study 2's, and its path.
var (
	undoSeriesUID = uidOf(2, 200)
	undoSeries    = "pat-01/stu-2/ser-" + undoSeriesUID
)

// newUndoFill makes the tenant, with the built-in Echo Time being filled
// when builtIn, else the extra Contrast/Bolus Agent.
func newUndoFill(e *penv, h SearchHooks, builtIn bool) *undoFill {
	e.Helper()
	u := &undoFill{cenv: cenvOf(e), files: map[string][]byte{}}
	agents := map[[2]int]string{{1, 0}: "Omnipaque 350", {1, 1}: "Gadovist", {2, 0}: "Visipaque"}
	echoes := map[[2]int]string{{1, 0}: "10", {1, 1}: "20", {2, 0}: "30"}
	bases := map[int]int{1: 0, 2: 10000}
	archivedRows := map[string]search.Row{}
	for k, vals := range searchRowsOfTwo {
		with := maps(vals)
		with["ContrastBolusAgent"] = agents[k]
		with[backfillField] = echoes[k]
		seriesUID := uidOf(2, k[0]*100+k[1])
		u.files[seriesUID] = e.headerOf(with)
		delete(with, backfillField)
		archivedRows[seriesUID] = search.ExtractJSON(e.headerOf(with), uidOf(3, bases[k[0]]+1000*k[1]))
	}
	u.rows = func(studyUID, series int) search.Row { return archivedRows[uidOf(2, studyUID*100+series)] }
	_, u.b = u.setupTwo()
	if builtIn {
		h.Building(e.T, e.p, backfillField)
		u.field, u.job = backfillField, e.queueBackfill("sb-1").ID
		return u
	}
	_, j, err := e.addExtra("sx-1", "ContrastBolusAgent")
	e.ok("AddSearchExtra", err)
	if j.ID == "" {
		e.Fatal("an extra attribute added to a tenant holding series made no job")
	}
	u.field, u.job = "ContrastBolusAgent", j.ID
	return u
}

// value returns the value of the case's attribute in a header of the
// values given, as a condition writes it.
func (u *undoFill) value(agent, echo string) string {
	if u.field == backfillField {
		return echo
	}
	return `"` + agent + `"`
}

// fill runs the job over every series, as its runner does, each series'
// row read from its header in files with its held instance of the lowest
// UID as the source, two series to a page; then ends it.
func (u *undoFill) fill(files map[string][]byte) {
	u.Helper()
	bj, err := u.p.SearchBackfillJob(u.ctx, u.job)
	u.ok("SearchBackfillJob", err)
	after := int64(0)
	for page := 0; ; page++ {
		list, err := u.p.SearchBackfillSeries(u.ctx, after, 2)
		u.ok("SearchBackfillSeries", err)
		if len(list) == 0 {
			break
		}
		var rows []tenant.SearchBackfillRow
		for _, s := range list {
			js, ok := files[strings.TrimPrefix(s.Path.Series, "ser-")]
			if !ok {
				u.Fatalf("the archive holds series %v the fixture does not", s.Path)
			}
			held, _, err := u.p.ListHeldInstances(u.ctx, s.Path, master.Page{Limit: 10})
			u.ok("ListHeldInstances", err)
			low := held[0].SOPInstanceUID
			for _, in := range held {
				low = min(low, in.SOPInstanceUID)
			}
			if s.Correction == "" && s.Lowest != low {
				u.Fatalf("series %v is listed with lowest instance %q, want %q", s.Path, s.Lowest, low)
			}
			rows = append(rows, tenant.SearchBackfillRow{ID: s.ID, Manifest: s.Manifest, Correction: s.Correction, Lowest: s.Lowest,
				Row: search.ExtractJSON(js, low).WithExtras(bj.Extras)})
		}
		got, err := u.p.ApplySearchBackfill(u.ctx, tenant.SearchBackfillApply{JobID: u.job, After: after, Rows: rows, Now: at(600 + page)})
		u.ok("ApplySearchBackfill", err)
		after = got.After
	}
	_, err = u.p.EndSearchBackfill(u.ctx, u.job, at(700))
	u.ok("EndSearchBackfill", err)
}

// filesWith returns the series' headers with study 2's series' replaced by
// js.
func (u *undoFill) filesWith(js []byte) map[string][]byte {
	out := make(map[string][]byte, len(u.files))
	for k, v := range u.files {
		out[k] = v
	}
	out[undoSeriesUID] = js
	return out
}

// testSearchUndoAfterFill guards the undo of an edit of study 2's series
// published while an attribute (built in when builtIn, else extra) was being
// filled and before the fill reached the series, undone after the fill wrote
// the series' value. When the edit changed the file the series' row is read
// from (sourceEdited: every file), the fill wrote the edited value, and the
// undo reads the row again from the file's restored line: the value the file
// holds again is found, the edited one is not. When it changed only a later
// file, the fill wrote the unchanged file's value, and the undo keeps it.
func testSearchUndoAfterFill(builtIn, sourceEdited bool) func(*penv, SearchHooks) {
	return func(e *penv, h SearchHooks) {
		u := newUndoFill(e, h, builtIn)
		target := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2", Series: "ser-" + undoSeriesUID}
		if !sourceEdited {
			target.Instance = u.b.files[1].SOPInstanceUID
		}
		targets, err := u.editsOf().EditTargets(e.ctx, target, tenant.MaxEditInstances+1)
		e.ok("EditTargets", err)
		edits := make([]tenant.EditPrepared, len(targets))
		for i, t := range targets {
			edits[i] = tenant.EditPrepared{UID: t.UID, SeriesUID: t.SeriesUID, OldRevision: t.Revision, OldSHA256: t.SHA256,
				RestoreLine: instanceLine(t.UID, u.files[undoSeriesUID])}
		}
		ed, _, err := e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: u.newID(510), Kind: record.KindEdit, Target: target,
			Confirm: editConfirm(510), Reason: "series named wrongly", Edits: edits, Now: at(510)}, e.audit(), nil)
		e.ok("PrepareCorrection of an edit", err)
		edited := e.headerOf(map[string]string{"Modality": "CT", "ContrastBolusAgent": "Ultravist", backfillField: "99"})
		cc := tenant.CorrectionCommit{ID: ed.ID, Now: at(520), Grace: grace, Manifests: map[string]tenant.SHA256{}, Search: map[string]search.Row{}}
		for i, t := range targets {
			cc.Edits = append(cc.Edits, tenant.EditWritten{UID: t.UID, SHA256: sum(8000 + i), Size: 900, Line: instanceLine(t.UID, edited)})
			cc.Manifests[t.SeriesUID] = sum(9000)
		}
		cc.Search[undoSeriesUID] = search.ExtractJSON(edited, targets[0].UID)
		_, err = e.p.CommitCorrection(e.ctx, cc)
		e.ok("CommitCorrection of an edit", err)

		old, changed := u.field+" == "+u.value("Visipaque", "30"), u.field+" == "+u.value("Ultravist", "99")
		if sourceEdited {
			u.fill(u.filesWith(edited))
			e.wantExtraFound("filled after the edit", changed, undoSeries)
		} else {
			u.fill(u.files)
			e.wantExtraFound("filled after an edit of a later file", old, undoSeries)
		}
		_, err = u.editsOf().BeginEditUndo(e.ctx, ed.ID, "the values were right", at(720), e.audit(), nil)
		e.ok("BeginEditUndo", err)
		_, err = u.editsOf().UndoEdit(e.ctx, tenant.EditUndo{ID: ed.ID, Now: at(730), Manifests: map[string]tenant.SHA256{undoSeriesUID: sum(9710)}})
		e.ok("UndoEdit", err)
		e.wantExtraFound("the edit undone", old, undoSeries)
		e.wantExtraFound("the edit undone", changed)
		e.wantExtraFound("the edit undone", `Modality == "CT" and `+u.field+" absent")
	}
}

// testSearchDeleteUndoAfterFill guards the undo of a delete of the file
// study 2's series' row is read from (its lowest UID), published while an
// attribute (built in when builtIn, else extra) was being filled and before
// the fill reached the series, undone after the fill wrote the series' value
// from the file left, which holds another. With the line of the file shown
// again (withLine) the series has that file's value; without it, none:
// never the other file's.
func testSearchDeleteUndoAfterFill(builtIn, withLine bool) func(*penv, SearchHooks) {
	return func(e *penv, h SearchHooks) {
		u := newUndoFill(e, h, builtIn)
		first, second := u.b.files[0].SOPInstanceUID, u.b.files[1].SOPInstanceUID
		d := u.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2", Series: "ser-" + undoSeriesUID, Instance: first}, 510)
		left := e.headerOf(map[string]string{"Modality": "CT", "ContrastBolusAgent": "Ultravist", backfillField: "99"})
		listed, err := u.p.SearchBackfillSeries(u.ctx, 0, 100)
		e.ok("SearchBackfillSeries", err)
		_, err = e.p.CommitCorrection(e.ctx, tenant.CorrectionCommit{ID: d.ID, Now: at(520), Grace: grace,
			Search: map[string]search.Row{undoSeriesUID: search.ExtractJSON(left, second)}})
		e.ok("CommitCorrection of a delete", err)
		// A page listed before the delete was read from the file now hidden.
		var early []tenant.SearchBackfillRow
		for _, s := range listed {
			early = append(early, tenant.SearchBackfillRow{ID: s.ID, Manifest: s.Manifest, Lowest: s.Lowest, Skipped: true})
		}
		_, err = u.p.ApplySearchBackfill(u.ctx, tenant.SearchBackfillApply{JobID: u.job, Rows: early, Now: at(530)})
		e.wantIs("a page listed before the series' lowest file was deleted", err, tenant.ErrSearchBackfillStale, fault.Precondition)
		u.fill(u.filesWith(left))
		old, other := u.field+" == "+u.value("Visipaque", "30"), u.field+" == "+u.value("Ultravist", "99")
		e.wantExtraFound("filled after the delete", other, undoSeries)
		var line []byte
		if withLine {
			line = instanceLine(first, u.files[undoSeriesUID])
		}
		_, err = e.p.UndoDelete(e.ctx, d.ID, "the wrong instance", tenant.ShownLine{Line: line}, at(720), e.audit(), nil)
		e.ok("UndoDelete", err)
		e.wantExtraFound("the delete undone", other)
		if withLine {
			e.wantExtraFound("the delete undone", old, undoSeries)
			e.wantExtraFound("the delete undone", `Modality == "CT" and `+u.field+" absent")
			return
		}
		e.wantExtraFound("the delete undone without its line", old)
		e.wantExtraFound("the delete undone without its line", `Modality == "CT" and `+u.field+" absent", undoSeries)
	}
}

// testSearchDeleteKeptNoRow guards the same undo where the delete kept no
// search row of the file it hid: the series had none then (noRow), as one
// archived before the search tables were, which the fill of a built-in
// attribute then gave a row; or the publish was given no row of
// the file left (its metadata not read), and the series then answers with no
// value, never the hidden file's. After the fill and the undo the series has
// the file's own value with its line (withLine), and none without it: never
// the other file's.
func testSearchDeleteKeptNoRow(noRow, withLine bool) func(*penv, SearchHooks) {
	return func(e *penv, h SearchHooks) {
		u := newUndoFill(e, h, noRow)
		first := u.b.files[0].SOPInstanceUID
		if noRow {
			for _, table := range search.Tables() {
				h.Exec(e.T, e.p, "DELETE FROM "+table+" WHERE series_id = (SELECT id FROM series WHERE series_uid = ?)", undoSeriesUID)
			}
		} else {
			e.wantExtraFound("archived", `Modality == "CT"`, undoSeries)
		}
		d := u.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2", Series: "ser-" + undoSeriesUID, Instance: first}, 510)
		_, err := e.p.CommitCorrection(e.ctx, tenant.CorrectionCommit{ID: d.ID, Now: at(520), Grace: grace})
		e.ok("CommitCorrection of a delete", err)
		e.wantExtraFound("deleted with no row of the file left", `Modality == "CT"`)
		u.fill(u.filesWith(e.headerOf(map[string]string{"Modality": "CT", "ContrastBolusAgent": "Ultravist", backfillField: "99"})))
		old, other := u.field+" == "+u.value("Visipaque", "30"), u.field+" == "+u.value("Ultravist", "99")
		e.wantExtraFound("filled after the delete", other, undoSeries)
		var line []byte
		if withLine {
			line = instanceLine(first, u.files[undoSeriesUID])
		}
		_, err = e.p.UndoDelete(e.ctx, d.ID, "the wrong instance", tenant.ShownLine{Line: line}, at(720), e.audit(), nil)
		e.ok("UndoDelete", err)
		e.wantExtraFound("the delete undone", other)
		if withLine {
			e.wantExtraFound("the delete undone", old, undoSeries)
			e.wantExtraFound("the delete undone", `Modality == "CT"`, undoSeries)
			return
		}
		e.wantExtraFound("the delete undone without its line", old)
	}
}
