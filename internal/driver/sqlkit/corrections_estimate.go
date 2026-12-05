// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A delete's preview: what it would remove, the senders any of it was sent
// to, the jobs that would meet it, what its purge clears besides its
// objects, what stays held after, and the token a delete must carry.

// previewIn makes the preview of a delete of target in tx.
func (k Sending) previewIn(ctx context.Context, tx SendingTx, target tenant.CorrectionTarget, now time.Time) (tenant.DeletePreview, error) {
	r, err := resolveTarget(ctx, tx, target, true)
	if err != nil {
		return tenant.DeletePreview{}, err
	}
	p := tenant.DeletePreview{Target: target, Counts: r.counts(), Storages: r.storages(), Issued: now.UTC().Truncate(time.Microsecond)}
	// The replicas of those storages hold it too, and the purge removes it
	// from each.
	for _, s := range p.Storages {
		replicas, err := replicasOf(ctx, tx, s)
		if err != nil {
			return p, err
		}
		for _, name := range replicas {
			p.Replicas = append(p.Replicas, tenant.ReplicaCopy{Replica: name, Primary: s})
		}
	}
	scope, arg := r.seriesScope()
	// The rows it takes and what they hold, which the token's digest names
	// (tenant.DeletePreview.Series).
	// #nosec G202 -- the scope is a constant of resolveTarget; values are parameters.
	if err := tx.Query(ctx, `SELECT s.id, s.manifest_sha256 FROM series AS s WHERE s.id IN `+scope+` ORDER BY s.id`, []any{arg},
		func(row Row) error {
			var id tenant.SeriesIdentity
			var sum []byte
			err := row.Scan(&id.ID, &sum)
			id.Manifest = ToSHA256(sum)
			p.Series = append(p.Series, id)
			return err
		}); err != nil {
		return p, err
	}
	// The senders it was sent to: the send jobs' series that answered any of
	// it sent. One instance is in its series, and the jobs count a series'
	// instances, not which: its series' senders are those it may have
	// reached.
	// #nosec G202 -- the scope is a constant of resolveTarget; values are parameters.
	err = tx.Query(ctx, `SELECT j.sender, sum(js.sent), max(j.state_at) FROM job_series AS js JOIN jobs AS j ON j.id = js.job_id
		WHERE j.kind = 'send' AND js.sent > 0 AND js.series_id IN `+scope+` GROUP BY j.sender ORDER BY j.sender`, []any{arg},
		func(row Row) error {
			var pc tenant.PeerCopy
			var at DBTime
			err := row.Scan(&pc.Sender, &pc.Instances, &at)
			pc.LastSend = at.T
			p.SentTo = append(p.SentTo, pc)
			return err
		})
	if err != nil {
		return p, err
	}
	// The jobs not ended that name its patient, and its study and series
	// when they name one. A job over the whole tenant may reach it too, but
	// is only counted: such jobs start and end all the time, and the token
	// is of what the delete takes, not of the tenant's traffic.
	t := target
	err = tx.Query(ctx, `SELECT id FROM jobs WHERE `+k.D.NotEnded+` AND kind IN ('send', 'deid', 'scrub')
		AND patient_label = ?
		AND (study_label = '' OR ? = '' OR study_label = ?)
		AND (series_label = '' OR ? = '' OR series_label = ?)
		ORDER BY created DESC, id DESC`, []any{t.Patient, t.Study, t.Study, t.Series, t.Series}, func(row Row) error {
		var id string
		if err := row.Scan(&id); err != nil {
			return err
		}
		if len(p.Jobs) < tenant.MaxPreviewJobs {
			p.Jobs = append(p.Jobs, id)
		} else {
			p.JobsNotListed++
		}
		return nil
	})
	if err != nil {
		return p, err
	}
	if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE `+k.D.NotEnded+` AND kind IN ('send', 'deid', 'scrub')
		AND patient_label = ''`, nil, &p.TenantJobs); err != nil {
		return p, err
	}
	if err := k.previewClears(ctx, tx, r, target, &p); err != nil {
		return p, err
	}
	if err := k.previewRetention(ctx, tx, r, target, &p); err != nil {
		return p, err
	}
	if p.BlockedBy, err = overlapping(ctx, tx, target.Path(), "", false); err != nil {
		return p, err
	}
	p.Confirm = tenant.DeleteConfirm(p)
	return p, nil
}

// previewClears counts what the purge of a delete of r clears besides its
// objects (ClearWithdrawn), as the catalog holds it now, and the patient
// labels held after.
func (k Sending) previewClears(ctx context.Context, tx SendingTx, r targetRows, target tenant.CorrectionTarget, p *tenant.DeletePreview) error {
	var labels []string
	if r.level == corr.LevelPatient {
		var err error
		if labels, err = patientLabels(ctx, tx, target.Patient, ""); err != nil {
			return err
		}
		p.HeldAfterPurge = labels
	}
	scope, arg := r.seriesScope()
	var where string
	args := []any{}
	switch {
	case r.instance != nil:
		where, args = `q.sop_instance_uid = ?`, append(args, r.instance.uid)
	case r.level == corr.LevelSeries:
		where, args = `q.series_uid IN (SELECT s.series_uid FROM series AS s WHERE s.id IN `+scope+`)`, append(args, arg)
	default:
		where, args = `q.study_uid IN (SELECT s.study_uid FROM series AS s WHERE s.id IN `+scope+`)`, append(args, arg)
	}
	labelWhere := ""
	for i, l := range labels {
		if i == 0 {
			labelWhere = `?`
		} else {
			labelWhere += `, ?`
		}
		args = append(args, l)
	}
	if labelWhere != "" {
		where = `(` + where + ` OR q.reception_id IN (SELECT r.id FROM receptions AS r WHERE r.patient_label IN (` + labelWhere + `)))`
	}
	// #nosec G202 -- every fragment is a constant; values are parameters.
	if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM quarantine AS q WHERE `+where+` AND NOT EXISTS
		(SELECT 1 FROM receptions AS rr WHERE rr.id = q.reception_id AND rr.ended = ?)`, append(args, k.D.Bool(false)), &p.Quarantined); err != nil {
		return err
	}
	if r.level != corr.LevelPatient && r.level != corr.LevelStudy {
		return nil
	}
	rargs := []any{k.D.Bool(true), arg}
	rwhere := `r.study_uid IN (SELECT s.study_uid FROM series AS s WHERE s.id IN ` + scope + `)`
	if labelWhere != "" {
		rwhere = `(` + rwhere + ` OR r.patient_label IN (` + labelWhere + `))`
		for _, l := range labels {
			rargs = append(rargs, l)
		}
	}
	// #nosec G202 -- as above.
	_, err := tx.QueryRow(ctx, `SELECT count(*) FROM receptions AS r WHERE r.ended = ? AND `+rwhere, rargs, &p.Receptions)
	return err
}

// PreviewDelete implements tenant.Corrections.
func (k Sending) PreviewDelete(ctx context.Context, target tenant.CorrectionTarget, now time.Time) (tenant.DeletePreview, error) {
	if err := target.Validate(); err != nil {
		return tenant.DeletePreview{}, err
	}
	if err := master.ValidateTime("preview time", now); err != nil {
		return tenant.DeletePreview{}, err
	}
	var out tenant.DeletePreview
	err := k.Host.Read(ctx, "the delete cannot be previewed", func(tx SendingTx) error {
		var err error
		out, err = k.previewIn(ctx, tx, target, now)
		return err
	})
	return out, err
}
