// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"time"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The series whose search values a storage did not give when they were to be
// read (tenant.SearchOwing): when a series owes them, when it does not, and
// what may be written for it.

// owed is the tenant of these cases: setupTwo with its search rows. The
// series changed is study 1's first, of three instances, its row read from
// the lowest of them.
type owed struct {
	*cenv
	// path is the series' path as a search answers it, uids its instances,
	// the lowest first.
	path string
	uids []string
	// files are the headers of the instances after the first: each of a
	// manufacturer no other file has.
	files map[string][]byte
}

// The manufacturers of the files of the series the cases change.
const (
	makerOfFirst  = `Manufacturer == "ACME" and ImageType == "PRIMARY"`
	makerOfSecond = `Manufacturer == "SECONDCO"`
	makerOfThird  = `Manufacturer == "THIRDCO"`
)

// newOwed makes the tenant.
func newOwed(e *penv) *owed {
	e.Helper()
	o := &owed{cenv: cenvOf(e), path: "pat-01/stu-1/ser-" + uidOf(2, 100), files: map[string][]byte{}}
	o.setSearchRows()
	a, _ := o.setupTwo()
	for i := range 3 {
		o.uids = append(o.uids, a.files[i].SOPInstanceUID)
	}
	o.files[o.uids[1]] = e.headerOf(map[string]string{"Modality": "MR", "Manufacturer": "SECONDCO", "ContrastBolusAgent": "Gadovist"})
	o.files[o.uids[2]] = e.headerOf(map[string]string{"Modality": "MR", "Manufacturer": "THIRDCO", "ContrastBolusAgent": "Visipaque"})
	o.wantFound("archived", makerOfFirst, o.path)
	return o
}

// rowOf returns the search row the file of the instance gives.
func (o *owed) rowOf(uid string) search.Row { return search.ExtractJSON(o.files[uid], uid) }

// remove publishes a delete of the instance at second s, with what was read
// for the series: row, or none when nil, unread saying why.
func (o *owed) remove(uid string, s int, row *search.Row, unread bool) tenant.Correction {
	o.Helper()
	d := o.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100), Instance: uid}, s)
	cc := tenant.CorrectionCommit{ID: d.ID, Now: at(s + 5), Grace: grace, SearchUnread: unread}
	if row != nil {
		cc.Search = map[string]search.Row{uidOf(2, 100): *row}
	}
	c, err := o.p.CommitCorrection(o.ctx, cc)
	o.ok("CommitCorrection of an instance delete", err)
	return c
}

// undo undoes a delete at second s with the line given.
func (o *owed) undo(id string, s int, line tenant.ShownLine) {
	o.Helper()
	_, err := o.p.UndoDelete(o.ctx, id, "the wrong instance", line, at(s), o.audit(), nil)
	o.ok("UndoDelete", err)
}

// wantOwing fails the test unless n series owe values.
func (o *owed) wantOwing(when string, n int64) {
	o.Helper()
	got, err := o.p.SeriesOwingSearch(o.ctx)
	o.ok("SeriesOwingSearch", err)
	if got != n {
		o.Errorf("%s: %d series owe search values, want %d", when, got, n)
	}
}

// due returns the one series due at second s, read from the instance low.
func (o *owed) due(when string, s int, low string) tenant.SearchOwed {
	o.Helper()
	got, err := o.p.SearchOwedDue(o.ctx, tenant.SearchOwed{}, at(s), 10)
	o.ok("SearchOwedDue", err)
	if len(got) != 1 {
		o.Fatalf("%s: %d series are due, want 1: %+v", when, len(got), got)
	}
	d := got[0]
	if d.Lowest != low || d.Path.Series != "ser-"+uidOf(2, 100) || d.Storage == "" || d.Manifest.IsZero() || (low != "") != (d.Key != "") {
		o.Fatalf("%s: the series due is %+v, want %s read from instance %q", when, d, o.path, low)
	}
	if more, err := o.p.SearchOwedDue(o.ctx, d, at(s), 10); err != nil || len(more) != 0 {
		o.Fatalf("%s: after the series due come %+v (%v), want none", when, more, err)
	}
	return d
}

// fill hands the database a fill and fails unless it is taken as want says.
func (o *owed) fill(when string, f tenant.SearchOwedFill, want bool) {
	o.Helper()
	got, err := o.p.FillSearchOwed(o.ctx, f)
	o.ok("FillSearchOwed", err)
	if got != want {
		o.Errorf("%s: the fill was written: %v, want %v", when, got, want)
	}
}

// testSearchOwedByADelete guards which deletes leave a series owing its
// search values: the one of the instance its row was read from, when the
// next file was not read, and the one given values of an instance the
// series no longer shows, which are not written. None does where another
// instance was deleted, where the caller says there was nothing to read,
// where the next file answered without a header, or where the series itself
// went.
func testSearchOwedByADelete(e *penv, _ SearchHooks) {
	o := newOwed(e)
	c := o.remove(o.uids[1], 500, nil, true)
	o.wantOwing("an instance the row was not read from deleted", 0)
	o.undo(c.ID, 510, tenant.ShownLine{Unread: true})
	o.wantOwing("that delete undone", 0)

	c = o.remove(o.uids[0], 520, nil, false)
	o.wantFound("deleted with nothing to read", makerOfFirst)
	o.wantOwing("deleted with nothing to read", 0)
	o.undo(c.ID, 530, tenant.ShownLine{Unread: true})
	o.wantFound("that delete undone", makerOfFirst, o.path)
	o.wantOwing("that delete undone, its row whole", 0)

	none := search.ExtractJSON([]byte("{}"), o.uids[1])
	c = o.remove(o.uids[0], 540, &none, false)
	o.wantOwing("deleted, the next file holding no header", 0)
	o.undo(c.ID, 550, tenant.ShownLine{})

	whole := o.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100)}, 560)
	_, err := o.p.CommitCorrection(o.ctx, tenant.CorrectionCommit{ID: whole.ID, Now: at(565), Grace: grace, SearchUnread: true})
	o.ok("CommitCorrection of a series' delete", err)
	o.wantOwing("the series deleted", 0)
	o.undo(whole.ID, 570, tenant.ShownLine{})

	c = o.remove(o.uids[0], 580, nil, true)
	o.wantFound("deleted, the next file not read", makerOfFirst)
	o.wantOwing("deleted, the next file not read", 1)
	d := o.due("deleted, the next file not read", 585, o.uids[1])
	if d.Attempts != 0 || !d.Since.Equal(at(585)) || !d.NextTry.Equal(at(585)) {
		o.Errorf("a series just left without values is %+v, want due at once since the delete", d)
	}
	o.undo(c.ID, 590, tenant.ShownLine{Unread: true})
	o.wantFound("that delete undone", makerOfFirst, o.path)
	o.wantOwing("that delete undone, its row whole again", 0)

	// The next file deleted between its read and the publish.
	second := o.remove(o.uids[1], 600, nil, true)
	late := o.rowOf(o.uids[1])
	o.remove(o.uids[0], 610, &late, false)
	o.wantFound("given the values of an instance hidden since", makerOfSecond)
	o.wantOwing("given the values of an instance hidden since", 1)
	o.due("given the values of an instance hidden since", 620, o.uids[2])
	o.undo(second.ID, 630, tenant.ShownLine{Line: instanceLine(o.uids[1], o.files[o.uids[1]])})
	o.wantFound("the lowest instance shown again with its line", makerOfSecond, o.path)
	o.wantOwing("the lowest instance shown again with its line", 0)
}

// testSearchOwedFilled guards what is written for a series that owes its
// values: nothing read from an instance that is not its lowest any more, or
// under another object or manifest than the catalog's, the series staying
// due; the values of the lowest as it is, the debt gone with the same
// write; and nothing once nothing is owed.
func testSearchOwedFilled(e *penv, _ SearchHooks) {
	o := newOwed(e)
	o.remove(o.uids[0], 500, nil, true)
	listed := o.due("owed", 510, o.uids[1])
	right := tenant.SearchOwedFill{Owed: listed, Row: o.rowOf(o.uids[1])}

	key, manifest := right, right
	key.Owed.Key += ".r2"
	o.fill("read from another revision's object", key, false)
	manifest.Owed.Manifest = sum(4242)
	o.fill("read under another manifest", manifest, false)
	_, err := o.p.FillSearchOwed(o.ctx, tenant.SearchOwedFill{Owed: listed, Row: o.rowOf(o.uids[2])})
	if err == nil {
		o.Error("a fill read from another instance than the one listed was taken")
	}

	second := o.remove(o.uids[1], 520, nil, true)
	o.fill("read from an instance deleted since", right, false)
	o.wantFound("read from an instance deleted since", makerOfSecond)
	o.wantOwing("read from an instance deleted since", 1)
	next := o.due("the lowest deleted", 530, o.uids[2])
	o.undo(second.ID, 540, tenant.ShownLine{Unread: true})
	o.fill("read from a higher instance than one shown since", tenant.SearchOwedFill{Owed: next, Row: o.rowOf(o.uids[2])}, false)
	o.wantFound("read from a higher instance than one shown since", makerOfThird)

	right.Owed = o.due("the lowest shown again, unread", 550, o.uids[1])
	o.fill("read from the lowest", right, true)
	o.wantFound("filled", makerOfSecond, o.path)
	o.wantOwing("filled", 0)
	o.fill("read a second time", right, false)
}

// testSearchOwedWaits guards the wait between reads that fail: each one is
// counted once, the series not due until it has passed, the wait doubled up
// to its longest; and a file that answers and holds no header ends the
// debt, the row naming it, so the delete of that file is seen to change the
// series' values.
func testSearchOwedWaits(e *penv, _ SearchHooks) {
	for attempts, want := range map[int]time.Duration{1: time.Minute, 2: 2 * time.Minute, 5: 16 * time.Minute, 9: 256 * time.Minute, 10: 6 * time.Hour, 1000: 6 * time.Hour} {
		if got := tenant.SearchOwedWait(attempts); got != want {
			e.Errorf("after %d reads that failed the next waits %v, want %v", attempts, got, want)
		}
	}
	o := newOwed(e)
	o.remove(o.uids[0], 500, nil, true)
	first := o.due("owed", 505, o.uids[1])
	o.ok("PostponeSearchOwed", o.p.PostponeSearchOwed(o.ctx, first, at(600)))
	o.ok("PostponeSearchOwed of a read counted already", o.p.PostponeSearchOwed(o.ctx, first, at(900)))
	if got, err := o.p.SearchOwedDue(o.ctx, tenant.SearchOwed{}, at(659), 10); err != nil || len(got) != 0 {
		o.Fatalf("a minute is not over and %+v (%v) is due", got, err)
	}
	second := o.due("a minute after the read that failed", 660, o.uids[1])
	if second.Attempts != 1 || !second.Since.Equal(first.Since) {
		o.Errorf("after one read that failed the series is %+v, want one attempt since %v", second, first.Since)
	}
	o.ok("PostponeSearchOwed", o.p.PostponeSearchOwed(o.ctx, second, at(660)))
	if got, err := o.p.SearchOwedDue(o.ctx, tenant.SearchOwed{}, at(660+119), 10); err != nil || len(got) != 0 {
		o.Fatalf("two minutes are not over and %+v (%v) is due", got, err)
	}
	last := o.due("two minutes after the second", 660+120, o.uids[1])

	o.fill("the file holds no header", tenant.SearchOwedFill{Owed: last, NoHeader: true}, true)
	o.wantOwing("the file holds no header", 0)
	o.wantFound("the file holds no header", `Modality absent`, o.path)
	third := o.rowOf(o.uids[2])
	o.remove(o.uids[1], 900, &third, false)
	o.wantFound("the file without a header deleted", makerOfThird, o.path)
}

// testSearchOwedGoesWithItsSeries guards a series deleted while it owes its
// values: nothing is due for it, its undo brings the debt back with it, and
// its purge leaves no row of it.
func testSearchOwedGoesWithItsSeries(e *penv, h SearchHooks) {
	o := newOwed(e)
	first := o.remove(o.uids[0], 500, nil, true)
	o.purgeNow(first.ID, 510)
	rows := func(when string, shown, hidden string) {
		o.Helper()
		for table, want := range map[string]string{"search_owed": shown, "hidden_search_owed": hidden} {
			if n := text(h.Select(e.T, e.p, `SELECT count(*) FROM `+table)[0][0]); n != want {
				o.Errorf("%s: %s holds %s rows, want %s", when, table, n, want)
			}
		}
	}
	rows("the deleted instance purged", "1", "0")
	last := o.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, 600)
	o.commit(last.ID, 610, nil)
	o.wantOwing("its study deleted", 0)
	rows("its study deleted", "0", "1")
	o.undo(last.ID, 620, tenant.ShownLine{})
	o.wantOwing("its study's delete undone", 1)
	o.due("its study's delete undone", 620, o.uids[1])
	rows("its study's delete undone", "1", "0")
	last = o.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, 700)
	o.commit(last.ID, 710, nil)
	o.purgeNow(last.ID, 720)
	rows("its study purged", "0", "0")
}

// testSearchOwedByAnUndo guards the undo of a delete whose line was not
// read: the attribute added since the archive, which the row kept at the
// delete does not answer for, is owed and holds no other file's value; one
// whose file holds no header is not owed; and the values read later are
// written, the attribute's included though it is still being filled.
func testSearchOwedByAnUndo(e *penv, _ SearchHooks) {
	o := newOwed(e)
	_, j, err := o.addExtra("sx-1", "ContrastBolusAgent")
	o.ok("AddSearchExtra", err)
	if j.ID == "" {
		o.Fatal("an attribute added to a tenant holding series made no job")
	}
	second := o.rowOf(o.uids[1])
	c := o.remove(o.uids[0], 510, &second, false)
	o.wantFound("deleted", makerOfSecond, o.path)
	o.undo(c.ID, 520, tenant.ShownLine{})
	o.wantFound("undone, its file without a header", makerOfFirst, o.path)
	o.wantOwing("undone, its file without a header", 0)

	c = o.remove(o.uids[0], 530, &second, false)
	o.undo(c.ID, 540, tenant.ShownLine{Unread: true})
	o.wantFound("undone, its line not read", makerOfFirst, o.path)
	o.wantOwing("undone, its line not read", 1)
	d := o.due("undone, its line not read", 540, o.uids[0])
	again := o.headerOf(map[string]string{"Modality": "MR", "Manufacturer": "ACME", "ImageType": `ORIGINAL\PRIMARY`, "ContrastBolusAgent": "Omnipaque 350"})
	o.fill("its line read later", tenant.SearchOwedFill{Owed: d, Row: search.ExtractJSON(again, o.uids[0])}, true)
	o.wantOwing("its line read later", 0)
	bj, err := o.p.SearchBackfillJob(o.ctx, j.ID)
	o.ok("SearchBackfillJob", err)
	listed, err := o.p.SearchBackfillSeries(o.ctx, 0, 100)
	o.ok("SearchBackfillSeries", err)
	var rest []tenant.SearchBackfillRow
	for _, s := range listed {
		rest = append(rest, tenant.SearchBackfillRow{ID: s.ID, Manifest: s.Manifest, Lowest: s.Lowest, Skipped: true})
	}
	_, err = o.p.ApplySearchBackfill(o.ctx, tenant.SearchBackfillApply{JobID: j.ID, After: bj.After, Rows: rest, Now: at(560)})
	o.ok("ApplySearchBackfill", err)
	_, err = o.p.EndSearchBackfill(o.ctx, j.ID, at(570))
	o.ok("EndSearchBackfill", err)
	o.wantExtraFound("its line read later", `ContrastBolusAgent == "Omnipaque 350"`, o.path)
}

// testSearchOwedByAnEditUndo guards the undo of an edit of a series that
// had no values to keep: the edited values, which the undo takes back, are
// not left to be found; with the line of the file put back its own are, and
// with a line that holds no header the series owes them.
func testSearchOwedByAnEditUndo(read bool) func(*penv, SearchHooks) {
	return func(e *penv, _ SearchHooks) {
		o := newOwed(e)
		o.purgeNow(o.remove(o.uids[0], 500, nil, true).ID, 510)
		target := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100)}
		targets, err := o.editsOf().EditTargets(o.ctx, target, tenant.MaxEditInstances+1)
		o.ok("EditTargets", err)
		edits := make([]tenant.EditPrepared, len(targets))
		for i, t := range targets {
			line := instanceLine(t.UID, nil)
			if read {
				line = instanceLine(t.UID, o.files[t.UID])
			}
			edits[i] = tenant.EditPrepared{UID: t.UID, SeriesUID: t.SeriesUID, OldRevision: t.Revision, OldSHA256: t.SHA256, RestoreLine: line}
		}
		c, _, err := o.p.PrepareCorrection(o.ctx, tenant.CorrectionPrepare{ID: o.newID(600), Kind: record.KindEdit, Target: target,
			Confirm: editConfirm(600), Reason: "series named wrongly", Edits: edits, Now: at(600)}, o.audit(), nil)
		o.ok("PrepareCorrection of an edit", err)
		js := o.headerOf(map[string]string{"Modality": "MR", "Manufacturer": "EDITCO"})
		cc := tenant.CorrectionCommit{ID: c.ID, Now: at(605), Grace: grace, Manifests: map[string]tenant.SHA256{uidOf(2, 100): sum(9000)},
			Search: map[string]search.Row{uidOf(2, 100): search.ExtractJSON(js, targets[0].UID)}}
		for i, t := range targets {
			cc.Edits = append(cc.Edits, tenant.EditWritten{UID: t.UID, SHA256: sum(8000 + i), Size: 900, Line: instanceLine(t.UID, js)})
		}
		_, err = o.p.CommitCorrection(o.ctx, cc)
		o.ok("CommitCorrection of an edit", err)
		o.wantFound("edited while it owes its values", `Manufacturer == "EDITCO"`, o.path)
		o.wantOwing("edited, its values written with the edit", 0)

		_, err = o.editsOf().BeginEditUndo(o.ctx, c.ID, "the values were right", at(610), o.audit(), nil)
		o.ok("BeginEditUndo", err)
		_, err = o.editsOf().UndoEdit(o.ctx, tenant.EditUndo{ID: c.ID, Now: at(615), Manifests: map[string]tenant.SHA256{uidOf(2, 100): sum(9500)}})
		o.ok("UndoEdit", err)
		o.wantFound("the edit undone", `Manufacturer == "EDITCO"`)
		if read {
			o.wantFound("undone with its lines", makerOfSecond, o.path)
			o.wantOwing("undone with its lines", 0)
			return
		}
		o.wantOwing("undone with lines that hold no header", 1)
		o.due("undone with lines that hold no header", 620, o.uids[1])
	}
}

// testSearchOwedByAWithdrawal guards a withdrawal that shows some instances
// of a series again and leaves hidden the one its row was read from: with
// the lines not read the series owes the values of the lowest shown, and is
// found by none of the hidden one's; with them it is found by its own.
func testSearchOwedByAWithdrawal(read bool) func(*penv, SearchHooks) {
	return func(e *penv, _ SearchHooks) {
		c := cenvOf(e)
		c.rows = func(_, series int) search.Row {
			if series != 0 {
				return search.Row{}
			}
			return search.ExtractJSON(e.headerOf(map[string]string{"Manufacturer": "ACME"}), uidOf(3, 0))
		}
		o := &owed{cenv: c, path: "pat-01/stu-1/" + seriesPath(0).Series}
		w := o.shareWorld()
		found := o.found(`Manufacturer == "ACME"`)
		if len(found) != 1 {
			o.Fatalf("the series is found as %v before its deletes", found)
		}
		d1 := o.rejectionDelete(w.r1, instanceTarget(0, uidOf(3, 1)), []int{2}, 100)
		o.rejectionDelete(w.r2, instanceTarget(0, uidOf(3, 2)), []int{1}, 110)
		o.rejectionDelete(w.r2, instanceTarget(0, uidOf(3, 3)), []int{2}, 120)
		series := o.rejectionDelete(w.r1, instanceTarget(0, uidOf(3, 0)), []int{1}, 140)
		if series.Level != record.LevelSeries {
			o.Fatalf("the delete of the last instance is at level %s, want series", series.Level)
		}
		u := tenant.WithdrawnDelete{ID: d1.ID, ShownLine: tenant.ShownLine{Unread: true}, Audit: o.audit()}
		if read {
			u.ShownLine = tenant.ShownLine{Line: instanceLine(uidOf(3, 1), o.headerOf(map[string]string{"Manufacturer": "SECONDCO"}))}
		}
		_, err := o.rej().NarrowSeriesDelete(o.ctx, tenant.SeriesWithdrawal{Series: series.ID, SeriesAudit: o.audit(), Reason: "withdrawn",
			Now: at(200), Undo: []tenant.WithdrawnDelete{u}})
		o.ok("NarrowSeriesDelete", err)
		o.wantFound("withdrawn", `Manufacturer == "ACME"`)
		if read {
			o.wantFound("withdrawn with its line", makerOfSecond, found...)
			o.wantOwing("withdrawn with its line", 0)
			return
		}
		o.wantOwing("withdrawn, its line not read", 1)
		got, err := o.p.SearchOwedDue(o.ctx, tenant.SearchOwed{}, at(200), 10)
		if err != nil || len(got) != 1 || got[0].Lowest != uidOf(3, 1) {
			o.Errorf("the series due is %+v (%v), want it read from the instance shown again", got, err)
		}
	}
}

// testRestoreOwesSearchValues guards a restore that hides the instance a
// series' values were read from, for a delete made after its backup: with
// the next file not read the series owes them, the hidden file's found no
// more; and the delete's undo gives the row back, the debt gone with it.
func testRestoreOwesSearchValues(e *xenv) {
	o := newOwed(e.penv)
	id := e.adoptDelete(500, 0, o.uids[0], "made after the backup", "", false)
	_, err := e.rs.HideDeletes(e.ctx, []tenant.DeleteToHide{{ID: id, SearchUnread: true}})
	e.ok("HideDeletes", err)
	o.wantFound("hidden by the restore", makerOfFirst)
	o.wantOwing("hidden by the restore", 1)
	o.undo(id, 600, tenant.ShownLine{Unread: true})
	o.wantFound("the restore's delete undone", makerOfFirst, o.path)
	o.wantOwing("the restore's delete undone", 0)
}

// testSearchOwedThroughARebuild guards a rebuild that replaces the catalog:
// the values the build read are the series', and no debt of the catalog
// before it is left.
func testSearchOwedThroughARebuild(e *penv, h SearchHooks) {
	o := newOwed(e)
	o.remove(o.uids[0], 500, nil, true)
	o.wantOwing("before the rebuild", 1)
	r := &renv{senv: o.senv}
	if h.Scratch != nil {
		r.scratch = h.Scratch(e.T)
	}
	shadow := r.liveSeries()
	for i := range shadow {
		if shadow[i].series.SeriesUID == uidOf(2, 100) {
			shadow[i].series.Search = o.rowOf(o.uids[1])
		}
	}
	r.createRebuild("rb-1", tenant.RebuildReplace)
	w := r.claimRebuild(at(1000))
	r.build(w, shadow, 2)
	_, err := e.p.ActivateCatalog(e.ctx, w.Fence(), at(1100))
	o.ok("ActivateCatalog", err)
	o.wantOwing("rebuilt", 0)
	o.wantFound("rebuilt", makerOfSecond, o.path)
}
