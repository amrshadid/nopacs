// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"fmt"
	stdmaps "maps"
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// instanceJS returns the DICOM JSON (PS3.18 Annex F) of an instance's data
// set holding its SOP Class UID, its Instance Number and its Image Type, as
// a line of the series' metadata file keeps it.
func instanceJS(class string, number int, imageType ...string) []byte {
	quoted := make([]string, len(imageType))
	for i, v := range imageType {
		quoted[i] = strconv.Quote(v)
	}
	return []byte(`{"00080008":{"vr":"CS","Value":[` + strings.Join(quoted, ",") + `]},"00080016":{"vr":"UI","Value":["` + class +
		`"]},"00200013":{"vr":"IS","Value":[` + strconv.Itoa(number) + `]}}`)
}

// instanceLine returns an instance's line of the series' metadata file, as
// JSON, keeping the data set js, or none ("dataset_omitted") when js is nil.
func instanceLine(uid string, js []byte) []byte {
	if js == nil {
		return []byte(`{"sop_instance_uid":"` + uid + `","dataset":null,"dataset_omitted":true}`)
	}
	return []byte(`{"sop_instance_uid":"` + uid + `","dataset":` + string(js) + `}`)
}

// The SOP Classes the instance tests' files are of (PS3.4 B.5).
const (
	mrImage = "1.2.840.10008.5.1.4.1.1.4"
	ctImage = "1.2.840.10008.5.1.4.1.1.2"
)

// archivedInstances is the data set setupTwo's first series' instances are
// archived with, by their place in it: two with values that differ in
// Instance Number and Image Type, and a third whose line keeps no data set.
var archivedInstances = [][]byte{
	instanceJS(mrImage, 3, "ORIGINAL", "PRIMARY", "M", "ND"),
	instanceJS(mrImage, 1, "DERIVED", "SECONDARY", "LOCALIZER"),
	nil,
}

// setInstanceRows makes archive commit each instance of setupTwo's first
// series with the row archivedInstances gives it, and every other instance
// with the catalog's columns only.
func (e *cenv) setInstanceRows() {
	e.instanceRows = func(studyUID, series, i int) search.InstanceRow {
		if studyUID != 1 || series != 0 || i >= len(archivedInstances) {
			return search.InstanceRow{}
		}
		return search.ExtractInstanceJSON(archivedInstances[i])
	}
}

// text returns a column's value as text: an integer or a float as the
// shortest decimal, "-" for NULL.
func text(v any) string {
	switch x := v.(type) {
	case nil:
		return "-"
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case []byte:
		return string(x)
	case string:
		return x
	}
	return fmt.Sprint(v)
}

// instanceRowsIn reads the instance search rows of the tables of prefix ("",
// or search.HiddenPrefix for those a delete hid): by SOP Instance UID, the
// row's SOP Class UID, Instance Number and Image Type's values in their
// places, each with its folded form, as "class number value/folded\...".
func (e *penv) instanceRowsIn(h SearchHooks, prefix string) map[string]string {
	e.Helper()
	ids := map[string]string{}
	out := map[string]string{}
	for _, r := range h.Select(e.T, e.p, `SELECT `+search.InstanceKey+`, sop_instance_uid, sop_class_uid, instance_number FROM `+prefix+search.InstanceTable) {
		ids[text(r[0])] = text(r[1])
		out[text(r[1])] = text(r[2]) + " " + text(r[3])
	}
	type part struct {
		place        int
		text, folded string
	}
	values := map[string][]part{}
	for _, r := range h.Select(e.T, e.p, `SELECT `+search.InstanceKey+`, place, image_type, image_type_folded FROM `+prefix+search.InstanceTable+`_image_type`) {
		uid, ok := ids[text(r[0])]
		if !ok {
			e.Errorf("a row of %simage_type names the instance row %s, which %s does not hold", prefix, text(r[0]), prefix+search.InstanceTable)
			continue
		}
		place, _ := strconv.Atoi(text(r[1]))
		values[uid] = append(values[uid], part{place, text(r[2]), text(r[3])})
	}
	for uid, ps := range values {
		slices.SortFunc(ps, func(a, b part) int { return a.place - b.place })
		var vs []string
		for _, p := range ps {
			vs = append(vs, p.text+"/"+p.folded)
		}
		out[uid] += " " + strings.Join(vs, `\`)
	}
	return out
}

// wantInstanceRows fails the test unless the rows of prefix's tables are
// exactly want.
func (e *penv) wantInstanceRows(h SearchHooks, when, prefix string, want map[string]string) {
	e.Helper()
	got := e.instanceRowsIn(h, prefix)
	if stdmaps.Equal(got, want) {
		return
	}
	uids := map[string]bool{}
	for k := range got {
		uids[k] = true
	}
	for k := range want {
		uids[k] = true
	}
	for _, uid := range slices.Sorted(stdmaps.Keys(uids)) {
		if got[uid] != want[uid] {
			e.Errorf("%s: the %sinstance row of %s is %q, want %q", when, prefix, uid, got[uid], want[uid])
		}
	}
}

// archivedRows returns the rows setupTwo leaves with setInstanceRows: its
// first series' instances with their values (the third with the catalog's
// columns only), every other instance with the catalog's columns only.
func archivedRows(a, b archived) map[string]string {
	out := map[string]string{}
	for _, f := range append(slices.Clone(a.files), b.files...) {
		out[f.SOPInstanceUID] = "- -"
	}
	out[a.files[0].SOPInstanceUID] = mrImage + ` 3 ORIGINAL/original\PRIMARY/primary\M/m\ND/nd`
	out[a.files[1].SOPInstanceUID] = mrImage + ` 1 DERIVED/derived\SECONDARY/secondary\LOCALIZER/localizer`
	return out
}

// testInstanceRowsOfAnArchive guards the instance rows an archive writes:
// one per instance, holding the values of its own line, which differ from
// instance to instance of a series (Instance Number, Image Type with its
// values in their places and folded); an instance whose line keeps no data
// set has the catalog's columns only; the view gives each row its series,
// study and patient and the catalog's size and archive time. A row an
// instance holds before its archive, which no path leaves, is taken over
// whole: none of its values stays beside those of the instance's line.
func testInstanceRowsOfAnArchive(e *penv, h SearchHooks) {
	c := cenvOf(e)
	c.setInstanceRows()
	const orphan = "2.25.3.1"
	h.Exec(e.T, e.p, `INSERT INTO `+search.InstanceTable+` (series_id, sop_instance_uid, instance_number) VALUES (999, ?, 42)`, orphan)
	h.Exec(e.T, e.p, `INSERT INTO `+search.InstanceTable+`_image_type (`+search.InstanceKey+`, place, name_group, image_type, image_type_folded)
		SELECT `+search.InstanceKey+`, 7, 0, 'STALE', 'stale' FROM `+search.InstanceTable+` WHERE sop_instance_uid = ?`, orphan)
	a, b := c.setupTwo()
	if a.files[0].SOPInstanceUID != orphan {
		e.Fatalf("the first instance archived is %s, the row made before is %s's", a.files[0].SOPInstanceUID, orphan)
	}
	e.wantInstanceRows(h, "archived", "", archivedRows(a, b))
	rows := h.Select(e.T, e.p, `SELECT count(*) FROM `+search.InstanceView+` AS v JOIN series AS s ON s.id = v.parent_series_id
		JOIN studies AS se ON se.id = v.parent_study_id AND se.id = s.study_id JOIN patients AS p ON p.id = v.parent_patient_id AND p.id = se.patient_id
		WHERE v.size IS NOT NULL AND v.archived IS NOT NULL`)
	if n := text(rows[0][0]); n != "8" {
		e.Errorf("%s gives %s of the 8 instances their series, study, patient, size and archive time", search.InstanceView, n)
	}
}

// testInstanceRowsFollowDeletes guards the instance rows through deletes: a
// delete of one instance moves its row and values to the hidden tables, and
// its undo puts them back under the same id; a delete of a series does the
// same for each of its instances; a purge leaves no row of the instances it
// removed, hidden or not.
func testInstanceRowsFollowDeletes(e *penv, h SearchHooks) {
	c := cenvOf(e)
	c.setInstanceRows()
	a, b := c.setupTwo()
	all := archivedRows(a, b)
	idOf := func(uid string) string {
		e.Helper()
		rows := h.Select(e.T, e.p, `SELECT `+search.InstanceKey+` FROM `+search.InstanceTable+` WHERE sop_instance_uid = ?`, uid)
		if len(rows) != 1 {
			e.Fatalf("%d instance rows of %s, want one", len(rows), uid)
		}
		return text(rows[0][0])
	}
	without := func(uids ...string) (live, hidden map[string]string) {
		live, hidden = stdmaps.Clone(all), map[string]string{}
		for _, u := range uids {
			hidden[u] = all[u]
			delete(live, u)
		}
		return live, hidden
	}
	seriesUID := uidOf(2, 100)
	gone := a.files[1].SOPInstanceUID
	id := idOf(gone)
	d := c.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: "ser-" + seriesUID, Instance: gone}, 500)
	c.commit(d.ID, 510, nil)
	live, hidden := without(gone)
	e.wantInstanceRows(h, "an instance deleted", "", live)
	e.wantInstanceRows(h, "an instance deleted", search.HiddenPrefix, hidden)
	_, err := e.p.UndoCorrection(e.ctx, d.ID, "the wrong instance", at(520), e.audit(), nil)
	e.ok("UndoCorrection", err)
	e.wantInstanceRows(h, "the instance delete undone", "", all)
	e.wantInstanceRows(h, "the instance delete undone", search.HiddenPrefix, map[string]string{})
	if again := idOf(gone); again != id {
		e.Errorf("the undo gave the instance row the id %s, want its own %s", again, id)
	}
	d = c.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: "ser-" + seriesUID}, 600)
	c.commit(d.ID, 610, nil)
	live, hidden = without(a.files[0].SOPInstanceUID, a.files[1].SOPInstanceUID, a.files[2].SOPInstanceUID)
	e.wantInstanceRows(h, "a series deleted", "", live)
	e.wantInstanceRows(h, "a series deleted", search.HiddenPrefix, hidden)
	_, err = e.p.UndoCorrection(e.ctx, d.ID, "the wrong series", at(620), e.audit(), nil)
	e.ok("UndoCorrection", err)
	e.wantInstanceRows(h, "the series delete undone", "", all)
	d = c.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: "ser-" + seriesUID}, 700)
	c.commit(d.ID, 710, nil)
	c.purgeNow(d.ID, 800)
	live, _ = without(a.files[0].SOPInstanceUID, a.files[1].SOPInstanceUID, a.files[2].SOPInstanceUID)
	e.wantInstanceRows(h, "a series deleted and purged", "", live)
	e.wantInstanceRows(h, "a series deleted and purged", search.HiddenPrefix, map[string]string{})
}

// testInstanceRowsFollowEdits guards the instance rows through an edit: each
// edited instance's row takes the values of its new line, an instance the
// edit did not touch keeps its row, and the undo gives each the row its old
// line gives (the catalog's columns only for a line that kept no data set).
func testInstanceRowsFollowEdits(e *penv, h SearchHooks) {
	c := cenvOf(e)
	c.setInstanceRows()
	a, b := c.setupTwo()
	all := archivedRows(a, b)
	target := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100)}
	targets, err := c.editsOf().EditTargets(e.ctx, target, tenant.MaxEditInstances+1)
	e.ok("EditTargets", err)
	old := map[string][]byte{}
	for i, f := range a.files[:3] {
		old[f.SOPInstanceUID] = archivedInstances[i]
	}
	edits := make([]tenant.EditPrepared, len(targets))
	for i, t := range targets {
		edits[i] = tenant.EditPrepared{UID: t.UID, SeriesUID: t.SeriesUID, OldRevision: t.Revision, OldSHA256: t.SHA256,
			RestoreLine: instanceLine(t.UID, old[t.UID])}
	}
	cor, _, err := e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: c.newID(500), Kind: record.KindEdit, Target: target,
		Confirm: editConfirm(500), Reason: "series named wrongly", Edits: edits, Now: at(500)}, e.audit(), nil)
	e.ok("PrepareCorrection of an edit", err)
	cc := tenant.CorrectionCommit{ID: cor.ID, Now: at(600), Grace: grace, Manifests: map[string]tenant.SHA256{}}
	edited := stdmaps.Clone(all)
	for i, t := range targets {
		js := instanceJS(ctImage, 10+i, "DERIVED", "SECONDARY")
		cc.Edits = append(cc.Edits, tenant.EditWritten{UID: t.UID, SHA256: sum(8000 + i), Size: 900, Line: instanceLine(t.UID, js)})
		cc.Manifests[t.SeriesUID] = sum(9000)
		edited[t.UID] = ctImage + " " + strconv.Itoa(10+i) + ` DERIVED/derived\SECONDARY/secondary`
	}
	_, err = e.p.CommitCorrection(e.ctx, cc)
	e.ok("CommitCorrection of an edit", err)
	e.wantInstanceRows(h, "edited", "", edited)
	ed := c.editsOf()
	_, err = ed.BeginEditUndo(e.ctx, cor.ID, "the values were right", at(700), e.audit(), nil)
	e.ok("BeginEditUndo", err)
	_, err = ed.UndoEdit(e.ctx, tenant.EditUndo{ID: cor.ID, Now: at(710), Manifests: map[string]tenant.SHA256{targets[0].SeriesUID: sum(9710)}})
	e.ok("UndoEdit", err)
	e.wantInstanceRows(h, "the edit undone", "", all)
}

// testInstanceRowsFollowAReplace guards the instance row through a replace:
// the publish gives the instance the row of its new revision's line, and
// every other instance keeps its own.
func testInstanceRowsFollowAReplace(e *penv, h SearchHooks) {
	c := cenvOf(e)
	c.setInstanceRows()
	a, b := c.setupTwo()
	in := a.files[0]
	q := tenant.QuarantinedFile{ID: c.id("q"), Reason: tenant.QuarantineDifferentFile, Receiver: "recv", ReceptionID: a.r.ID,
		Size: 777, SHA256: sum(4242), KeptSHA256: sum(4243), SOPClassUID: in.SOPClassUID, SOPInstanceUID: in.SOPInstanceUID,
		StudyUID: in.StudyUID, SeriesUID: in.SeriesUID, TransferSyntaxUID: in.TransferSyntaxUID, Incoming: "quarantine/q1",
		ContentKept: true, Quarantined: at(400)}
	_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{q}, nil)
	e.ok("HoldFiles", err)
	cor, _, err := e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: c.newID(500), Kind: record.KindReplace, Quarantine: q.ID,
		NewSHA256: sum(5000), NewSize: 780, RestoreLine: []byte(`{"line":1}`), Reason: "corrected re-send", Now: at(500)}, e.audit(), nil)
	e.ok("PrepareCorrection of a replace", err)
	_, err = e.p.CommitCorrection(e.ctx, tenant.CorrectionCommit{ID: cor.ID, Now: at(600), Grace: grace,
		Manifests: map[string]tenant.SHA256{in.SeriesUID: sum(6000)}, Replaced: &tenant.InstanceProvenance{},
		ReplacedSearch: search.ExtractInstanceJSON(instanceJS(mrImage, 99, "DERIVED", "PRIMARY", "REFORMATTED"))})
	e.ok("CommitCorrection of a replace", err)
	want := archivedRows(a, b)
	want[in.SOPInstanceUID] = mrImage + ` 99 DERIVED/derived\PRIMARY/primary\REFORMATTED/reformatted`
	e.wantInstanceRows(h, "replaced", "", want)
}
