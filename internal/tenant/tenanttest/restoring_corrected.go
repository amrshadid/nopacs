// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"encoding/hex"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// hexSum is sum(n) as a record writes a checksum: 64 lowercase hex digits.
func hexSum(n int) string {
	s := sum(n)
	return hex.EncodeToString(s[:])
}

// adoptAs adopts rec in state at second s on the storage "store", failing
// the test on an error.
func (e *xenv) adoptAs(rec record.Correction, state record.State, s int) {
	e.Helper()
	rec.Format, rec.State, rec.ReasonSHA256 = record.Format, state, record.ReasonDigest("a reason")
	rec.Created = at(s)
	if state.Published() || state == record.StateUndone {
		rec.CommittedAt, rec.PurgeAfter = at(s+1), at(s+1).Add(grace)
	}
	_, err := e.rs.AdoptCorrection(e.ctx, rec, "store", at(s+2))
	e.ok("AdoptCorrection", err)
}

// testAdoptedCorrectionsAreCorrected guards the record of the instances
// ever corrected across a restore (tenant.EverCorrected): a correction
// taken from its record alone may be made abandoned (record.Correction.Alone)
// and its revisions never owned, yet an edit whose record says it was
// published or undone, and a published replace, changed the instances'
// bytes, so each instance they name is recorded; an edit whose record says
// it was only prepared is not. The same holds for a row the backup holds
// prepared that the record says was undone.
func testAdoptedCorrectionsAreCorrected(e *xenv) {
	series := []record.Series{{Patient: "pat-a", Study: "stu-1", Series: "ser-1", StudyUID: uidOf(1, 700), SeriesUID: uidOf(2, 700)}}
	edit := func(s int, uids ...string) record.Correction {
		rec := record.Correction{ID: e.newID(s), Kind: record.KindEdit,
			Level: record.LevelSeries, Series: series}
		for i, u := range uids {
			rec.Edits = append(rec.Edits, record.Replacement{SOPInstanceUID: u, OldRevision: 1, NewRevision: 2,
				OldSHA256: hexSum(100 + i), NewSHA256: hexSum(200 + i), SeriesUID: series[0].SeriesUID})
		}
		return rec
	}
	undone := []string{uidOf(3, 701), uidOf(3, 702)}
	e.adoptAs(edit(10, undone...), record.StateUndone, 10)
	prepared := edit(20, uidOf(3, 703))
	prepared.Edits[0].NewSHA256 = ""
	e.adoptAs(prepared, record.StatePrepared, 20)
	replaced := uidOf(3, 704)
	e.adoptAs(record.Correction{ID: e.newID(30), Kind: record.KindReplace, Series: series, Replace: &record.Replacement{
		SOPInstanceUID: replaced, OldRevision: 1, NewRevision: 2, OldSHA256: hexSum(300), NewSHA256: hexSum(301)}}, record.StateCommitted, 30)
	e.wantCorrected("adopted from records with no row", []string{undone[0], undone[1], uidOf(3, 703), replaced},
		map[string]bool{undone[0]: true, undone[1]: true, replaced: true})

	// A row the backup holds prepared, whose record says it was undone.
	a, b := e.setupTwo()
	seriesList, err := e.p.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 100})
	e.ok("ListSeries", err)
	sc := seriesList.Items[0]
	studyUID := ""
	for _, f := range append(a.files, b.files...) {
		if f.SeriesUID == sc.SeriesUID {
			studyUID = f.StudyUID
		}
	}
	c, targets, err := e.prepareEdit(tenant.CorrectionTarget{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}, 500)
	e.ok("PrepareCorrection of an edit", err)
	rec := record.Correction{ID: c.ID, Kind: record.KindEdit, Level: record.LevelSeries, Series: []record.Series{{Patient: sc.PatientLabel,
		Study: sc.StudyLabel, Series: sc.Label, StudyUID: studyUID, SeriesUID: sc.SeriesUID}}}
	for i, t := range targets {
		rec.Edits = append(rec.Edits, record.Replacement{SOPInstanceUID: t.UID, OldRevision: t.Revision, NewRevision: t.Revision + 1,
			OldSHA256: hex.EncodeToString(t.SHA256[:]), NewSHA256: hexSum(400 + i), SeriesUID: t.SeriesUID})
	}
	e.wantCorrected("an edit prepared", targetUIDs(targets), nil)
	e.adoptAs(rec, record.StateUndone, 510)
	want := map[string]bool{}
	for _, u := range targetUIDs(targets) {
		want[u] = true
	}
	e.wantCorrected("a prepared row whose record says undone", targetUIDs(targets), want)
}
