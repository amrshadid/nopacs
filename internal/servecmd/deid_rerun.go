// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/correct"
	"github.com/amrshadid/nopacs/internal/deidjob"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// rerunMethod is the method of the audit entry of each new revision a
// profile re-run publishes, written as the server's in the name of the key
// that made the job.
const rerunMethod = "correction.profile_rerun"

// pixelRerunMethod is the method of the audit entry of each new revision a
// pixel re-run publishes: an image blanked again by the tenant's templates.
const pixelRerunMethod = "correction.pixel_rerun"

// reviseWords returns the audit method and the correction's reason of a
// re-run's revision: a pixel re-run says it blanked pixels under the version
// the instance already had, a profile re-run that it ran a newer version.
func reviseWords(rv deidjob.Revision) (method, reason string) {
	if rv.Pixels {
		return pixelRerunMethod, "pixel re-run under " + rv.Profile.String() + " (job " + rv.JobID + ")"
	}
	return rerunMethod, "profile re-run " + rv.Profile.String() + " (job " + rv.JobID + ")"
}

// deidRevisions returns what publishes the new revisions of a profile
// re-run on the tenant named name: the corrections engine's own edit path
// (correct.Engine.Revise, and ReviseSeries for a series' batch), never a
// second one. st is the database as the
// registry answered it, by which the engines know the tenant's engine.
func (w *tenantWork) deidRevisions(ctx context.Context, name string, st tenant.Store) (deidjob.Reviser, func(), error) {
	es := w.engines.Load()
	if es == nil {
		return nil, nil, fault.New(fault.Unavailable, "the corrections engines are not ready")
	}
	e, release, err := es.Use(ctx, name, st)
	if err != nil {
		return nil, nil, err
	}
	return &profileReviser{w: w, e: e, tenant: name}, release, nil
}

// profileReviser publishes a re-run's revisions through a tenant's
// corrections engine, each in the name of the key that made the job and
// guarded by that key's role as a batch delete's are.
type profileReviser struct {
	w      *tenantWork
	e      *correct.Engine
	tenant string
}

// A profileReviser publishes a series' revisions together.
var _ deidjob.SeriesReviser = (*profileReviser)(nil)

// Revise implements deidjob.Reviser.
func (r *profileReviser) Revise(ctx context.Context, rv deidjob.Revision) error {
	guard, err := r.w.keyGuard(ctx, r.tenant, rv.KeyID)
	if err != nil {
		return err
	}
	now := r.w.now()
	method, reason := reviseWords(rv)
	audit := serverAudit(r.tenant, method, rv.JobID, now)
	audit.Details = map[string]string{"job": rv.JobID, "profile": rv.Profile.String(),
		"target": strings.Join(nonEmpty(rv.Target.Patient, rv.Target.Study, rv.Target.Series), "/")}
	if rv.KeyID != "" {
		audit.Details["key"] = rv.KeyID
	}
	values := make([]correct.EditChange, len(rv.Catalog))
	for i, c := range rv.Catalog {
		values[i] = correct.EditChange{Tag: c.Tag, Value: c.Value}
	}
	_, err = r.e.Revise(ctx, correct.ReviseRequest{Target: rv.Target, OldSHA256: rv.OldSHA256, File: rv.File, Profile: rv.Profile, Values: values,
		ProfileSHA256: rv.ProfileSHA256, Base: rv.Base, Unnamed: rv.Unnamed, UnnamedOver: rv.UnnamedOver, KeepLine: rv.Pixels,
		Reason: reason, KeyID: rv.KeyID, Audit: audit, Guard: guard})
	var refused *correct.KeyRefused
	if errors.As(err, &refused) {
		return deidjob.ErrKeyRefused
	}
	return err
}

// ReviseSeries implements deidjob.SeriesReviser: the revisions of one
// series published as one correction (correct.Engine.ReviseSeries), with
// one audit entry naming the series, the catalog values those of the last
// revision that changes any, as one by one the last publish would leave
// them.
func (r *profileReviser) ReviseSeries(ctx context.Context, rs []deidjob.Revision) error {
	if len(rs) == 0 {
		return nil
	}
	first := rs[0]
	guard, err := r.w.keyGuard(ctx, r.tenant, first.KeyID)
	if err != nil {
		return err
	}
	now := r.w.now()
	method, reason := reviseWords(first)
	target := first.Target
	target.Instance = ""
	audit := serverAudit(r.tenant, method, first.JobID, now)
	audit.Details = map[string]string{"job": first.JobID, "profile": first.Profile.String(),
		"target": strings.Join(nonEmpty(target.Patient, target.Study, target.Series), "/"), "instances": strconv.Itoa(len(rs))}
	if first.KeyID != "" {
		audit.Details["key"] = first.KeyID
	}
	items := make([]correct.ReviseItem, len(rs))
	var values []correct.EditChange
	for i, rv := range rs {
		if rv.Target.Patient != target.Patient || rv.Target.Study != target.Study || rv.Target.Series != target.Series ||
			rv.JobID != first.JobID || rv.KeyID != first.KeyID || rv.Pixels != first.Pixels {
			return fault.New(fault.Invalid, "a batch of revisions is of one series, one job and one kind")
		}
		items[i] = correct.ReviseItem{Instance: rv.Target.Instance, OldSHA256: rv.OldSHA256, File: rv.File, Profile: rv.Profile,
			ProfileSHA256: rv.ProfileSHA256, Base: rv.Base, Unnamed: rv.Unnamed, UnnamedOver: rv.UnnamedOver, KeepLine: rv.Pixels}
		if len(rv.Catalog) > 0 {
			values = make([]correct.EditChange, len(rv.Catalog))
			for j, c := range rv.Catalog {
				values[j] = correct.EditChange{Tag: c.Tag, Value: c.Value}
			}
		}
	}
	_, err = r.e.ReviseSeries(ctx, correct.ReviseSeriesRequest{Target: target, Items: items, Values: values,
		Reason: reason, KeyID: first.KeyID, Audit: audit, Guard: guard})
	var refused *correct.KeyRefused
	if errors.As(err, &refused) {
		return deidjob.ErrKeyRefused
	}
	return err
}
