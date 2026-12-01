package sqlkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// What a reception brought, read from its own rows, for the event that
// says it settled (tenant.SessionSettled) and for the read of a session's
// arrivals (tenant.SessionIngest). The statements are written once, with
// "?" for each parameter.
const (
	// ingestScansSQL reads the scans a reception confirmed instances in,
	// with the scan's total now: reception_scans' primary key, then the
	// scans' primary key. A scan a correction hid has no row in
	// reception_scans (the hidden copy is in hidden_reception_scans).
	ingestScansSQL = `SELECT s.label, r.instances, s.instances, r.bytes FROM reception_scans AS r
		JOIN scans AS s ON s.id = r.scan_id WHERE r.reception_id = ? AND r.instances > 0 ORDER BY r.scan_id LIMIT ?`
	// ingestQuarantineSQL counts the files a reception quarantined by
	// reason, leaving out those released back into it, which ReceptionCounts
	// no longer counts as quarantined there: quarantine_by_reception.
	ingestQuarantineSQL = `SELECT reason, count(*) FROM quarantine WHERE reception_id = ?
		AND NOT (state = 'released' AND release_reception = reception_id) GROUP BY reason ORDER BY reason`
	// ingestReceiverSQL reads the receiver's configuration, for the profile
	// it de-identifies with.
	ingestReceiverSQL = `SELECT config FROM receivers WHERE name = ?`
	// ingestSessionReceptionsSQL reads the receptions of a study in order
	// of arrival, one past the most the answer lists: receptions_by_study.
	// The columns are the driver's (receptionColumns).
	ingestSessionReceptionsSQL = ` FROM receptions WHERE study_uid = ? ORDER BY arrival, id LIMIT ?`
)

// IngestSummary reads what reception r brought in tx: its scans (at most
// scanLimit, with ScansTruncated when there were more), its quarantined
// files by reason, and the rule set and profile version it was routed by. It
// reads nothing that came from a file: labels, counts and codes.
func IngestSummary(ctx context.Context, tx SendingTx, r tenant.Reception, scanLimit int) (tenant.IngestSummary, error) {
	out := tenant.IngestSummary{Scans: []tenant.SettledScan{}, Quarantined: []tenant.QuarantineCount{}, RuleSet: r.Route.RuleSet}
	err := tx.Query(ctx, ingestScansSQL, []any{r.ID, scanLimit + 1}, func(row Row) error {
		var s tenant.SettledScan
		if err := row.Scan(&s.Label, &s.InstancesArchivedNow, &s.InstancesInScanNow, &s.Bytes); err != nil {
			return err
		}
		out.Scans = append(out.Scans, s)
		return nil
	})
	if err != nil {
		return out, err
	}
	if len(out.Scans) > scanLimit {
		out.Scans, out.ScansTruncated = out.Scans[:scanLimit], true
	}
	err = tx.Query(ctx, ingestQuarantineSQL, []any{r.ID}, func(row Row) error {
		var q tenant.QuarantineCount
		var reason string
		if err := row.Scan(&reason, &q.Files); err != nil {
			return err
		}
		q.Code = tenant.QuarantineReason(reason)
		out.Quarantined = append(out.Quarantined, q)
		return nil
	})
	if err != nil {
		return out, err
	}
	profile, err := ingestProfile(ctx, tx, r)
	out.Profile, out.ProfileVersion = profile.Name, profile.Version
	if err != nil {
		return out, err
	}
	out.MPPS, err = mppsSummary(ctx, tx, r.StudyUID)
	return out, err
}

// ingestProfile returns the profile version the reception's files are
// de-identified with, as ReceptionRoute.ProfileFor decides it from the
// receiver's configuration now: a receiver that no longer exists leaves the
// reception's own choice alone. The settled event is written at the end of
// the reception and keeps what this returned then; a read of the session's
// arrivals later returns it again from the configuration it finds then, so
// it differs from the event once the receiver's profile was changed or
// removed. Recording the profile with the reception would need a column the
// reception rows do not have.
func ingestProfile(ctx context.Context, tx SendingTx, r tenant.Reception) (tenant.ProfileRef, error) {
	var config string
	found, err := tx.QueryRow(ctx, ingestReceiverSQL, []any{r.Receiver}, &config)
	if err != nil {
		return tenant.ProfileRef{}, err
	}
	var c dimseConfig
	if found {
		if err := FromJSON(config, &c); err != nil {
			return tenant.ProfileRef{}, err
		}
		if c.DeidProfile == "" {
			return tenant.ProfileRef{}, nil
		}
	}
	switch {
	case !r.Route.ReleasedProfile.IsZero():
		return r.Route.ReleasedProfile, nil
	case !r.Route.Profile.IsZero():
		return r.Route.Profile, nil
	}
	return tenant.ProfileRef{Name: c.DeidProfile, Version: c.DeidVersion}, nil
}

// SettledEvent returns the session_settled event of reception r, read as it
// is in tx after the step that ended it, the driver's dialect d writing its
// statements. A reception that ended done or quarantined also makes the
// completed MPPS of its study that wait for instances due for a check at
// once: it may have brought the last of them.
func SettledEvent(ctx context.Context, tx SendingTx, d SendingDialect, r tenant.Reception) (tenant.EventRecord, error) {
	s, err := IngestSummary(ctx, tx, r, tenant.MaxSettledScans)
	if err != nil {
		return tenant.EventRecord{}, err
	}
	if r.State == reception.Done || r.State == reception.Quarantined {
		if err := checkMPPSOfStudy(ctx, tx, d, r.StudyUID, r.StepTime); err != nil {
			return tenant.EventRecord{}, err
		}
	}
	return tenant.SessionSettledEvent(r, s)
}

// SessionIngest reads the arrivals of the study studyUID in one snapshot,
// the earliest first, each with what it brought. columns and scan are the
// driver's way to read a reception (its column list and its scan function).
func (k Sending) SessionIngest(ctx context.Context, studyUID, columns string, scan func(Row) (tenant.Reception, error)) (tenant.SessionIngest, error) {
	var out tenant.SessionIngest
	err := k.Host.Read(ctx, "the session's arrivals cannot be read", func(tx SendingTx) error {
		out = tenant.SessionIngest{}
		var receptions []tenant.Reception
		err := tx.Query(ctx, `SELECT `+columns+ingestSessionReceptionsSQL, []any{studyUID, tenant.MaxSessionArrivals + 1}, func(row Row) error {
			r, err := scan(row)
			receptions = append(receptions, r)
			return err
		})
		if err != nil {
			return err
		}
		if len(receptions) > tenant.MaxSessionArrivals {
			receptions, out.Truncated = receptions[:tenant.MaxSessionArrivals], true
		}
		for _, r := range receptions {
			s, err := IngestSummary(ctx, tx, r, tenant.MaxSettledScans)
			if err != nil {
				return err
			}
			out.Arrivals = append(out.Arrivals, tenant.SessionArrival{Reception: r, Summary: s})
		}
		return nil
	})
	return out, err
}
