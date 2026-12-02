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
// level by its unique ref, or, for a subject's id no row holds, the merges
// that absorbed it, followed to the row that holds the data now.
func (c CatalogReader[T]) ResolveCatalogID(ctx context.Context, id string) (tenant.CatalogRef, error) {
	level, ok := tenant.CatalogIDLevel(id)
	if !ok {
		return tenant.CatalogRef{}, tenant.ValidateCatalogID("", id)
	}
	ref, err := c.refOf(ctx, level, id)
	if fault.KindOf(err) != fault.NotFound || level != "subject" {
		return ref, err
	}
	// A subject's id no row holds: a merge may have absorbed it. Each step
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
	case "subject":
		r, err := one(ctx, c.Run, none, "the subject cannot be read", c.SQL.subjectByRef(id), c.scanSubject)
		return tenant.CatalogRef{Level: level, Path: label.Path{Subject: r.s.Label}, IDs: tenant.CatalogIDs{Subject: r.s.ID}}, err
	case "session":
		r, err := one(ctx, c.Run, none, "the session cannot be read", c.SQL.sessionByRef(id), c.scanSession)
		return tenant.CatalogRef{Level: level, Path: label.Path{Subject: r.s.SubjectLabel, Session: r.s.Label},
			IDs: tenant.CatalogIDs{Subject: r.s.SubjectID, Session: r.s.ID}}, err
	}
	r, err := one(ctx, c.Run, none, "the scan cannot be read", c.SQL.scanByRef(id), c.scanScan)
	return tenant.CatalogRef{Level: level, Path: label.Path{Subject: r.s.SubjectLabel, Session: r.s.SessionLabel, Scan: r.s.Label},
		IDs: tenant.CatalogIDs{Subject: r.s.SubjectID, Session: r.s.SessionID, Scan: r.s.ID}}, err
}

// CheckCommitIDs refuses a commit whose ids are not those of the rows it
// met (tenant.ScanCommit.IDs): the ids of the subject, the session and the
// scan of the integer keys given, read by their primary keys. A commit with
// no ids checks none.
func CheckCommitIDs(ctx context.Context, tx SendingTx, c tenant.ScanCommit, subjectID, sessionID, scanID int64) error {
	if c.IDs.IsZero() {
		return nil
	}
	for _, x := range []struct {
		q    string
		id   int64
		want string
	}{
		{`SELECT ref FROM subjects WHERE id = ?`, subjectID, c.IDs.Subject},
		{`SELECT ref FROM sessions WHERE id = ?`, sessionID, c.IDs.Session},
		{`SELECT ref FROM scans WHERE id = ?`, scanID, c.IDs.Scan},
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

// FillEventIDs gives an event the ids of the rows it names, read in tx, the
// transaction that writes it (tenant.FillEventIDs), from the catalog in use
// alone: a row by the unique index of labels of its table, a reception's
// session by its study's UID (the receptions' key, then the sessions'
// unique study_uid).
func FillEventIDs(ctx context.Context, tx SendingTx, e tenant.EventRecord) (tenant.EventRecord, error) {
	if !tenant.NamesCatalogRows(e.Type()) {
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
	fs, fe, fc := label.Fold(p.Subject), label.Fold(p.Session), label.Fold(p.Scan)
	switch {
	case p.Scan != "":
		found, err := r.tx.QueryRow(r.ctx, `SELECT subject_ref, session_ref, ref FROM scans WHERE subject_folded = ? AND session_folded = ?
			AND folded = ? AND subject_label = ? AND session_label = ? AND label = ?`, []any{fs, fe, fc, p.Subject, p.Session, p.Scan},
			&ids.Subject, &ids.Session, &ids.Scan)
		return ids, found, err
	case p.Session != "":
		found, err := r.tx.QueryRow(r.ctx, `SELECT subject_ref, ref FROM sessions WHERE subject_folded = ? AND folded = ? AND subject_label = ?
			AND label = ?`, []any{fs, fe, p.Subject, p.Session}, &ids.Subject, &ids.Session)
		return ids, found, err
	}
	found, err := r.tx.QueryRow(r.ctx, `SELECT ref FROM subjects WHERE folded = ? AND label = ?`, []any{fs, p.Subject}, &ids.Subject)
	return ids, found, err
}

// OfReception implements tenant.RowLookup.
func (r eventRows) OfReception(id string) (tenant.CatalogIDs, bool, error) {
	var ids tenant.CatalogIDs
	found, err := r.tx.QueryRow(r.ctx, `SELECT s.subject_ref, s.ref FROM receptions AS r JOIN sessions AS s ON s.study_uid = r.study_uid
		WHERE r.id = ?`, []any{id}, &ids.Subject, &ids.Session)
	return ids, found, err
}

// CommitRefs returns the refs the rows a commit makes take: its ids, or
// new ones for a commit that gives none.
func CommitRefs(c tenant.ScanCommit) tenant.CatalogIDs { return c.IDs.Fill() }
