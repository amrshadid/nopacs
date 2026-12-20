// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The catalog's stable ids (tenant.CatalogIDReads), and what a commit
// checks of them, as SQL both drivers run.

// ResolveCatalogID implements tenant.CatalogIDReads: the row of the id's
// level by its unique ref, or, for a patient's id no row holds, the merges
// that absorbed it, followed to the row that holds the data now.
func (c CatalogReader[T]) ResolveCatalogID(ctx context.Context, id string) (tenant.CatalogRef, error) {
	level, ok := tenant.CatalogIDLevel(id)
	if !ok {
		return tenant.CatalogRef{}, tenant.ValidateCatalogID("", id)
	}
	ref, err := c.refOf(ctx, level, id)
	if fault.KindOf(err) != fault.NotFound || level != "patient" {
		return ref, err
	}
	// A patient's id no row holds: a merge may have absorbed it. Each step
	// reads merged_refs by its key; the chain ends at a row the catalog
	// holds, or at nothing (that row was deleted since), which answers the
	// bare not found.
	at, correction := id, ""
	for range tenant.MaxMergeSteps {
		var into, by string
		found, merr := c.one(ctx, c.SQL.mergedRef(at), &into, &by)
		if merr != nil {
			return tenant.CatalogRef{}, merr
		}
		if !found {
			break
		}
		at, correction = into, by
		if _, rerr := c.refOf(ctx, level, at); rerr == nil {
			return tenant.CatalogRef{}, tenant.MergedError(at, correction)
		} else if fault.KindOf(rerr) != fault.NotFound {
			return tenant.CatalogRef{}, rerr
		}
	}
	return tenant.CatalogRef{}, err
}

// one reads at most one row of q into dst, reporting whether there was one.
func (c CatalogReader[T]) one(ctx context.Context, q CatalogRead, dst ...any) (bool, error) {
	found := false
	err := c.Run.Rows(ctx, "the catalog's ids cannot be read", q, func(row Row) error {
		found = true
		return row.Scan(dst...)
	})
	return found, err
}

// refOf reads the row of level whose ref is id, or NotFound.
func (c CatalogReader[T]) refOf(ctx context.Context, level, id string) (tenant.CatalogRef, error) {
	const none = "the tenant has no row with this id"
	switch level {
	case "patient":
		r, err := one(ctx, c.Run, none, "the patient cannot be read", c.SQL.patientByRef(id), c.scanPatient)
		return tenant.CatalogRef{Level: level, Path: label.Path{Patient: r.s.Label}, IDs: tenant.CatalogIDs{Patient: r.s.ID}}, err
	case "study":
		r, err := one(ctx, c.Run, none, "the study cannot be read", c.SQL.studyByRef(id), c.scanStudy)
		return tenant.CatalogRef{Level: level, Path: label.Path{Patient: r.s.PatientLabel, Study: r.s.Label},
			IDs: tenant.CatalogIDs{Patient: r.s.PatientID, Study: r.s.ID}}, err
	}
	r, err := one(ctx, c.Run, none, "the series cannot be read", c.SQL.seriesByRef(id), c.scanSeries)
	return tenant.CatalogRef{Level: level, Path: label.Path{Patient: r.s.PatientLabel, Study: r.s.StudyLabel, Series: r.s.Label},
		IDs: tenant.CatalogIDs{Patient: r.s.PatientID, Study: r.s.StudyID, Series: r.s.ID}}, err
}

// CheckCommitIDs refuses a commit whose ids are not those of the rows it
// met (tenant.SeriesCommit.IDs): the ids of the patient, the study and the
// series of the integer keys given, read by their primary keys. A commit with
// no ids checks none.
func CheckCommitIDs(ctx context.Context, tx SendingTx, c tenant.SeriesCommit, patientID, studyID, seriesID int64) error {
	if c.IDs.IsZero() {
		return nil
	}
	for _, x := range []struct {
		q    string
		id   int64
		want string
	}{
		{`SELECT ref FROM patients WHERE id = ?`, patientID, c.IDs.Patient},
		{`SELECT ref FROM studies WHERE id = ?`, studyID, c.IDs.Study},
		{`SELECT ref FROM series WHERE id = ?`, seriesID, c.IDs.Series},
	} {
		var held string
		if _, err := tx.QueryRow(ctx, x.q, []any{x.id}, &held); err != nil {
			return err
		}
		if held != x.want {
			return tenant.CatalogIDsMovedError()
		}
	}
	return nil
}

// FillEventIDs gives an event the ids of the rows it names, and whether its
// receiver de-identifies (the receivers' key), read in tx, the
// transaction that writes it (tenant.FillEventIDs), from the catalog in use
// alone: a row by the unique index of labels of its table, a reception's
// study by its study's UID (the receptions' key, then the studies'
// unique study_uid).
func FillEventIDs(ctx context.Context, tx SendingTx, e tenant.EventRecord) (tenant.EventRecord, error) {
	if !tenant.NamesCatalogRows(e.Type()) && !tenant.TellsReceiverProfile(e.Type()) {
		return e, nil
	}
	return tenant.FillEventIDs(e, eventRows{ctx: ctx, tx: tx})
}

// eventRows is tenant.RowLookup in a transaction.
type eventRows struct {
	ctx context.Context
	tx  SendingTx
}

// Live implements tenant.RowLookup.
func (r eventRows) Live(p label.Path) (tenant.CatalogIDs, bool, error) {
	var ids tenant.CatalogIDs
	fs, fe, fc := label.Fold(p.Patient), label.Fold(p.Study), label.Fold(p.Series)
	switch {
	case p.Series != "":
		found, err := r.tx.QueryRow(r.ctx, `SELECT patient_ref, study_ref, ref FROM series WHERE patient_folded = ? AND study_folded = ?
			AND folded = ? AND patient_label = ? AND study_label = ? AND label = ?`, []any{fs, fe, fc, p.Patient, p.Study, p.Series},
			&ids.Patient, &ids.Study, &ids.Series)
		return ids, found, err
	case p.Study != "":
		found, err := r.tx.QueryRow(r.ctx, `SELECT patient_ref, ref FROM studies WHERE patient_folded = ? AND folded = ? AND patient_label = ?
			AND label = ?`, []any{fs, fe, p.Patient, p.Study}, &ids.Patient, &ids.Study)
		return ids, found, err
	}
	found, err := r.tx.QueryRow(r.ctx, `SELECT ref FROM patients WHERE folded = ? AND label = ?`, []any{fs, p.Patient}, &ids.Patient)
	return ids, found, err
}

// OfReception implements tenant.RowLookup.
func (r eventRows) OfReception(id string) (tenant.CatalogIDs, bool, error) {
	var ids tenant.CatalogIDs
	found, err := r.tx.QueryRow(r.ctx, `SELECT s.patient_ref, s.ref FROM receptions AS r JOIN studies AS s ON s.study_uid = r.study_uid
		WHERE r.id = ?`, []any{id}, &ids.Patient, &ids.Study)
	return ids, found, err
}

// Deidentifies implements tenant.RowLookup.
func (r eventRows) Deidentifies(receiver string) (bool, error) {
	var config string
	found, err := r.tx.QueryRow(r.ctx, ingestReceiverSQL, []any{receiver}, &config)
	if err != nil || !found {
		return false, err
	}
	var c dimseConfig
	if err := FromJSON(config, &c); err != nil {
		return false, err
	}
	return c.DeidProfile != "", nil
}

// CommitRefs returns the refs the rows a commit makes take: its ids, or
// new ones for a commit that gives none.
func CommitRefs(c tenant.SeriesCommit) tenant.CatalogIDs { return c.IDs.Fill() }
