// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The record of the files discard rules dropped (tenant.Discarding), as SQL
// both drivers run: a row of discard_counts for each rule of a version and
// study, and a row of discard_places for each file counted whose bytes are
// being removed. The place's row is what makes a drop counted once: a call
// made again finds it, and a start that finds the file still there reads it
// (IncomingTraces) and removes the file without judging it again.

// discardCount is what one call adds to a row of discard_counts.
type discardCount struct {
	receiver, rule, study string
	version               int32
	files, bytes          int64
	unjudged              int64
}

// addDiscardCounts adds counts, each row once and in the order of the
// primary key, so two calls that meet on the same rows never wait for each
// other in a ring.
func (k Sending) addDiscardCounts(ctx context.Context, tx SendingTx, counts []discardCount, now time.Time) error {
	key := func(a, b discardCount) int {
		return cmp.Or(cmp.Compare(a.receiver, b.receiver), cmp.Compare(a.version, b.version), cmp.Compare(a.rule, b.rule), cmp.Compare(a.study, b.study))
	}
	slices.SortStableFunc(counts, key)
	for i := 0; i < len(counts); {
		c := counts[i]
		for i++; i < len(counts) && key(c, counts[i]) == 0; i++ {
			c.files, c.bytes, c.unjudged = c.files+counts[i].files, c.bytes+counts[i].bytes, c.unjudged+counts[i].unjudged
		}
		// A clock set back between two calls moves neither end the wrong way.
		if _, err := tx.Exec(ctx, `INSERT INTO discard_counts (receiver, version, rule, study_uid, files, bytes, unjudged, first_at, last_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (receiver, version, rule, study_uid) DO UPDATE SET
			files = discard_counts.files + excluded.files, bytes = discard_counts.bytes + excluded.bytes,
			unjudged = discard_counts.unjudged + excluded.unjudged,
			first_at = CASE WHEN excluded.first_at < discard_counts.first_at THEN excluded.first_at ELSE discard_counts.first_at END,
			last_at = CASE WHEN excluded.last_at > discard_counts.last_at THEN excluded.last_at ELSE discard_counts.last_at END`,
			c.receiver, c.version, c.rule, c.study, c.files, c.bytes, c.unjudged, k.D.Time(now), k.D.Time(now)); err != nil {
			return err
		}
	}
	return nil
}

// RecordDiscards implements tenant.Discarding.
func (k Sending) RecordDiscards(ctx context.Context, tenantName string, files []tenant.DiscardedFile, now time.Time) error {
	if err := tenant.ValidateDiscardBatch(len(files)); err != nil || len(files) == 0 {
		return err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return err
	}
	var arrivals []*tenant.ImportArrival
	for _, f := range files {
		if err := f.Validate(); err != nil {
			return err
		}
		arrivals = append(arrivals, f.Import)
	}
	return k.Host.Write(ctx, "the files dropped cannot be recorded", func(tx SendingTx) error {
		if err := CheckImportFences(ctx, tx, arrivals); err != nil {
			return err
		}
		var fresh []tenant.DiscardedFile
		var counts []discardCount
		for _, f := range files {
			n, err := tx.Exec(ctx, `INSERT INTO discard_places (incoming) VALUES (?) ON CONFLICT DO NOTHING`, f.Incoming)
			if err != nil {
				return err
			}
			if n == 0 {
				continue
			}
			if f.Import != nil {
				first, err := k.recordImportDrop(ctx, tx, *f.Import)
				if err != nil {
					return err
				}
				if !first {
					// The same file of the import, handed in again under a
					// place of its own after its first answer was lost: it
					// is counted, and these bytes go all the same.
					continue
				}
			}
			fresh = append(fresh, f)
			counts = append(counts, discardCount{receiver: f.Receiver, version: f.Version, rule: f.Rule, study: f.StudyUID, files: 1, bytes: f.Size})
			if f.Trace {
				if _, err := tx.Exec(ctx, `INSERT INTO discard_traces (sop_instance_uid, series_uid, study_uid, at) VALUES (?, ?, ?, ?)
					ON CONFLICT (sop_instance_uid, series_uid, study_uid) DO UPDATE SET at = excluded.at`,
					f.SOPInstanceUID, f.SeriesUID, f.StudyUID, k.D.Time(now)); err != nil {
					return err
				}
			}
		}
		if len(fresh) == 0 {
			return nil
		}
		if err := k.addDiscardCounts(ctx, tx, counts, now); err != nil {
			return err
		}
		told := map[string]bool{}
		for _, f := range fresh {
			if !f.Trace || told[f.StudyUID] {
				continue
			}
			// A step of the study may have waited for this instance alone.
			told[f.StudyUID] = true
			if err := checkMPPSOfStudy(ctx, tx, k.D, f.StudyUID, now); err != nil {
				return err
			}
		}
		groups := tenant.DiscardGroups(fresh)
		events := make([]tenant.EventRecord, 0, len(groups))
		for _, g := range groups {
			e, err := g.Event(now)
			if err != nil {
				return err
			}
			events = append(events, e)
		}
		if err := tx.WriteEvents(ctx, events...); err != nil {
			return err
		}
		for _, g := range groups {
			if err := tx.Audited(ctx, g.Audit(tenantName, now), nil); err != nil {
				return err
			}
		}
		return nil
	})
}

// recordImportDrop counts the file an import unit handed in as skipped, for
// a discard rule dropped it: found and skipped on the unit and its job, the
// code's tally, and the unit's cursor, under the rules of recordArrival. It
// is not listed, nor counted as one the list has no room for: no list of
// the files dropped is kept. It reports false when the file was counted
// before.
func (k Sending) recordImportDrop(ctx context.Context, tx SendingTx, a tenant.ImportArrival) (bool, error) {
	u, found, err := k.importUnitOf(ctx, tx, a.Fence.ID, k.D.lockOf("u"))
	if err != nil {
		return false, err
	}
	if !found {
		return false, errNotImportUnit()
	}
	fresh, err := judgeImportPath(u, a.Path)
	if err != nil || !fresh {
		return false, err
	}
	ij, found, err := importJobInTx(ctx, tx, u.jobID, k.D.Lock)
	if err != nil {
		return false, err
	}
	if !found {
		return false, errNotImportUnit()
	}
	var ended bool
	if _, err := tx.QueryRow(ctx, `SELECT ended FROM jobs WHERE id = ?`, []any{u.jobID}, &ended); err != nil {
		return false, err
	}
	if ended {
		return false, tenant.ImportEnded()
	}
	if _, err := tx.Exec(ctx, `UPDATE import_units SET cursor_key = ? WHERE job_id = ? AND unit_id = ?`,
		tenant.ImportPathKey(a.Path), u.jobID, u.unit.ID); err != nil {
		return false, err
	}
	d := tenant.ImportSkipDelta()
	if err := k.addToUnit(ctx, tx, u.jobID, u.unit.ID, d); err != nil {
		return false, err
	}
	if err := k.saveImportJob(ctx, tx, &ij, d); err != nil {
		return false, err
	}
	return true, addImportTally(ctx, tx, u.jobID, u.unit.ID, tallySkip, string(tenant.SkipDroppedByRule), 1)
}

// RecordUnjudged implements tenant.Discarding.
func (k Sending) RecordUnjudged(ctx context.Context, files []tenant.UnjudgedFile, now time.Time) error {
	if err := tenant.ValidateDiscardBatch(len(files)); err != nil || len(files) == 0 {
		return err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return err
	}
	counts := make([]discardCount, len(files))
	for i, f := range files {
		if err := f.Validate(); err != nil {
			return err
		}
		counts[i] = discardCount{receiver: f.Receiver, version: f.Version, rule: f.Rule, study: f.StudyUID, unjudged: 1}
	}
	return k.Host.Write(ctx, "the files a discard rule could not judge cannot be counted", func(tx SendingTx) error {
		return k.addDiscardCounts(ctx, tx, slices.Clone(counts), now)
	})
}

// ForgetDiscarded implements tenant.Discarding.
func (k Sending) ForgetDiscarded(ctx context.Context, places []string) error {
	if err := tenant.ValidateDiscardBatch(len(places)); err != nil || len(places) == 0 {
		return err
	}
	args := make([]any, len(places))
	for i, p := range places {
		args[i] = p
	}
	return k.Host.Write(ctx, "the places of dropped files cannot be forgotten", func(tx SendingTx) error {
		// #nosec G202 -- marks gives placeholders only; values are parameters.
		_, err := tx.Exec(ctx, `DELETE FROM discard_places WHERE incoming IN (`+marks(len(args))+`)`, args...)
		return err
	})
}

// DiscardedPlaces implements tenant.Discarding.
func (k Sending) DiscardedPlaces(ctx context.Context, after string, limit int) ([]string, error) {
	if limit < 1 || limit > tenant.MaxDiscardBatch {
		return nil, fault.New(fault.Invalid, "a page of dropped files' places holds 1 to "+strconv.Itoa(tenant.MaxDiscardBatch))
	}
	var out []string
	err := k.Host.Read(ctx, "the places of dropped files cannot be read", func(tx SendingTx) error {
		out = nil
		return tx.Query(ctx, `SELECT incoming FROM discard_places WHERE incoming > ? ORDER BY incoming LIMIT ?`, []any{after, limit}, func(r Row) error {
			var p string
			err := r.Scan(&p)
			out = append(out, p)
			return err
		})
	})
	return out, err
}

// StudyDiscards implements tenant.Discarding.
func (k Sending) StudyDiscards(ctx context.Context, receiver, studyUID string) ([]tenant.RouteHit, error) {
	if err := tenant.ValidateName("receiver", receiver); err != nil {
		return nil, err
	}
	if err := tenant.ValidateStudyUID(studyUID); err != nil {
		return nil, err
	}
	var out []tenant.RouteHit
	err := k.Host.Read(ctx, "what the discard rules dropped cannot be read", func(tx SendingTx) error {
		var err error
		out, err = discardHits(ctx, tx, `receiver = ? AND study_uid = ?`, receiver, studyUID)
		return err
	})
	return out, err
}

// discardHits reads the counts of the discard rules where the condition
// holds, by version and rule.
func discardHits(ctx context.Context, tx SendingTx, where string, args ...any) ([]tenant.RouteHit, error) {
	var out []tenant.RouteHit
	// #nosec G202 -- where is a constant of the callers; values are parameters.
	err := tx.Query(ctx, `SELECT version, rule, CAST(SUM(files) AS BIGINT), CAST(SUM(bytes) AS BIGINT), CAST(SUM(unjudged) AS BIGINT),
		CAST(SUM(CASE WHEN files > 0 THEN 1 ELSE 0 END) AS BIGINT), MIN(first_at), MAX(last_at) FROM discard_counts WHERE `+where+`
		GROUP BY version, rule ORDER BY version, rule`, args, func(r Row) error {
		h := tenant.RouteHit{Phase: tenant.PhaseDiscard}
		var version int64
		var first, last DBTime
		if err := r.Scan(&version, &h.Rule, &h.Files, &h.Bytes, &h.Unjudged, &h.Studies, &first, &last); err != nil {
			return err
		}
		h.Version, h.First, h.Last = int32(version), first.T, last.T // #nosec G115 -- the table's check bounds it.
		out = append(out, h)
		return nil
	})
	return out, err
}

// studyDropped returns how many files of a study discard rules of the
// receiver dropped so far.
func studyDropped(ctx context.Context, tx SendingTx, receiver, studyUID string) (int64, error) {
	hits, err := discardHits(ctx, tx, `receiver = ? AND study_uid = ?`, receiver, studyUID)
	var n int64
	for _, h := range hits {
		n += h.Files
	}
	return n, err
}

// removeDiscardTraces removes the traces of dropped instances no MPPS may
// name any more: older than tenant.DiscardTraceKeep, and of no study a
// completed MPPS still waits for.
func (k Sending) removeDiscardTraces(ctx context.Context, tx SendingTx, now time.Time) error {
	_, err := tx.Exec(ctx, `DELETE FROM discard_traces WHERE at < ? AND NOT EXISTS (SELECT 1 FROM mpps_studies AS s JOIN mpps AS m ON m.id = s.mpps_id
		WHERE s.study_uid = discard_traces.study_uid AND m.completed = ?)`, k.D.Time(now.Add(-tenant.DiscardTraceKeep)), k.D.Bool(false))
	return err
}

// withdrawDiscards takes the studies of a delete being purged out of the
// counts of what was dropped, as the receptions of the study are blanked:
// the counts stay, under the correction's id and no UID.
func withdrawDiscards(ctx context.Context, tx SendingTx, id string) error {
	var studies []string
	if err := tx.Query(ctx, `SELECT DISTINCT study_uid FROM discard_counts WHERE study_uid IN
		(SELECT study_uid FROM correction_series WHERE correction_id = ?) ORDER BY study_uid`, []any{id}, func(r Row) error {
		var s string
		err := r.Scan(&s)
		studies = append(studies, s)
		return err
	}); err != nil {
		return err
	}
	// The step may run again after more of the study was dropped: the names
	// given before are passed over ("." follows "-" in the columns' order).
	var before int
	if _, err := tx.QueryRow(ctx, `SELECT COUNT(DISTINCT study_uid) FROM discard_counts WHERE study_uid > ? AND study_uid < ?`,
		[]any{id + "-", id + "."}, &before); err != nil {
		return err
	}
	for i, s := range studies {
		if _, err := tx.Exec(ctx, `UPDATE discard_counts SET study_uid = ? WHERE study_uid = ?`, id+"-"+strconv.Itoa(before+i), s); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `DELETE FROM discard_traces WHERE study_uid IN (SELECT study_uid FROM correction_series WHERE correction_id = ?)`, id)
	return err
}
