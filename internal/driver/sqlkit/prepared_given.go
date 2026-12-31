// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strconv"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// GiveStudyLabels implements tenant.Prepared. The waiting records are read
// before the catalog, as a create reads them: a commit that fills one between
// the two reads is met in one of them.
func (k Sending) GiveStudyLabels(ctx context.Context, s tenant.NewPreparedStudy, remapped bool, minted tenant.MintedUID, audit master.AuditEntry, guard tenant.Guard) error {
	if err := s.Validate(); err != nil {
		return err
	}
	audit = audit.WithDetails(tenant.DetailPreparedSource, string(s.Source), tenant.DetailPreparedUIDGiven, strconv.FormatBool(s.UIDGiven))
	if err := audit.Validate(); err != nil {
		return err
	}
	return k.Host.Write(ctx, "the labels given with the files cannot be stored", func(tx SendingTx) error {
		if err := lockPrepared(ctx, tx); err != nil {
			return err
		}
		remappedKey, asReceivedKey := s.UID.JoinKeys()
		waiting, err := preparedStudies(ctx, tx, `state = 'waiting' AND join_key = ? AND join_key_as_received = ?`+k.D.Lock, remappedKey, asReceivedKey)
		if err != nil {
			return err
		}
		if len(waiting) > 0 {
			// At most one study waits for a UID.
			w := waiting[0]
			if err := tenant.JudgeGivenLabels(s, w.PatientLabel, w.Label, "prepared"); err != nil {
				return err
			}
			return k.keepPreparedStudy(ctx, tx, w, s, audit, guard)
		}
		if s.Label != "" {
			// The labels in the case given: in another case they clash, which the
			// create below says.
			made, err := preparedStudies(ctx, tx, `state = 'waiting' AND folded <> '' AND patient_folded = ? AND folded = ?`+k.D.Lock,
				label.Fold(s.PatientLabel), label.Fold(s.Label))
			if err != nil {
				return err
			}
			for _, m := range made {
				if m.UIDGiven || m.PatientLabel != s.PatientLabel || m.Label != s.Label {
					continue
				}
				entry := audit
				entry.Object = m.ID
				bound, err := k.bindPreparedStudyInTx(ctx, tx, m, s.UID, minted, s.Now, entry, guard)
				if err != nil {
					return err
				}
				return k.extendPreparedStudy(ctx, tx, bound, s)
			}
		}
		archivedAs, asReceived := s.UID.ArchivedForms()
		if !remapped {
			archivedAs = asReceived
		}
		var patient, study string
		archived, err := tx.QueryRow(ctx, `SELECT patient_label, label FROM studies WHERE study_uid = ?`, []any{archivedAs}, &patient, &study)
		if err != nil {
			return err
		}
		if archived {
			return tenant.JudgeGivenLabels(s, patient, study, "archived")
		}
		_, err = k.createPreparedStudyInTx(ctx, tx, s, audit, guard)
		return err
	})
}

// preparedNearEnd reports whether the waiting study w is given the time of the
// new study s: when it has less than half of it left. A request sent again at
// once then changes nothing, and a record about to end is given its time anew.
// A retrieve gives it whenever it is longer, since its files may come only days
// after it was asked for.
func preparedNearEnd(w tenant.PreparedStudy, s tenant.NewPreparedStudy) bool {
	if s.Source == tenant.PreparedByRetrieve {
		return w.Expires.Before(s.Expires)
	}
	return w.Expires.Sub(s.Now) < s.Expires.Sub(s.Now)/2
}

// keepPreparedStudy gives the waiting study w the expiry of s when it nears
// its own, with the audit entry and guard; otherwise it writes nothing.
func (k Sending) keepPreparedStudy(ctx context.Context, tx SendingTx, w tenant.PreparedStudy, s tenant.NewPreparedStudy, audit master.AuditEntry, guard tenant.Guard) error {
	if !preparedNearEnd(w, s) {
		return nil
	}
	if err := k.extendPreparedStudy(ctx, tx, w, s); err != nil {
		return err
	}
	audit.Object = w.ID
	return tx.Audited(ctx, audit.WithDetails(tenant.DetailPreparedSource, string(w.Source), tenant.DetailPreparedUIDGiven, strconv.FormatBool(w.UIDGiven)), guard)
}

// extendPreparedStudy moves the expiry of the waiting study w, and of its
// patient, to that of s when w nears its own, with the event of the change.
func (k Sending) extendPreparedStudy(ctx context.Context, tx SendingTx, w tenant.PreparedStudy, s tenant.NewPreparedStudy) error {
	if !preparedNearEnd(w, s) {
		return nil
	}
	w.Expires, w.Updated = s.Expires.UTC(), tenant.NextUpdated(w.Updated, s.Now)
	if _, err := tx.Exec(ctx, `UPDATE prepared_studies SET expires = ?, updated = ? WHERE id = ?`, k.D.Time(w.Expires), k.D.Time(w.Updated), w.ID); err != nil {
		return err
	}
	if err := k.extendPreparedPatient(ctx, tx, w.PatientID, s.OwnKey, w.Expires, s.Now); err != nil {
		return err
	}
	e, err := tenant.NewPreparedStudyEvent(tenant.EventPreparedChanged, w, "", s.Now)
	return writePreparedEvent(ctx, tx, e, err)
}
