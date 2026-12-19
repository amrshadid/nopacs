// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ListStudyLinks is the study links' list name, the first field of its
// cursors.
const ListStudyLinks = "tenant-study-links"

// studyLinkColumns are the columns scanStudyLink reads, in its order.
const studyLinkColumns = `id, owner_key, study_id, study_uid, created, expires, revoked, token_sha256, masked, description`

// scanStudyLink reads one row of studyLinkColumns.
func scanStudyLink(r Row) (tenant.StudyLink, error) {
	var l tenant.StudyLink
	var created, expires, revoked DBTime
	var token []byte
	err := r.Scan(&l.ID, &l.OwnerKey, &l.StudyID, &l.StudyUID, &created, &expires, &revoked, &token, &l.Masked, &l.Description)
	l.Created, l.Expires, l.Revoked, l.TokenSHA256 = created.T, expires.T, revoked.T, ToSHA256(token)
	return l, err
}

// studyLinkInTx reads the link where selects (a constant of this file, with
// one parameter) inside a transaction, the row with the lock given, or
// NotFound.
func studyLinkInTx(ctx context.Context, tx SendingTx, where string, arg any, lock string) (tenant.StudyLink, error) {
	var out tenant.StudyLink
	found := false
	// #nosec G202 -- the columns and where are constants of this file; the value is a parameter.
	err := tx.Query(ctx, `SELECT `+studyLinkColumns+` FROM study_links WHERE `+where+lock, []any{arg}, func(r Row) error {
		var err error
		found = true
		out, err = scanStudyLink(r)
		return err
	})
	if err == nil && !found {
		err = tenant.StudyLinkNotFound()
	}
	return out, err
}

// writeStudyLinkEvent writes the event of type t about the link, in the
// transaction of the change it reports.
func writeStudyLinkEvent(ctx context.Context, tx SendingTx, t tenant.EventType, id string, at time.Time) error {
	e, err := tenant.NewStudyLinkEvent(t, id, at)
	if err != nil {
		return err
	}
	return tx.WriteEvents(ctx, e)
}

// CreateStudyLink implements tenant.StudyLinks.
func (k Sending) CreateStudyLink(ctx context.Context, l tenant.NewStudyLink, now time.Time, audit master.AuditEntry) (tenant.StudyLink, error) {
	if err := tenant.ValidateNewStudyLink(l, now); err != nil {
		return tenant.StudyLink{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.StudyLink{}, err
	}
	out := tenant.StudyLink{ID: l.ID, OwnerKey: l.OwnerKey, StudyID: l.StudyID, StudyUID: l.StudyUID, Created: now.UTC(), Expires: l.Expires.UTC(),
		TokenSHA256: l.TokenSHA256, Masked: l.Masked, Description: l.Description}
	err := k.Host.Write(ctx, "the study link cannot be stored", func(tx SendingTx) error {
		if err := tx.LockOwner(ctx, "study-links", l.OwnerKey); err != nil {
			return err
		}
		taken, err := exists(ctx, tx, `SELECT 1 FROM study_links WHERE id = ? OR token_sha256 = ?`, l.ID, l.TokenSHA256[:])
		if err != nil {
			return err
		}
		if taken {
			return tenant.StudyLinkTaken()
		}
		if l.MaxPerOwner > 0 {
			var open int64
			if _, err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM study_links WHERE owner_key = ? AND revoked IS NULL AND expires > ?`,
				[]any{l.OwnerKey, k.D.Time(now.UTC())}, &open); err != nil {
				return err
			}
			if open >= l.MaxPerOwner {
				return tenant.Precondition(tenant.StudyLinksPerOwnerReason(l.MaxPerOwner))
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO study_links (`+studyLinkColumns+`) VALUES (?, ?, ?, ?, ?, ?, NULL, ?, ?, ?)`,
			out.ID, out.OwnerKey, out.StudyID, out.StudyUID, k.D.Time(out.Created), k.D.Time(out.Expires), out.TokenSHA256[:], k.D.Bool(out.Masked),
			out.Description); err != nil {
			return err
		}
		if err := writeStudyLinkEvent(ctx, tx, tenant.EventStudyLinkMade, out.ID, out.Created); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, nil)
	})
	if err != nil {
		return tenant.StudyLink{}, err
	}
	return out, nil
}

// StudyLink implements tenant.StudyLinks.
func (k Sending) StudyLink(ctx context.Context, id string) (tenant.StudyLink, error) {
	if err := tenant.ValidateStudyLinkID(id); err != nil {
		return tenant.StudyLink{}, err
	}
	var out tenant.StudyLink
	err := k.Host.Read(ctx, "the study link cannot be read", func(tx SendingTx) error {
		var err error
		out, err = studyLinkInTx(ctx, tx, `id = ?`, id, "")
		return err
	})
	return out, err
}

// StudyLinkByToken implements tenant.StudyLinks.
func (k Sending) StudyLinkByToken(ctx context.Context, token tenant.SHA256) (tenant.StudyLink, error) {
	if token.IsZero() {
		return tenant.StudyLink{}, tenant.StudyLinkNotFound()
	}
	var out tenant.StudyLink
	err := k.Host.Read(ctx, "the study link cannot be read", func(tx SendingTx) error {
		var err error
		out, err = studyLinkInTx(ctx, tx, `token_sha256 = ?`, token[:], "")
		return err
	})
	return out, err
}

// ListStudyLinks implements tenant.StudyLinks: newest first by creation
// time, then by id, resumed by a keyset condition on both.
func (k Sending) ListStudyLinks(ctx context.Context, f tenant.StudyLinkFilter, page master.Page) ([]tenant.StudyLink, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	if err := tenant.ValidateStudyLinkFilter(f); err != nil {
		return nil, "", err
	}
	// The cursor is bound to the filter, not to the time expiry is judged
	// at, which moves between pages.
	binding := k.Host.Binding("owner="+f.OwnerKey, "study="+f.StudyID, "ended="+strconv.FormatBool(f.IncludeEnded))
	where, args := `1 = 1`, []any{}
	if page.Cursor != "" {
		fields, err := DecodeCursor(page.Cursor, ListStudyLinks, binding, 2)
		if err != nil {
			return nil, "", err
		}
		micros, err := DecodeCursorInt(fields[0])
		if err != nil {
			return nil, "", err
		}
		at := k.D.Time(time.UnixMicro(micros).UTC())
		where += ` AND (created < ? OR (created = ? AND id < ?))`
		args = append(args, at, at, fields[1])
	}
	if f.OwnerKey != "" {
		where += ` AND owner_key = ?`
		args = append(args, f.OwnerKey)
	}
	if f.StudyID != "" {
		where += ` AND study_id = ?`
		args = append(args, f.StudyID)
	}
	if !f.IncludeEnded {
		where += ` AND revoked IS NULL AND expires > ?`
		args = append(args, k.D.Time(f.Now.UTC()))
	}
	args = append(args, page.Limit+1)
	var out []tenant.StudyLink
	err := k.Host.Read(ctx, "the study links cannot be listed", func(tx SendingTx) error {
		out = nil
		// #nosec G202 -- the columns and where are constants of this file; values are parameters.
		return tx.Query(ctx, `SELECT `+studyLinkColumns+` FROM study_links WHERE `+where+` ORDER BY created DESC, id DESC LIMIT ?`, args, func(r Row) error {
			l, err := scanStudyLink(r)
			out = append(out, l)
			return err
		})
	})
	if err != nil {
		return nil, "", err
	}
	out, last, more := Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, EncodeCursor(ListStudyLinks, binding, strconv.FormatInt(last.Created.UnixMicro(), 10), last.ID), nil
}

// RevokeStudyLink implements tenant.StudyLinks: the row is read locked and
// revoked in one transaction.
func (k Sending) RevokeStudyLink(ctx context.Context, id string, now time.Time, audit master.AuditEntry) (tenant.StudyLink, error) {
	if err := tenant.ValidateStudyLinkID(id); err != nil {
		return tenant.StudyLink{}, err
	}
	if err := master.ValidateTime("revocation time", now); err != nil {
		return tenant.StudyLink{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.StudyLink{}, err
	}
	var out tenant.StudyLink
	err := k.Host.Write(ctx, "the study link cannot be revoked", func(tx SendingTx) error {
		var err error
		if out, err = studyLinkInTx(ctx, tx, `id = ?`, id, k.D.Lock); err != nil {
			return err
		}
		if !out.Revoked.IsZero() {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE study_links SET revoked = ? WHERE id = ?`, k.D.Time(now.UTC()), id); err != nil {
			return err
		}
		out.Revoked = now.UTC()
		if err := writeStudyLinkEvent(ctx, tx, tenant.EventStudyLinkRevoked, id, out.Revoked); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, nil)
	})
	if err != nil {
		return tenant.StudyLink{}, err
	}
	return out, nil
}

// checkStudyLinkSweep returns an Invalid error unless limit is 1 to
// MaxStudyLinkSweep.
func checkStudyLinkSweep(limit int) error {
	if limit < 1 || limit > tenant.MaxStudyLinkSweep {
		return fault.New(fault.Invalid, "a pass over the study links takes 1 to "+strconv.Itoa(tenant.MaxStudyLinkSweep))
	}
	return nil
}

// studyLinksExpiredUntold selects the links that expired and were not told.
const studyLinksExpiredUntold = `SELECT id FROM study_links WHERE expires <= ? AND revoked IS NULL AND expiry_noted = ? ORDER BY expires, id LIMIT ?`

// EndExpiredStudyLinks implements tenant.StudyLinks. The look comes first,
// in a read: the loop that calls this asks every few seconds, and a write
// that finds nothing would take the tenant's write lock each time.
func (k Sending) EndExpiredStudyLinks(ctx context.Context, now time.Time, limit int) (int, error) {
	if err := master.ValidateTime("time study links expire at", now); err != nil {
		return 0, err
	}
	if err := checkStudyLinkSweep(limit); err != nil {
		return 0, err
	}
	var due []any
	look := func(tx SendingTx) error {
		due = nil
		return tx.Query(ctx, studyLinksExpiredUntold, []any{k.D.Time(now.UTC()), k.D.Bool(false), limit}, func(r Row) error {
			var id string
			err := r.Scan(&id)
			due = append(due, id)
			return err
		})
	}
	if err := k.Host.Read(ctx, "the expired study links cannot be looked for", look); err != nil || len(due) == 0 {
		return 0, err
	}
	err := k.Host.Write(ctx, "the expired study links cannot be told", func(tx SendingTx) error {
		if err := look(tx); err != nil || len(due) == 0 {
			return err
		}
		// #nosec G202 -- the statement is a constant and marks only placeholders; values are parameters.
		if _, err := tx.Exec(ctx, `UPDATE study_links SET expiry_noted = ? WHERE id IN (`+marks(len(due))+`)`,
			append([]any{k.D.Bool(true)}, due...)...); err != nil {
			return err
		}
		events := make([]tenant.EventRecord, len(due))
		for i, id := range due {
			e, err := tenant.NewStudyLinkEvent(tenant.EventStudyLinkExpired, id.(string), now.UTC())
			if err != nil {
				return err
			}
			events[i] = e
		}
		return tx.WriteEvents(ctx, events...)
	})
	if err != nil {
		return 0, err
	}
	return len(due), nil
}

// DeleteStudyLinksEndedBefore implements tenant.StudyLinks.
func (k Sending) DeleteStudyLinksEndedBefore(ctx context.Context, before time.Time, limit int) (int, error) {
	if err := master.ValidateTime("time study links ended before", before); err != nil {
		return 0, err
	}
	if err := checkStudyLinkSweep(limit); err != nil {
		return 0, err
	}
	var n int64
	err := k.Host.Write(ctx, "the ended study links cannot be removed", func(tx SendingTx) error {
		t := k.D.Time(before.UTC())
		var err error
		n, err = tx.Exec(ctx, `DELETE FROM study_links WHERE id IN (SELECT id FROM study_links
			WHERE (expires < ? AND (expiry_noted = ? OR revoked IS NOT NULL)) OR (revoked IS NOT NULL AND revoked < ?) ORDER BY id LIMIT ?)`,
			t, k.D.Bool(true), t, limit)
		return err
	})
	if err != nil {
		return 0, err
	}
	return int(n), nil
}
