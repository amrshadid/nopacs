// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"net/netip"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The Modality Performed Procedure Steps a tenant's DIMSE receivers take
// (tenant.MPPSRecords, PS3.4 Annex F), as SQL both drivers run: a row of
// mpps per MPPS, a row of mpps_studies per study it names and a row of
// mpps_instances per instance, all by the UIDs the receiver archives under.
// Whether an MPPS's instances are accounted for is read from the catalog
// and the quarantine themselves, so nothing is told of an arrival.

// mppsInsertBatch is how many instance rows one INSERT writes.
const mppsInsertBatch = 200

// mppsColumns are the columns scanMPPS reads, in its order.
const mppsColumns = `id, uid, receiver, calling_ae, address, status, modality, reason_code, step_id, instances, series, created,
	updated, ended_at, completed, remove_at`

// scanMPPS reads an MPPS's row of mppsColumns.
func scanMPPS(r Row) (tenant.MPPSRecord, error) {
	var m tenant.MPPSRecord
	var status string
	var created, updated, ended, remove DBTime
	if err := r.Scan(&m.ID, &m.UID, &m.Receiver, &m.CallingAE, &m.Address, &status, &m.Modality, &m.ReasonCode, &m.StepID,
		&m.Instances, &m.Series, &created, &updated, &ended, &m.Completed, &remove); err != nil {
		return m, err
	}
	m.Status = tenant.MPPSStatus(status)
	m.Created, m.Updated, m.Ended, m.RemoveAt = created.T, updated.T, ended.T, remove.T
	return m, nil
}

// mppsIn reads the MPPS of an archived UID in tx with the lock given, with
// its studies, or NotFound.
func mppsIn(ctx context.Context, tx SendingTx, uid, lock string) (tenant.MPPSRecord, error) {
	var out tenant.MPPSRecord
	found := false
	err := tx.Query(ctx, `SELECT `+mppsColumns+` FROM mpps WHERE uid = ?`+lock, []any{uid}, func(r Row) error {
		m, err := scanMPPS(r)
		out, found = m, true
		return err
	})
	if err != nil {
		return out, err
	}
	if !found {
		return out, notFound("the tenant has no MPPS with this SOP Instance UID")
	}
	err = tx.Query(ctx, `SELECT study_uid FROM mpps_studies WHERE mpps_id = ? ORDER BY study_uid`, []any{out.ID}, func(r Row) error {
		var s string
		err := r.Scan(&s)
		out.Studies = append(out.Studies, s)
		return err
	})
	return out, err
}

// writeMPPSInstances replaces the instances an MPPS names, and returns how
// many instances and series they are.
func writeMPPSInstances(ctx context.Context, tx SendingTx, id string, list []tenant.MPPSInstance) (instances, seriesUID int64, err error) {
	if _, err := tx.Exec(ctx, `DELETE FROM mpps_instances WHERE mpps_id = ?`, id); err != nil {
		return 0, 0, err
	}
	seen := map[tenant.MPPSInstance]bool{}
	seriesSeen := map[string]bool{}
	var rows []tenant.MPPSInstance
	for _, in := range list {
		if seen[in] {
			continue
		}
		seen[in] = true
		rows = append(rows, in)
		seriesSeen[in.SeriesUID] = true
		if in.SOPInstanceUID != "" {
			instances++
		}
	}
	for start := 0; start < len(rows); start += mppsInsertBatch {
		end := min(start+mppsInsertBatch, len(rows))
		var b strings.Builder
		args := make([]any, 0, 3*(end-start))
		b.WriteString(`INSERT INTO mpps_instances (mpps_id, series_uid, sop_instance_uid) VALUES `)
		for i := start; i < end; i++ {
			if i > start {
				b.WriteString(", ")
			}
			b.WriteString(`(?, ?, ?)`)
			args = append(args, id, rows[i].SeriesUID, rows[i].SOPInstanceUID)
		}
		if _, err := tx.Exec(ctx, b.String(), args...); err != nil {
			return 0, 0, err
		}
	}
	return instances, int64(len(seriesSeen)), nil
}

// studyOfUID returns the labels of the study of an archived Study
// Instance UID, empty when the catalog holds none.
func studyOfUID(ctx context.Context, tx SendingTx, studyUID string) (patient, study string, err error) {
	_, err = tx.QueryRow(ctx, `SELECT patient_label, label FROM studies WHERE study_uid = ?`, []any{studyUID}, &patient, &study)
	return patient, study, err
}

// mppsEvent returns the event of m reaching its status.
func mppsEvent(ctx context.Context, tx SendingTx, m tenant.MPPSRecord, now time.Time) (tenant.EventRecord, error) {
	e, err := mppsEventOf(ctx, tx, m)
	if err != nil {
		return tenant.EventRecord{}, err
	}
	return tenant.NewMPPSEvent(m.Status, e, now)
}

// mppsEventOf returns what an event of m says: its receiver, caller and
// counts, and the labels of the first study it names the catalog holds.
func mppsEventOf(ctx context.Context, tx SendingTx, m tenant.MPPSRecord) (tenant.MPPSEvent, error) {
	e := tenant.MPPSEvent{Receiver: m.Receiver, MPPS: m.ID, Caller: tenant.GroupCaller{CallingAETitle: m.CallingAE}, Modality: m.Modality,
		Step: m.StepID, Instances: m.Instances, Series: m.Series, ReasonCode: m.ReasonCode}
	if ap, err := netip.ParseAddrPort(m.Address); err == nil {
		e.Caller.Address = ap.Addr().String()
	}
	for _, s := range m.Studies {
		sub, ses, err := studyOfUID(ctx, tx, s)
		if err != nil {
			return e, err
		}
		if ses != "" {
			e.PatientLabel, e.StudyLabel = sub, ses
			break
		}
	}
	e.IncorrectWorklistEntry = e.ReasonCode == tenant.MPPSReasonIncorrectWorklistEntry
	return e, nil
}

// CreateMPPS implements tenant.MPPSRecords.
func (k Sending) CreateMPPS(ctx context.Context, c tenant.MPPSCreate, audit master.AuditEntry) (tenant.MPPSRecord, error) {
	if err := c.Validate(); err != nil {
		return tenant.MPPSRecord{}, err
	}
	if err := validateAudit(audit); err != nil {
		return tenant.MPPSRecord{}, err
	}
	r := c.Record
	var out tenant.MPPSRecord
	err := k.Host.Write(ctx, "the MPPS cannot be kept", func(tx SendingTx) error {
		if taken, err := exists(ctx, tx, `SELECT 1 FROM mpps WHERE uid = ? OR id = ?`, r.UID, r.ID); err != nil || taken {
			if err != nil {
				return err
			}
			return fault.New(fault.Conflict, "an MPPS with this SOP Instance UID exists")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO mpps (id, uid, receiver, calling_ae, address, status, modality, reason_code, step_id,
			instances, series, created, updated, ended_at, completed, remove_at) VALUES (?, ?, ?, ?, ?, 'in_progress', ?, ?, ?, 0, 0, ?, ?, NULL, ?, ?)`,
			r.ID, r.UID, r.Receiver, r.CallingAE, r.Address, r.Modality, r.ReasonCode, r.StepID, k.D.Time(r.Created), k.D.Time(r.Created),
			k.D.Bool(false), k.D.Time(r.RemoveAt)); err != nil {
			return err
		}
		for _, s := range r.Studies {
			if _, err := tx.Exec(ctx, `INSERT INTO mpps_studies (mpps_id, study_uid) VALUES (?, ?)`, r.ID, s); err != nil {
				return err
			}
		}
		instances, seriesUID, err := writeMPPSInstances(ctx, tx, r.ID, c.Instances)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE mpps SET instances = ?, series = ? WHERE id = ?`, instances, seriesUID, r.ID); err != nil {
			return err
		}
		if out, err = mppsIn(ctx, tx, r.UID, ""); err != nil {
			return err
		}
		ev, err := mppsEvent(ctx, tx, out, r.Created)
		if err != nil {
			return err
		}
		if err := tx.WriteEvents(ctx, ev); err != nil {
			return err
		}
		return audited(ctx, tx, audit, nil)
	})
	return out, err
}

// SetMPPS implements tenant.MPPSRecords.
func (k Sending) SetMPPS(ctx context.Context, s tenant.MPPSSet, audit master.AuditEntry) (tenant.MPPSRecord, error) {
	if err := s.Validate(); err != nil {
		return tenant.MPPSRecord{}, err
	}
	if err := validateAudit(audit); err != nil {
		return tenant.MPPSRecord{}, err
	}
	var out tenant.MPPSRecord
	err := k.Host.Write(ctx, "the MPPS cannot be set", func(tx SendingTx) error {
		cur, err := mppsIn(ctx, tx, s.UID, k.D.Lock)
		if err != nil {
			return err
		}
		if cur.Status.Final() {
			return tenant.Precondition("the MPPS is " + string(cur.Status) + ", and a performed procedure step that ended may no longer be updated")
		}
		status := cur.Status
		if s.Status != "" {
			status = s.Status
		}
		reason := cur.ReasonCode
		if s.ReasonCode != "" {
			reason = s.ReasonCode
		}
		remove := cur.RemoveAt
		if !s.RemoveAt.IsZero() {
			remove = s.RemoveAt
		}
		var ended, next any
		if status.Final() {
			ended = k.D.Time(s.Now)
		}
		if status == tenant.MPPSCompleted {
			// Its events are owed from now: the first check is due at once.
			next = k.D.Time(s.Now)
		}
		if _, err := tx.Exec(ctx, `UPDATE mpps SET status = ?, reason_code = ?, updated = ?, ended_at = ?, remove_at = ?, next_check = ? WHERE id = ?`,
			string(status), reason, k.D.Time(s.Now), ended, k.D.Time(remove), next, cur.ID); err != nil {
			return err
		}
		if s.Instances != nil {
			instances, seriesUID, err := writeMPPSInstances(ctx, tx, cur.ID, *s.Instances)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE mpps SET instances = ?, series = ? WHERE id = ?`, instances, seriesUID, cur.ID); err != nil {
				return err
			}
		}
		if out, err = mppsIn(ctx, tx, s.UID, ""); err != nil {
			return err
		}
		if status.Final() {
			ev, err := mppsEvent(ctx, tx, out, s.Now)
			if err != nil {
				return err
			}
			if err := tx.WriteEvents(ctx, ev); err != nil {
				return err
			}
		}
		return audited(ctx, tx, audit, nil)
	})
	return out, err
}

// MPPS implements tenant.MPPSRecords.
func (k Sending) MPPS(ctx context.Context, uid string) (tenant.MPPSRecord, error) {
	if err := tenant.ValidateInstanceUID(uid); err != nil {
		return tenant.MPPSRecord{}, err
	}
	var out tenant.MPPSRecord
	err := k.Host.Read(ctx, "the MPPS cannot be read", func(tx SendingTx) error {
		var err error
		out, err = mppsIn(ctx, tx, uid, "")
		return err
	})
	return out, err
}

// The statements that read what of an MPPS is accounted for: by instance
// for one that names instances, by series for one that names series alone.
const (
	mppsExpectedInstancesSQL = `SELECT count(*) FROM mpps_instances WHERE mpps_id = ? AND sop_instance_uid <> ''`
	mppsArchivedInstancesSQL = `SELECT count(*) FROM mpps_instances AS m WHERE m.mpps_id = ? AND m.sop_instance_uid <> ''
		AND EXISTS (SELECT 1 FROM instances AS i WHERE i.sop_instance_uid = m.sop_instance_uid)`
	mppsMissingInstancesSQL = `SELECT count(*) FROM mpps_instances AS m WHERE m.mpps_id = ? AND m.sop_instance_uid <> ''
		AND NOT EXISTS (SELECT 1 FROM instances AS i WHERE i.sop_instance_uid = m.sop_instance_uid)
		AND NOT EXISTS (SELECT 1 FROM quarantine AS q WHERE q.sop_instance_uid = m.sop_instance_uid)
		AND NOT EXISTS (SELECT 1 FROM discard_traces AS d WHERE d.sop_instance_uid = m.sop_instance_uid)`
	mppsDroppedInstancesSQL = `SELECT count(*) FROM mpps_instances AS m WHERE m.mpps_id = ? AND m.sop_instance_uid <> ''
		AND EXISTS (SELECT 1 FROM discard_traces AS d WHERE d.sop_instance_uid = m.sop_instance_uid)
		AND NOT EXISTS (SELECT 1 FROM instances AS i WHERE i.sop_instance_uid = m.sop_instance_uid)
		AND NOT EXISTS (SELECT 1 FROM quarantine AS q WHERE q.sop_instance_uid = m.sop_instance_uid)`
	mppsQuarantinedInstancesSQL = `SELECT q.reason, count(DISTINCT m.sop_instance_uid) FROM mpps_instances AS m
		JOIN quarantine AS q ON q.sop_instance_uid = m.sop_instance_uid WHERE m.mpps_id = ? AND m.sop_instance_uid <> ''
		AND NOT EXISTS (SELECT 1 FROM instances AS i WHERE i.sop_instance_uid = m.sop_instance_uid) GROUP BY q.reason ORDER BY q.reason`
	mppsExpectedSeriesSQL = `SELECT count(DISTINCT series_uid) FROM mpps_instances WHERE mpps_id = ?`
	mppsArchivedSeriesSQL = `SELECT count(DISTINCT m.series_uid) FROM mpps_instances AS m WHERE m.mpps_id = ?
		AND EXISTS (SELECT 1 FROM series AS s WHERE s.series_uid = m.series_uid)`
	mppsMissingSeriesSQL = `SELECT count(DISTINCT m.series_uid) FROM mpps_instances AS m WHERE m.mpps_id = ?
		AND NOT EXISTS (SELECT 1 FROM series AS s WHERE s.series_uid = m.series_uid)
		AND NOT EXISTS (SELECT 1 FROM quarantine AS q WHERE q.series_uid = m.series_uid)
		AND NOT EXISTS (SELECT 1 FROM discard_traces AS d WHERE d.series_uid = m.series_uid)`
	mppsDroppedSeriesSQL = `SELECT count(DISTINCT m.series_uid) FROM mpps_instances AS m WHERE m.mpps_id = ?
		AND EXISTS (SELECT 1 FROM discard_traces AS d WHERE d.series_uid = m.series_uid)
		AND NOT EXISTS (SELECT 1 FROM series AS s WHERE s.series_uid = m.series_uid)
		AND NOT EXISTS (SELECT 1 FROM quarantine AS q WHERE q.series_uid = m.series_uid)`
	mppsQuarantinedSeriesSQL = `SELECT q.reason, count(DISTINCT m.series_uid) FROM mpps_instances AS m
		JOIN quarantine AS q ON q.series_uid = m.series_uid WHERE m.mpps_id = ?
		AND NOT EXISTS (SELECT 1 FROM series AS s WHERE s.series_uid = m.series_uid) GROUP BY q.reason ORDER BY q.reason`
)

// The statements that read what of an MPPS is accounted for in one study,
// for an MPPS that names several: a file counts for the study its archived
// series belongs to, a quarantined one for the study it came with. Each is
// ?: the MPPS, then the study (twice for the expected count).
const (
	mppsStudyExpectedInstancesSQL = `SELECT count(DISTINCT m.sop_instance_uid) FROM mpps_instances AS m WHERE m.mpps_id = ?
		AND m.sop_instance_uid <> '' AND (EXISTS (SELECT 1 FROM instances AS i JOIN series AS s ON s.id = i.series_id
			WHERE i.sop_instance_uid = m.sop_instance_uid AND s.study_uid = ?)
		OR (NOT EXISTS (SELECT 1 FROM instances AS i WHERE i.sop_instance_uid = m.sop_instance_uid)
			AND EXISTS (SELECT 1 FROM quarantine AS q WHERE q.sop_instance_uid = m.sop_instance_uid AND q.study_uid = ?)))`
	mppsStudyArchivedInstancesSQL = `SELECT count(DISTINCT m.sop_instance_uid) FROM mpps_instances AS m
		JOIN instances AS i ON i.sop_instance_uid = m.sop_instance_uid JOIN series AS s ON s.id = i.series_id
		WHERE m.mpps_id = ? AND m.sop_instance_uid <> '' AND s.study_uid = ?`
	mppsStudyDroppedInstancesSQL = `SELECT count(DISTINCT m.sop_instance_uid) FROM mpps_instances AS m
		JOIN discard_traces AS d ON d.sop_instance_uid = m.sop_instance_uid WHERE m.mpps_id = ? AND m.sop_instance_uid <> '' AND d.study_uid = ?
		AND NOT EXISTS (SELECT 1 FROM instances AS i WHERE i.sop_instance_uid = m.sop_instance_uid)
		AND NOT EXISTS (SELECT 1 FROM quarantine AS q WHERE q.sop_instance_uid = m.sop_instance_uid)`
	mppsStudyQuarantinedInstancesSQL = `SELECT q.reason, count(DISTINCT m.sop_instance_uid) FROM mpps_instances AS m
		JOIN quarantine AS q ON q.sop_instance_uid = m.sop_instance_uid WHERE m.mpps_id = ? AND m.sop_instance_uid <> ''
		AND q.study_uid = ? AND NOT EXISTS (SELECT 1 FROM instances AS i WHERE i.sop_instance_uid = m.sop_instance_uid)
		GROUP BY q.reason ORDER BY q.reason`
	mppsStudyExpectedSeriesSQL = `SELECT count(DISTINCT m.series_uid) FROM mpps_instances AS m WHERE m.mpps_id = ?
		AND (EXISTS (SELECT 1 FROM series AS s WHERE s.series_uid = m.series_uid AND s.study_uid = ?)
		OR (NOT EXISTS (SELECT 1 FROM series AS s WHERE s.series_uid = m.series_uid)
			AND EXISTS (SELECT 1 FROM quarantine AS q WHERE q.series_uid = m.series_uid AND q.study_uid = ?)))`
	mppsStudyArchivedSeriesSQL = `SELECT count(DISTINCT m.series_uid) FROM mpps_instances AS m
		JOIN series AS s ON s.series_uid = m.series_uid WHERE m.mpps_id = ? AND s.study_uid = ?`
	mppsStudyDroppedSeriesSQL = `SELECT count(DISTINCT m.series_uid) FROM mpps_instances AS m
		JOIN discard_traces AS d ON d.series_uid = m.series_uid WHERE m.mpps_id = ? AND d.study_uid = ?
		AND NOT EXISTS (SELECT 1 FROM series AS s WHERE s.series_uid = m.series_uid)
		AND NOT EXISTS (SELECT 1 FROM quarantine AS q WHERE q.series_uid = m.series_uid)`
	mppsStudyQuarantinedSeriesSQL = `SELECT q.reason, count(DISTINCT m.series_uid) FROM mpps_instances AS m
		JOIN quarantine AS q ON q.series_uid = m.series_uid WHERE m.mpps_id = ? AND q.study_uid = ?
		AND NOT EXISTS (SELECT 1 FROM series AS s WHERE s.series_uid = m.series_uid) GROUP BY q.reason ORDER BY q.reason`
)

// mppsAccount is what of an MPPS is accounted for.
type mppsAccount struct {
	expected, archived, missing int64
	// dropped are those a discard rule dropped: none of them is missing.
	dropped     int64
	quarantined []tenant.QuarantineCount
}

// accountMPPS reads what of the MPPS id is accounted for in tx.
func accountMPPS(ctx context.Context, tx SendingTx, id string) (mppsAccount, error) {
	var a mppsAccount
	expected, archived, missing, dropped, quarantined := mppsExpectedInstancesSQL, mppsArchivedInstancesSQL, mppsMissingInstancesSQL,
		mppsDroppedInstancesSQL, mppsQuarantinedInstancesSQL
	if _, err := tx.QueryRow(ctx, expected, []any{id}, &a.expected); err != nil {
		return a, err
	}
	if a.expected == 0 {
		// Type 2 lets a series be named with no image: such an MPPS is
		// counted by series.
		expected, archived, missing, dropped, quarantined = mppsExpectedSeriesSQL, mppsArchivedSeriesSQL, mppsMissingSeriesSQL,
			mppsDroppedSeriesSQL, mppsQuarantinedSeriesSQL
		if _, err := tx.QueryRow(ctx, expected, []any{id}, &a.expected); err != nil {
			return a, err
		}
	}
	if _, err := tx.QueryRow(ctx, archived, []any{id}, &a.archived); err != nil {
		return a, err
	}
	if _, err := tx.QueryRow(ctx, missing, []any{id}, &a.missing); err != nil {
		return a, err
	}
	if _, err := tx.QueryRow(ctx, dropped, []any{id}, &a.dropped); err != nil {
		return a, err
	}
	a.quarantined = []tenant.QuarantineCount{}
	err := tx.Query(ctx, quarantined, []any{id}, func(r Row) error {
		var q tenant.QuarantineCount
		var reason string
		if err := r.Scan(&reason, &q.Files); err != nil {
			return err
		}
		q.Code = tenant.QuarantineReason(reason)
		a.quarantined = append(a.quarantined, q)
		return nil
	})
	return a, err
}

// accountMPPSStudy reads what of the MPPS id is accounted for in the study
// studyUID alone, for an MPPS that names several studies: the files archived
// in it, the ones held in quarantine as of it, and the expected count of
// both. An MPPS that names one study is counted whole (accountMPPS). A
// quarantined file whose Study Instance UID, as received, is not that of an
// archived study of the MPPS is counted for none of them.
func accountMPPSStudy(ctx context.Context, tx SendingTx, id, studyUID string) (mppsAccount, error) {
	var a mppsAccount
	var whole int64
	if _, err := tx.QueryRow(ctx, mppsExpectedInstancesSQL, []any{id}, &whole); err != nil {
		return a, err
	}
	expected, archived, dropped, quarantined := mppsStudyExpectedInstancesSQL, mppsStudyArchivedInstancesSQL, mppsStudyDroppedInstancesSQL,
		mppsStudyQuarantinedInstancesSQL
	if whole == 0 {
		expected, archived, dropped, quarantined = mppsStudyExpectedSeriesSQL, mppsStudyArchivedSeriesSQL, mppsStudyDroppedSeriesSQL,
			mppsStudyQuarantinedSeriesSQL
	}
	if _, err := tx.QueryRow(ctx, expected, []any{id, studyUID, studyUID}, &a.expected); err != nil {
		return a, err
	}
	if _, err := tx.QueryRow(ctx, archived, []any{id, studyUID}, &a.archived); err != nil {
		return a, err
	}
	if _, err := tx.QueryRow(ctx, dropped, []any{id, studyUID}, &a.dropped); err != nil {
		return a, err
	}
	// The study's expected instances are found by where each is: archived,
	// held, or dropped.
	a.expected += a.dropped
	a.quarantined = []tenant.QuarantineCount{}
	err := tx.Query(ctx, quarantined, []any{id, studyUID}, func(r Row) error {
		var q tenant.QuarantineCount
		var reason string
		if err := r.Scan(&reason, &q.Files); err != nil {
			return err
		}
		q.Code = tenant.QuarantineReason(reason)
		a.quarantined = append(a.quarantined, q)
		return nil
	})
	return a, err
}

// CompleteMPPS implements tenant.MPPSRecords.
func (k Sending) CompleteMPPS(ctx context.Context, receiver string, now time.Time) (int, error) {
	if err := tenant.ValidateName("receiver", receiver); err != nil {
		return 0, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return 0, err
	}
	// The MPPS due are read, and each one's instances counted, in read
	// transactions: the counting reads the catalog and the quarantine, and
	// holding a writer for it every few seconds would hold off receptions.
	// Each is then marked in a short write that checks it is still owed.
	var uids []string
	err := k.Host.Read(ctx, "the MPPS cannot be read", func(tx SendingTx) error {
		uids = nil
		return tx.Query(ctx, `SELECT uid FROM mpps WHERE receiver = ? AND status = 'completed' AND completed = ? AND next_check <= ?
			ORDER BY next_check, id LIMIT ?`, []any{receiver, k.D.Bool(false), k.D.Time(now), tenant.MaxMPPSPass}, func(r Row) error {
			var u string
			err := r.Scan(&u)
			uids = append(uids, u)
			return err
		})
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, uid := range uids {
		done, err := k.completeOne(ctx, uid, now)
		if err != nil {
			return n, err
		}
		if done {
			n++
		}
	}
	return n, nil
}

// The delays between two checks of a completed MPPS with an instance
// missing: a quarter of the time since it ended, so a study still arriving
// is checked often and one whose images never come rarely.
const (
	minMPPSRecheck = 10 * time.Second
	maxMPPSRecheck = 15 * time.Minute
)

// mppsRecheck returns when an MPPS that ended at ended, found incomplete at
// now, is checked next.
func mppsRecheck(ended, now time.Time) time.Time {
	d := now.Sub(ended) / 4
	d = max(minMPPSRecheck, min(maxMPPSRecheck, d))
	return now.Add(d)
}

// completeOne checks one completed MPPS: its counts read in a read
// transaction, then, when nothing is missing, its study_completed events
// written and the MPPS marked in a short write that checks it is still
// owed; otherwise its next check moved later. It answers whether it
// completed it.
func (k Sending) completeOne(ctx context.Context, uid string, now time.Time) (bool, error) {
	var m tenant.MPPSRecord
	var a mppsAccount
	var events []tenant.EventRecord
	err := k.Host.Read(ctx, "the MPPS cannot be counted", func(tx SendingTx) error {
		events = nil
		var err error
		if m, err = mppsIn(ctx, tx, uid, ""); err != nil {
			return err
		}
		if a, err = accountMPPS(ctx, tx, m.ID); err != nil || a.missing > 0 {
			return err
		}
		// Each study the catalog holds has its own event, with its own
		// counts when the MPPS names several; one the catalog holds no
		// longer (deleted since) has none. An MPPS none of whose studies
		// is in the catalog (each deleted since, or every file it names
		// held or dropped) ends here with mpps_expired, so a platform waiting for
		// study_completed learns it never comes.
		for _, studyUID := range m.Studies {
			sub, ses, err := studyOfUID(ctx, tx, studyUID)
			if err != nil {
				return err
			}
			if ses == "" {
				continue
			}
			sa := a
			if len(m.Studies) > 1 {
				if sa, err = accountMPPSStudy(ctx, tx, m.ID, studyUID); err != nil {
					return err
				}
			}
			ev, err := tenant.NewEvent(&tenant.StudyCompleted{Receiver: m.Receiver, MPPS: m.ID, PatientLabel: sub, StudyLabel: ses,
				Expected: sa.expected, Archived: sa.archived, Quarantined: sa.quarantined, Dropped: sa.dropped}, now)
			if err != nil {
				return err
			}
			events = append(events, ev)
		}
		if len(events) > 0 {
			return nil
		}
		e, err := mppsEventOf(ctx, tx, m)
		if err != nil {
			return err
		}
		ev, err := tenant.NewEvent(&tenant.MPPSExpiredEvent{MPPSEvent: e}, now)
		if err != nil {
			return err
		}
		events = append(events, ev)
		return nil
	})
	if fault.KindOf(err) == fault.NotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if a.missing > 0 {
		return false, k.Host.Write(ctx, "the MPPS cannot be marked", func(tx SendingTx) error {
			_, err := tx.Exec(ctx, `UPDATE mpps SET next_check = ? WHERE id = ? AND completed = ?`,
				k.D.Time(mppsRecheck(m.Ended, now)), m.ID, k.D.Bool(false))
			return err
		})
	}
	done := false
	err = k.Host.Write(ctx, "the MPPS cannot be completed", func(tx SendingTx) error {
		done = false
		n, err := tx.Exec(ctx, `UPDATE mpps SET completed = ?, next_check = NULL WHERE id = ? AND completed = ?`, k.D.Bool(true), m.ID, k.D.Bool(false))
		if err != nil || n == 0 {
			return err
		}
		done = true
		if len(events) == 0 {
			return nil
		}
		return tx.WriteEvents(ctx, events...)
	})
	return done, err
}

// checkMPPSOfStudy makes the completed MPPS whose events are owed and that
// name the archived study due for a check now: a reception of the study
// settled, which may have brought what they wait for.
func checkMPPSOfStudy(ctx context.Context, tx SendingTx, d SendingDialect, studyUID string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE mpps SET next_check = ? WHERE status = 'completed' AND completed = ?
		AND id IN (SELECT mpps_id FROM mpps_studies WHERE study_uid = ?)`, d.Time(now), d.Bool(false), studyUID)
	return err
}

// RemoveMPPS implements tenant.MPPSRecords.
func (k Sending) RemoveMPPS(ctx context.Context, now time.Time, limit int) (int, error) {
	if err := master.ValidateTime("time", now); err != nil {
		return 0, err
	}
	if limit < 1 || limit > tenant.MaxMPPSSweep {
		return 0, fault.New(fault.Invalid, "a removal of MPPS removes 1 to 1000")
	}
	n := 0
	err := k.Host.Write(ctx, "the MPPS cannot be removed", func(tx SendingTx) error {
		var uids []string
		if err := tx.Query(ctx, `SELECT uid FROM mpps WHERE remove_at <= ? ORDER BY remove_at, id LIMIT ?`+k.D.LockDelete,
			[]any{k.D.Time(now), limit}, func(r Row) error {
				var uid string
				err := r.Scan(&uid)
				uids = append(uids, uid)
				return err
			}); err != nil {
			return err
		}
		for _, uid := range uids {
			m, err := mppsIn(ctx, tx, uid, "")
			if err != nil {
				return err
			}
			// One removed before its study was complete says so, so a
			// platform waiting for study_completed learns it never comes.
			if m.Status == tenant.MPPSInProgress || m.Status == tenant.MPPSCompleted && !m.Completed {
				e, err := mppsEventOf(ctx, tx, m)
				if err != nil {
					return err
				}
				ev, err := tenant.NewEvent(&tenant.MPPSExpiredEvent{MPPSEvent: e}, now)
				if err != nil {
					return err
				}
				if err := tx.WriteEvents(ctx, ev); err != nil {
					return err
				}
			}
			id := m.ID
			for _, q := range []string{`DELETE FROM mpps_instances WHERE mpps_id = ?`, `DELETE FROM mpps_studies WHERE mpps_id = ?`,
				`DELETE FROM mpps WHERE id = ?`} {
				if _, err := tx.Exec(ctx, q, id); err != nil {
					return err
				}
			}
		}
		n = len(uids)
		return k.removeDiscardTraces(ctx, tx, now)
	})
	return n, err
}

// mppsSummary returns what the latest MPPS of the archived study with Study Instance UID
// studyUID says, for the summary of its settled reception.
func mppsSummary(ctx context.Context, tx SendingTx, studyUID string) (tenant.MPPSSummary, error) {
	out := tenant.MPPSSummary{State: tenant.MPPSSummaryNone}
	var id, status string
	found, err := tx.QueryRow(ctx, `SELECT m.id, m.status FROM mpps AS m JOIN mpps_studies AS s ON s.mpps_id = m.id
		WHERE s.study_uid = ? ORDER BY m.updated DESC, m.id DESC LIMIT 1`, []any{studyUID}, &id, &status)
	if err != nil || !found {
		return out, err
	}
	out.State = status
	if _, err := tx.QueryRow(ctx, mppsExpectedInstancesSQL, []any{id}, &out.Expected); err != nil {
		return out, err
	}
	if _, err := tx.QueryRow(ctx, mppsArchivedInstancesSQL, []any{id}, &out.Arrived); err != nil {
		return out, err
	}
	_, err = tx.QueryRow(ctx, mppsDroppedInstancesSQL, []any{id}, &out.Dropped)
	return out, err
}
