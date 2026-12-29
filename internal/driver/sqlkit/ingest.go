// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// What a reception brought, read from its own rows, for the event that
// says it settled (tenant.StudySettled) and for the read of a study's
// arrivals (tenant.StudyIngest). The statements are written once, with
// "?" for each parameter.
const (
	// ingestSeriesSQL reads the series a reception confirmed instances in,
	// with the series' stable id and its total now: reception_series'
	// primary key, then the series' primary key. A series a correction hid has no row in
	// reception_series (the hidden copy is in hidden_reception_series).
	ingestSeriesSQL = `SELECT s.label, s.ref, r.instances, s.instances, r.bytes FROM reception_series AS r
		JOIN series AS s ON s.id = r.series_id WHERE r.reception_id = ? AND r.instances > 0 ORDER BY r.series_id LIMIT ?`
	// ingestQuarantineSQL counts the files a reception quarantined by
	// reason, leaving out those released back into it, which ReceptionCounts
	// no longer counts as quarantined there: quarantine_by_reception.
	ingestQuarantineSQL = `SELECT reason, count(*) FROM quarantine WHERE reception_id = ?
		AND NOT (state = 'released' AND release_reception = reception_id) GROUP BY reason ORDER BY reason`
	// ingestReceiverSQL reads the receiver's configuration, for the profile
	// it de-identifies with.
	ingestReceiverSQL = `SELECT config FROM receivers WHERE name = ?`
	// ingestStudyReceptionsSQL reads the receptions of a study in order
	// of arrival, one past the most the answer lists: receptions_by_study.
	// The columns are the driver's (receptionColumns).
	ingestStudyReceptionsSQL = ` FROM receptions WHERE study_uid = ? ORDER BY arrival, id LIMIT ?`
	// ingestStudyUnendedSQL counts every reception of a study that has not
	// reached an end (done, quarantined, failed: reception.State.Ended),
	// past the most the answer lists too: receptions_by_study.
	ingestStudyUnendedSQL = `SELECT count(*) FROM receptions WHERE study_uid = ? AND state NOT IN ('done', 'quarantined', 'failed')`
)

// IngestSummary reads what reception r brought in tx: its series (at most
// seriesLimit, with SeriesTruncated when there were more), its quarantined
// files by reason, and the rule set and profile version it was routed by. It
// reads nothing that came from a file: labels, counts and codes.
func IngestSummary(ctx context.Context, tx SendingTx, r tenant.Reception, seriesLimit int) (tenant.IngestSummary, error) {
	out := tenant.IngestSummary{Series: []tenant.SettledSeries{}, Quarantined: []tenant.QuarantineCount{}, RuleSet: r.Route.RuleSet}
	err := tx.Query(ctx, ingestSeriesSQL, []any{r.ID, seriesLimit + 1}, func(row Row) error {
		var s tenant.SettledSeries
		if err := row.Scan(&s.Label, &s.ID, &s.InstancesArchivedNow, &s.InstancesInSeriesNow, &s.Bytes); err != nil {
			return err
		}
		out.Series = append(out.Series, s)
		return nil
	})
	if err != nil {
		return out, err
	}
	if len(out.Series) > seriesLimit {
		out.Series, out.SeriesTruncated = out.Series[:seriesLimit], true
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
// the reception and keeps what this returned then; a read of the study's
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

// SettledEvent returns the study_settled event of reception r, read as it
// is in tx after the step that ended it, the driver's dialect d writing its
// statements. A reception that ended done or quarantined also makes the
// completed MPPS of its study that wait for instances due for a check at
// once: it may have brought the last of them.
func SettledEvent(ctx context.Context, tx SendingTx, d SendingDialect, r tenant.Reception) (tenant.EventRecord, error) {
	s, err := IngestSummary(ctx, tx, r, tenant.MaxSettledSeries)
	if err != nil {
		return tenant.EventRecord{}, err
	}
	if r.State == reception.Done || r.State == reception.Quarantined {
		if err := checkMPPSOfStudy(ctx, tx, d, r.StudyUID, r.StepTime); err != nil {
			return tenant.EventRecord{}, err
		}
	}
	return tenant.StudySettledEvent(r, s)
}

// StudyIngest reads the arrivals of the study studyUID in one snapshot,
// the earliest first, each with what it brought. columns and series are the
// driver's way to read a reception (its column list and its series function).
func (k Sending) StudyIngest(ctx context.Context, studyUID, columns string, scan func(Row) (tenant.Reception, error)) (tenant.StudyIngest, error) {
	var out tenant.StudyIngest
	err := k.Host.Read(ctx, "the study's arrivals cannot be read", func(tx SendingTx) error {
		out = tenant.StudyIngest{}
		var receptions []tenant.Reception
		err := tx.Query(ctx, `SELECT `+columns+ingestStudyReceptionsSQL, []any{studyUID, tenant.MaxStudyArrivals + 1}, func(row Row) error {
			r, err := scan(row)
			receptions = append(receptions, r)
			return err
		})
		if err != nil {
			return err
		}
		if len(receptions) > tenant.MaxStudyArrivals {
			receptions, out.Truncated = receptions[:tenant.MaxStudyArrivals], true
		}
		if _, err := tx.QueryRow(ctx, ingestStudyUnendedSQL, []any{studyUID}, &out.Unended); err != nil {
			return err
		}
		for _, r := range receptions {
			s, err := IngestSummary(ctx, tx, r, tenant.MaxSettledSeries)
			if err != nil {
				return err
			}
			out.Arrivals = append(out.Arrivals, tenant.StudyArrival{Reception: r, Summary: s})
		}
		return nil
	})
	return out, err
}
