// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// receivedInsertColumns are the columns a received file recorded as
// received is written with: those of every schema since the pipeline's,
// so a database not yet migrated to the columns deidentified and
// must_deidentify takes it (a file recorded de-identified, or that must
// be, is written by insertFlaggedReceivedSQL).
const receivedInsertColumns = `reception_id, sop_instance_uid, sha256, series_uid, study_uid, sop_class_uid, transfer_syntax_uid,
	size, incoming, calling_ae, called_ae, remote_addr, association, released, received`

// receivedColumns are the columns a received file is read with.
const receivedColumns = receivedInsertColumns + `, deidentified, must_deidentify, caller_certificate`

// insertFlaggedReceivedSQL writes a received file recorded de-identified,
// or that its source said must be, or whose caller proved a certificate,
// with its two flags and the certificate's digest.
const insertFlaggedReceivedSQL = `INSERT INTO received_files (` + receivedColumns + `)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`

// scanReceived reads one row of receivedColumns.
func scanReceived(row interface{ Scan(...any) error }) (tenant.ReceivedFile, error) {
	var f tenant.ReceivedFile
	var sum []byte
	var received int64
	err := row.Scan(&f.ReceptionID, &f.SOPInstanceUID, &sum, &f.SeriesUID, &f.StudyUID, &f.SOPClassUID, &f.TransferSyntaxUID,
		&f.Size, &f.Incoming, &f.Caller.CallingAETitle, &f.Caller.CalledAETitle, &f.Caller.Address, &f.Association,
		&f.Released, &received, &f.Deidentified, &f.MustDeidentify, &f.Caller.CertificateSHA256)
	f.SHA256, f.Received = sqlkit.ToSHA256(sum), fromMicros(received)
	return f, err
}

// AddReceivedFiles implements tenant.Pipeline.
func (t *Tenant) AddReceivedFiles(ctx context.Context, files []tenant.ReceivedFile, at time.Time, fence *tenant.WorkFence) (int, error) {
	if err := tenant.ValidateReceivedBatch(files, at); err != nil {
		return 0, err
	}
	if fence != nil {
		if err := fence.Validate(); err != nil {
			return 0, err
		}
	}
	if len(files) == 0 && fence == nil {
		return 0, t.open()
	}
	// The files of each reception, in the order the batch first names it.
	var order []string
	byReception := map[string][]tenant.ReceivedFile{}
	for _, f := range files {
		if _, ok := byReception[f.ReceptionID]; !ok {
			order = append(order, f.ReceptionID)
		}
		byReception[f.ReceptionID] = append(byReception[f.ReceptionID], f)
	}
	var inserted int
	err := t.write(ctx, "the received files cannot be recorded", func(tx *sql.Tx, s *tenantStatements) error {
		if fence != nil {
			if err := checkFence(ctx, tx, *fence); err != nil {
				return err
			}
		}
		x := sendingTx{tx: tx}
		if err := sqlkit.CheckImportFences(ctx, x, sqlkit.ReceivedArrivals(files)); err != nil {
			return err
		}
		total := 0
		// The progress events of the receptions whose counts moved, due
		// at most once a period each (sqlkit.ReceptionProgress), last.
		var progress []tenant.EventRecord
		insert, insertAssoc := tx.StmtContext(ctx, s.insertReceived), tx.StmtContext(ctx, s.insertAssociation)
		for _, id := range order {
			var studyUID, titlesText, keysText string
			var truncated bool
			err := tx.StmtContext(ctx, s.receptionForBatch).QueryRowContext(ctx, id).Scan(&studyUID, &titlesText, &truncated, &keysText)
			if errors.Is(err, sql.ErrNoRows) {
				has, err := exists(ctx, tx, `SELECT 1 FROM receptions WHERE id = ?`, id)
				if err != nil {
					return err
				}
				if !has {
					return fault.New(fault.NotFound, "the tenant has no reception with this id")
				}
				return tenant.ReceptionClosed()
			}
			if err != nil {
				return err
			}
			var titles, keys []string
			if err := sqlkit.FromJSON(titlesText, &titles); err != nil {
				return err
			}
			if err := sqlkit.FromJSON(keysText, &keys); err != nil {
				return err
			}
			var nFiles, nBytes, nReleased, nAssoc int64
			for _, f := range byReception[id] {
				if f.StudyUID != studyUID {
					return fault.New(fault.Invalid, "a received file's Study Instance UID is its reception's")
				}
				// Every file a key's request brought records the key, a
				// copy of a file the reception holds included: that key's
				// client was answered stored and follows this reception.
				keys = tenant.AddKeyID(keys, f.Caller.KeyID)
				args := []any{f.ReceptionID, f.SOPInstanceUID, f.SHA256[:], f.SeriesUID, f.StudyUID,
					f.SOPClassUID, f.TransferSyntaxUID, f.Size, f.Incoming, f.Caller.CallingAETitle, f.Caller.CalledAETitle,
					f.Caller.Address, f.Association, boolInt(f.Released), micros(at)}
				var res sql.Result
				if f.Deidentified || f.MustDeidentify || f.Caller.CertificateSHA256 != "" {
					res, err = tx.ExecContext(ctx, insertFlaggedReceivedSQL, append(args, boolInt(f.Deidentified), boolInt(f.MustDeidentify),
						f.Caller.CertificateSHA256)...)
				} else {
					res, err = insert.ExecContext(ctx, args...)
				}
				if err != nil {
					return err
				}
				n, err := res.RowsAffected()
				if err != nil {
					return err
				}
				if n == 0 {
					continue
				}
				nFiles++
				nBytes += f.Size
				if f.Released {
					nReleased++
					if err := orderReleasedFile(ctx, tx, f.ReceptionID, f.SOPInstanceUID, f.SHA256[:]); err != nil {
						return err
					}
				}
				if f.ReleasedStorage != "" || !f.ReleasedProfile.IsZero() {
					if err := keepReleased(ctx, tx, id, f.ReleasedStorage, f.ReleasedProfile); err != nil {
						return err
					}
				}
				if f.Association == "" {
					continue
				}
				res, err = insertAssoc.ExecContext(ctx, id, f.Association)
				if err != nil {
					return err
				}
				if n, err = res.RowsAffected(); err != nil {
					return err
				}
				if n == 1 {
					nAssoc++
					titles, truncated = tenant.AddCallingAETitle(titles, truncated, f.Caller.CallingAETitle)
				}
			}
			newKeys, err := keyIDsText(keys)
			if err != nil {
				return err
			}
			if nFiles == 0 {
				if newKeys != keysText {
					if _, err := tx.ExecContext(ctx, `UPDATE receptions SET key_ids = ? WHERE id = ? AND state = 'receiving'`, newKeys, id); err != nil {
						return err
					}
				}
				continue
			}
			keysText = newKeys
			titlesText, err = sqlkit.JSONText(titles)
			if err != nil {
				return err
			}
			if _, err := tx.StmtContext(ctx, s.addReceived).ExecContext(ctx, nFiles, nBytes, nReleased, nAssoc,
				titlesText, boolInt(truncated), keysText, micros(at), id); err != nil {
				return err
			}
			total += int(nFiles)
			ev, err := sqlkit.ReceptionProgress(ctx, x, sendingDialect, id, at, func() (tenant.Reception, error) { return receptionInTx(ctx, tx, id) })
			if err != nil {
				return err
			}
			progress = append(progress, ev...)
		}
		// Each file an import handed in, with its unit's cursor, in this
		// transaction, in the batch's order: a copy whose received file
		// was there already is still an arrival of its own path
		// (tenant.Importing).
		for _, f := range files {
			if f.Import == nil {
				continue
			}
			if err := (sqlkit.Sending{D: sendingDialect}).RecordImportArrival(ctx, x, *f.Import, f.ReceptionID,
				f.SOPInstanceUID, f.SHA256, at); err != nil {
				return err
			}
		}
		if err := x.WriteEvents(ctx, progress...); err != nil {
			return err
		}
		inserted = total
		return nil
	})
	if err != nil {
		return 0, err
	}
	return inserted, nil
}

// ReceivedFiles implements tenant.Pipeline.
func (t *Tenant) ReceivedFiles(ctx context.Context, receptionID string, page master.Page) ([]tenant.ReceivedFile, string, error) {
	if err := master.ValidateID("reception id", receptionID); err != nil {
		return nil, "", err
	}
	return t.pageReceived(ctx, listReceivedFiles, listReceivedSQL, receptionID, page)
}

// pageReceived pages a reception's received files with query, which takes
// the reception, the (SOP Instance UID, checksum) after which to start, and
// the limit, in the files' primary key order.
func (t *Tenant) pageReceived(ctx context.Context, list, query, receptionID string, page master.Page) ([]tenant.ReceivedFile, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	binding := t.binding(receptionID)
	afterUID, afterSum := "", []byte{}
	if page.Cursor != "" {
		f, err := sqlkit.DecodeCursor(page.Cursor, list, binding, 2)
		if err != nil {
			return nil, "", err
		}
		sum, err := hex.DecodeString(f[1])
		if err != nil {
			return nil, "", fault.New(fault.Invalid, "the page token is not one this list returned with these arguments")
		}
		afterUID, afterSum = f[0], sum
	}
	out, err := readRows(ctx, t, "the received files cannot be listed", query,
		[]any{receptionID, afterUID, afterSum, page.Limit + 1}, scanReceived)
	if err != nil {
		return nil, "", err
	}
	out, last, more := sqlkit.Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, sqlkit.EncodeCursor(list, binding, last.SOPInstanceUID, hex.EncodeToString(last.SHA256[:])), nil
}

// keyIDsText is a reception's key ids as its key_ids column holds them:
// a JSON array, empty as [] rather than null.
func keyIDsText(keys []string) (string, error) {
	if keys == nil {
		keys = []string{}
	}
	return sqlkit.JSONText(keys)
}
