// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	stdmaps "maps"
	"slices"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The instance rows through the paths that make a series' rows again or
// later than its archive: a move, an instance's purge, a rebuild of the
// catalog, and a search backfill of instances archived before the rows were
// kept.

// lineRows returns the instance row each of setupTwo's instances' lines
// gives, by SOP Instance UID, as setInstanceRows archives them: the first
// series' instances with their values, every other one the catalog's
// columns only.
func lineRows(a, b archived) map[string]search.InstanceRow {
	out := map[string]search.InstanceRow{}
	for _, f := range append(slices.Clone(a.files), b.files...) {
		out[f.SOPInstanceUID] = search.InstanceRow{}
	}
	for i, js := range archivedInstances {
		out[a.files[i].SOPInstanceUID] = search.ExtractInstanceJSON(js)
	}
	return out
}

// linesOf returns the instance rows a backfill reads from the metadata of
// the series at p, in order of SOP Instance UID: rows' row of each, under
// the key the series' layout gives it there.
func (e *penv) linesOf(rows map[string]search.InstanceRow, p label.Path) []tenant.SearchBackfillInstance {
	e.Helper()
	out := make([]tenant.SearchBackfillInstance, 0, len(rows))
	for _, u := range slices.Sorted(stdmaps.Keys(rows)) {
		key, err := layout.InstanceKey(p, u)
		e.ok("InstanceKey", err)
		out = append(out, tenant.SearchBackfillInstance{UID: u, Key: key, Row: rows[u]})
	}
	return out
}

// instanceRowsState reads the instance rows' state from the search
// attributes' table: "ready" or "building".
func (e *penv) instanceRowsState(h SearchHooks) string {
	e.Helper()
	rows := h.Select(e.T, e.p, `SELECT state FROM search_attributes WHERE field = ?`, search.InstanceRows)
	if len(rows) != 1 {
		e.Fatalf("the search attributes' table keeps %d states of the instance rows, want one", len(rows))
	}
	return text(rows[0][0])
}

// forgetInstanceRows leaves the store as a tenant whose instances were
// archived before the instance rows were kept: no row in the instance
// tables or their hidden tables, and the rows' state building, as the
// migration that adds the tables records it for a tenant holding instances.
func (e *penv) forgetInstanceRows(h SearchHooks) {
	e.Helper()
	for _, t := range search.InstanceTables() {
		h.Exec(e.T, e.p, `DELETE FROM `+t)
		h.Exec(e.T, e.p, `DELETE FROM `+search.HiddenPrefix+t)
	}
	h.Exec(e.T, e.p, `UPDATE search_attributes SET state = 'building' WHERE field = ?`, search.InstanceRows)
}

// without returns rows without the instances uids names.
func without(rows map[string]string, uids ...string) map[string]string {
	out := stdmaps.Clone(rows)
	for _, u := range uids {
		delete(out, u)
	}
	return out
}

// only returns the rows of the instances uids names.
func only(rows map[string]string, uids ...string) map[string]string {
	out := map[string]string{}
	for _, u := range uids {
		out[u] = rows[u]
	}
	return out
}

// testInstanceRowsFollowAMove guards the instance rows through a move of a
// study to another patient and its undo: no row changes (each names its
// instance's series, which keeps its id), and the view gives each the
// patient the catalog files it under now.
func testInstanceRowsFollowAMove(e *penv, h SearchHooks) {
	c := cenvOf(e)
	c.setInstanceRows()
	a, b := c.setupMove()
	want := e.instanceRowsIn(h, "")
	if len(want) != 10 || !stdmaps.Equal(only(want, slices.Collect(stdmaps.Keys(archivedRows(a, b)))...), archivedRows(a, b)) {
		e.Fatalf("before the move the instance rows are %v, want the 8 archived of pat-01 and the 2 of pat-02", want)
	}
	under := func(patient string) string {
		e.Helper()
		rows := h.Select(e.T, e.p, `SELECT count(*) FROM `+search.InstanceView+` AS v JOIN patients AS p ON p.id = v.parent_patient_id
			WHERE p.label = ?`, patient)
		return text(rows[0][0])
	}
	m, made, err := c.prepareMove(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, "pat-02", 500)
	e.ok("PrepareCorrection of a move", err)
	if !made {
		e.Fatal("the move was not made")
	}
	c.commitMove(m, 600)
	e.wantInstanceRows(h, "a study moved", "", want)
	if n := under("pat-02"); n != "8" {
		e.Errorf("after the move the view files %s instances under pat-02, want its 2 and the moved study's 6", n)
	}
	_, err = e.p.UndoCorrection(e.ctx, m.ID, "the right patient after all", at(700), e.audit(), nil)
	e.ok("UndoCorrection of a move", err)
	e.wantInstanceRows(h, "the move undone", "", want)
	if n := under("pat-02"); n != "2" {
		e.Errorf("after the undo the view files %s instances under pat-02, want its own 2", n)
	}
}

// testInstanceRowsFollowAnInstancePurge guards the purge of one instance's
// delete: its row leaves the hidden tables with the instance, and no other
// instance's row changes.
func testInstanceRowsFollowAnInstancePurge(e *penv, h SearchHooks) {
	c := cenvOf(e)
	c.setInstanceRows()
	a, b := c.setupTwo()
	all := archivedRows(a, b)
	gone := a.files[0].SOPInstanceUID
	d := c.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100), Instance: gone}, 500)
	c.commit(d.ID, 510, nil)
	e.wantInstanceRows(h, "an instance deleted", search.HiddenPrefix, only(all, gone))
	c.purgeNow(d.ID, 600)
	e.wantInstanceRows(h, "an instance deleted and purged", "", without(all, gone))
	e.wantInstanceRows(h, "an instance deleted and purged", search.HiddenPrefix, map[string]string{})
}

// testInstanceRowsThroughARebuild guards the instance rows through a rebuild
// that replaces the catalog: each instance the new catalog holds is given the
// row read from its own line, the same an archive of its file wrote, under
// the series the new catalog holds it in; a row the old catalog held with
// other values is not kept, nor one of an instance the new catalog does not
// hold.
func testInstanceRowsThroughARebuild(e *penv, h SearchHooks) {
	c := cenvOf(e)
	c.setInstanceRows()
	a, b := c.setupTwo()
	want := archivedRows(a, b)
	e.wantInstanceRows(h, "archived", "", want)
	h.Exec(e.T, e.p, `UPDATE `+search.InstanceTable+` SET instance_number = 77 WHERE sop_instance_uid = ?`, a.files[0].SOPInstanceUID)
	h.Exec(e.T, e.p, `INSERT INTO `+search.InstanceTable+` (series_id, sop_instance_uid, instance_number) VALUES (999, '2.25.77', 7)`)
	r := &renv{senv: c.senv}
	if h.Scratch != nil {
		r.scratch = h.Scratch(e.T)
	}
	lines := lineRows(a, b)
	shadow := r.liveSeries()
	for i := range shadow {
		for j := range shadow[i].instances {
			in := &shadow[i].instances[j]
			in.Search = lines[in.SOPInstanceUID]
		}
	}
	r.createRebuild("rb-1", tenant.RebuildReplace)
	w := r.claimRebuild(at(1000))
	// Two instances to a write: a series of three is written in two.
	r.build(w, shadow, 2)
	_, err := e.p.ActivateCatalog(e.ctx, w.Fence(), at(1100))
	e.ok("ActivateCatalog", err)
	e.wantInstanceRows(h, "rebuilt", "", want)
	rows := h.Select(e.T, e.p, `SELECT count(*) FROM `+search.InstanceTable+` AS i JOIN instances AS c ON c.series_id = i.series_id
		AND c.sop_instance_uid = i.sop_instance_uid`)
	if n := text(rows[0][0]); n != "8" {
		e.Errorf("after the rebuild %s of the 8 instance rows name the series the catalog holds their instance in", n)
	}
}

// testInstanceRowsFilledByABackfill guards the backfill of a tenant whose
// instances were archived before the instance rows were kept, among them
// one a delete hid alone and a series a delete hid whole: the rows' state
// is building and the list of attributes does not name it; a job queued for
// the instance rows covers them, reads every series held or hidden page by
// page from the place the database keeps, and writes the row of each
// instance from its line (a line naming an instance of another series
// writes nothing there), each hidden instance's into the hidden tables
// under its delete; its end makes the state ready, and a second job finds
// nothing to fill. The rows are those the archive wrote, and the undo of
// each delete brings back its instances with theirs.
func testInstanceRowsFilledByABackfill(e *penv, h SearchHooks) {
	c := cenvOf(e)
	c.setInstanceRows()
	a, b := c.setupTwo()
	all := archivedRows(a, b)
	e.wantInstanceRows(h, "archived", "", all)
	alone := a.files[1].SOPInstanceUID
	d1 := c.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100), Instance: alone}, 500)
	c.commit(d1.ID, 510, nil)
	d2 := c.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2", Series: "ser-" + uidOf(2, 200)}, 520)
	c.commit(d2.ID, 530, nil)
	hiddenUIDs := []string{alone, b.files[0].SOPInstanceUID, b.files[1].SOPInstanceUID}
	live, hidden := without(all, hiddenUIDs...), only(all, hiddenUIDs...)
	e.wantInstanceRows(h, "deleted", "", live)
	e.wantInstanceRows(h, "deleted", search.HiddenPrefix, hidden)

	e.forgetInstanceRows(h)
	if s := e.instanceRowsState(h); s != "building" {
		e.Fatalf("the instance rows are %s with none written, want building", s)
	}
	states, err := e.p.SearchAttributes(e.ctx)
	e.ok("SearchAttributes", err)
	for _, s := range states {
		if s.Field == search.InstanceRows || !s.Ready {
			e.Errorf("the attributes list %+v: the instance rows are no attribute, and every attribute is ready", s)
		}
	}
	j, err := e.p.QueueSearchBackfill(e.ctx, tenant.SearchBackfillQueue{ID: "sb-i", Field: search.InstanceRows, KeyID: "K1234567890a", Now: at(600)},
		e.audit(), nil)
	e.ok("QueueSearchBackfill of the instance rows", err)
	if j.Counts.Series != 3 {
		e.Errorf("the job covers %d series, want the 2 held and the 1 hidden", j.Counts.Series)
	}
	lines := lineRows(a, b)
	for page := 0; ; page++ {
		// Each page begins where the database says the job stands, as a
		// runner that started again would.
		bj, err := e.p.SearchBackfillJob(e.ctx, j.ID)
		e.ok("SearchBackfillJob", err)
		if !bj.FillsInstances() || !slices.Equal(bj.Fields, []string{search.InstanceRows}) {
			e.Fatalf("the job covers %v, want the instance rows alone", bj.Fields)
		}
		list, err := e.p.SearchBackfillSeries(e.ctx, bj.After, 1)
		e.ok("SearchBackfillSeries", err)
		if len(list) == 0 {
			break
		}
		s := list[0]
		_, err = e.p.ApplySearchBackfill(e.ctx, tenant.SearchBackfillApply{JobID: j.ID, After: bj.After, Now: at(610 + page),
			Rows: []tenant.SearchBackfillRow{{ID: s.ID, Correction: s.Correction, Manifest: s.Manifest, Row: search.Empty(), Instances: e.linesOf(lines, s.Path)}}})
		e.ok("ApplySearchBackfill", err)
		if page == 0 && e.instanceRowsState(h) != "building" {
			e.Errorf("the instance rows are ready before the job ended")
		}
	}
	ended, err := e.p.EndSearchBackfill(e.ctx, j.ID, at(700))
	e.ok("EndSearchBackfill", err)
	if ended.State != tenant.JobDone {
		e.Errorf("the job ended %s, want done", ended.State)
	}
	if s := e.instanceRowsState(h); s != "ready" {
		e.Errorf("the instance rows are %s after the job ended, want ready", s)
	}
	e.wantInstanceRows(h, "backfilled", "", live)
	e.wantInstanceRows(h, "backfilled", search.HiddenPrefix, hidden)
	_, err = e.p.QueueSearchBackfill(e.ctx, tenant.SearchBackfillQueue{ID: "sb-j", Field: search.InstanceRows, KeyID: "K1234567890a", Now: at(710)},
		e.audit(), nil)
	e.wantKind("a job for instance rows ready", err, fault.Precondition)

	for i, d := range []tenant.Correction{d1, d2} {
		_, err := e.p.UndoCorrection(e.ctx, d.ID, "deleted by mistake", at(800+10*i), e.audit(), nil)
		e.ok("UndoCorrection", err)
	}
	e.wantInstanceRows(h, "the deletes undone", "", all)
	e.wantInstanceRows(h, "the deletes undone", search.HiddenPrefix, map[string]string{})
}

// testInstanceRowsOfASkippedSeries guards a series whose metadata a backfill
// could not read: its instances are given the catalog's columns only, so
// each instance has a row with its values missing, never one that is false,
// and the job ends partial with the rows ready.
func testInstanceRowsOfASkippedSeries(e *penv, h SearchHooks) {
	c := cenvOf(e)
	c.setInstanceRows()
	a, b := c.setupTwo()
	e.forgetInstanceRows(h)
	j, err := e.p.QueueSearchBackfill(e.ctx, tenant.SearchBackfillQueue{ID: "sb-i", Field: search.InstanceRows, KeyID: "K1234567890a", Now: at(600)},
		e.audit(), nil)
	e.ok("QueueSearchBackfill of the instance rows", err)
	list, err := e.p.SearchBackfillSeries(e.ctx, 0, 100)
	e.ok("SearchBackfillSeries", err)
	lines := lineRows(a, b)
	var rows []tenant.SearchBackfillRow
	for _, s := range list {
		rows = append(rows, tenant.SearchBackfillRow{ID: s.ID, Manifest: s.Manifest, Row: search.Empty(), Instances: e.linesOf(lines, s.Path),
			Skipped: s.Path.Series == "ser-"+uidOf(2, 100)})
	}
	_, err = e.p.ApplySearchBackfill(e.ctx, tenant.SearchBackfillApply{JobID: j.ID, After: 0, Rows: rows, Now: at(610)})
	e.ok("ApplySearchBackfill", err)
	ended, err := e.p.EndSearchBackfill(e.ctx, j.ID, at(620))
	e.ok("EndSearchBackfill", err)
	if ended.State != tenant.JobPartial {
		e.Errorf("the job ended %s, want partial", ended.State)
	}
	want := archivedRows(a, b)
	for _, f := range a.files[:3] {
		want[f.SOPInstanceUID] = "- -"
	}
	e.wantInstanceRows(h, "a series skipped", "", want)
	if s := e.instanceRowsState(h); s != "ready" {
		e.Errorf("the instance rows are %s after the job ended, want ready", s)
	}
}

// testInstanceRowsOfAUIDArchivedAgain guards a hidden instance whose line
// names another file than the one the delete hid (its UID archived again
// since, under a key of its own): it is given the catalog's columns only,
// never the values of the other file, and every other instance its line's.
func testInstanceRowsOfAUIDArchivedAgain(e *penv, h SearchHooks) {
	c := cenvOf(e)
	c.setInstanceRows()
	a, b := c.setupTwo()
	all := archivedRows(a, b)
	alone := a.files[1].SOPInstanceUID
	d := c.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100), Instance: alone}, 500)
	c.commit(d.ID, 510, nil)
	e.forgetInstanceRows(h)
	j, err := e.p.QueueSearchBackfill(e.ctx, tenant.SearchBackfillQueue{ID: "sb-i", Field: search.InstanceRows, KeyID: "K1234567890a", Now: at(600)},
		e.audit(), nil)
	e.ok("QueueSearchBackfill of the instance rows", err)
	list, err := e.p.SearchBackfillSeries(e.ctx, 0, 100)
	e.ok("SearchBackfillSeries", err)
	var rows []tenant.SearchBackfillRow
	for _, s := range list {
		read := e.linesOf(lineRows(a, b), s.Path)
		for i := range read {
			if read[i].UID == alone {
				read[i].Key += ".r2.dcm"
			}
		}
		rows = append(rows, tenant.SearchBackfillRow{ID: s.ID, Correction: s.Correction, Manifest: s.Manifest, Row: search.Empty(), Instances: read})
	}
	_, err = e.p.ApplySearchBackfill(e.ctx, tenant.SearchBackfillApply{JobID: j.ID, After: 0, Rows: rows, Now: at(610)})
	e.ok("ApplySearchBackfill", err)
	e.wantInstanceRows(h, "backfilled", "", without(all, alone))
	e.wantInstanceRows(h, "backfilled", search.HiddenPrefix, map[string]string{alone: "- -"})
}
