// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"maps"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// deidModeOf returns the mode a request names, and false for UNSPECIFIED
// or a number the contract does not define.
func deidModeOf(m v1.DeidJobMode) (tenant.DeidMode, bool) {
	switch m {
	case v1.DeidJobMode_DEID_JOB_MODE_DRY_RUN:
		return tenant.DeidDryRun, true
	case v1.DeidJobMode_DEID_JOB_MODE_CHECK:
		return tenant.DeidCheck, true
	case v1.DeidJobMode_DEID_JOB_MODE_RERUN:
		return tenant.DeidRerun, true
	case v1.DeidJobMode_DEID_JOB_MODE_RERUN_PREVIEW:
		return tenant.DeidRerunPreview, true
	case v1.DeidJobMode_DEID_JOB_MODE_RERUN_PIXELS:
		return tenant.DeidRerunPixels, true
	}
	return "", false
}

// createDeidJob makes a deid job (job.proto, DeidJob): a dry run of a
// version, the latest when the request names version 0, fixed when the
// job is made; or a check, which names none; or a re-run of a newer version
// over the archive (DEID_JOB_MODE_RERUN) or its preview, which name one
// and need the admin role, never a masked key; or a pixel re-run
// (DEID_JOB_MODE_RERUN_PIXELS), which names none and needs the same. Its
// role, audit and errors are CreateJob's.
func (s jobService) createDeidJob(ctx context.Context, d access.Decision, p tenant.Pipeline, st tenant.Store, req *v1.CreateJobRequest) (*v1.CreateJobResponse, error) {
	c := s.c
	dj := req.GetDeid()
	mode, ok := deidModeOf(dj.GetMode())
	if !ok {
		return nil, c.failIn(d, st, invalid("deid.mode", "is required: DEID_JOB_MODE_DRY_RUN or DEID_JOB_MODE_CHECK"))
	}
	// A pixel re-run rewrites the archive's images, by templates a person
	// chose, in bulk: as a profile re-run, admin on the tenant and never a
	// masked key. The role is held again in the job's own transaction
	// (guard below), so a request that passed a looser check still fails.
	guardRole := master.RoleOperator
	if mode == tenant.DeidRerunPixels {
		if d.Masked() {
			return nil, c.failIn(d, st, fault.New(fault.Denied, access.MessageMaskedWrite))
		}
		guardRole = master.RoleAdmin
	}
	var ref tenant.ProfileRef
	switch {
	case mode.Rerun() && dj.GetProfile() == "":
		return nil, c.failIn(d, st, invalid("deid.profile", "is required: the profile whose newer version the re-run runs"))
	case mode.Revises() && tenant.ValidateUndoReason(dj.GetReason()) != nil:
		return nil, c.failIn(d, st, invalid("deid.reason", "is required for a re-run: why, 1 to 1,000 characters"))
	case !mode.Rerun() && !mode.Revises() && dj.GetReason() != "":
		return nil, c.failIn(d, st, invalid("deid.reason", "is empty unless the job re-runs a profile or the pixels"))
	case mode == tenant.DeidCheck && (dj.GetProfile() != "" || dj.GetProfileVersion() != 0):
		return nil, c.failIn(d, st, invalid("deid.profile", "is empty for a check, which verifies against the version each instance records"))
	case mode == tenant.DeidRerunPixels && (dj.GetProfile() != "" || dj.GetProfileVersion() != 0):
		return nil, c.failIn(d, st, invalid("deid.profile", "is empty for a pixel re-run, which blanks each instance under the version it records"))
	case dj.GetProfile() == "" && dj.GetProfileVersion() != 0:
		return nil, c.failIn(d, st, invalid("deid.profile_version", "is 0 when no profile is named"))
	case dj.GetProfile() != "":
		if err := profileName("deid.profile", dj.GetProfile()); err != nil {
			return nil, c.failIn(d, st, err)
		}
		if dj.GetProfileVersion() < 0 {
			return nil, c.failIn(d, st, invalid("deid.profile_version", "is 0 (the latest) or more"))
		}
		profiles, err := profilesOf(st)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		v, err := readVersion(ctx, profiles, dj.GetProfile(), dj.GetProfileVersion())
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		ref = v.Ref()
		// A re-run's version, like a receiver's, is a layer over the tenant's
		// base: one that would let through more than the base is refused now,
		// not file by file.
		if mode.Rerun() {
			if err := c.checkReceiverBase(ctx, p, "deid.profile", ref); err != nil {
				return nil, c.layerFail(d, st, access.Facts{}, err)
			}
		}
	}
	id := c.newID()
	if master.ValidateID("job id", id) != nil {
		return nil, c.failIn(d, st, fault.New(fault.Internal, "api: the id source made a job id that is not valid"))
	}
	target, err := byID(ctx, p, "deid.id", dj.GetId(), labelsOf(dj.GetPatientLabel(), dj.GetStudyLabel(), dj.GetSeriesLabel()), anyLevel...)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	nj := tenant.NewJob{ID: id, Kind: tenant.JobDeid, Mode: mode, Profile: ref, Created: c.now(),
		Target: tenant.JobTarget{PatientLabel: target.Patient, StudyLabel: target.Study, SeriesLabel: target.Series}}
	if !nj.Target.Whole() {
		if err := nj.Target.Validate(); err != nil {
			return nil, c.failIn(d, st, fieldOf("deid", err))
		}
	}
	if err := nj.Validate(); err != nil {
		return nil, c.failIn(d, st, err)
	}
	facts := access.Facts{Object: id}
	if !ref.IsZero() {
		// The version the job fixed, in place of the name the request gave.
		facts.Details = createJobDetails(req)
		facts.Details[detailProfile] = ref.String()
	}
	if mode.Revises() {
		if facts.Details == nil {
			facts.Details = createJobDetails(req)
		}
		facts.Details["reason"] = clip(dj.GetReason(), 200)
	}
	if req.GetValidateOnly() {
		// Counted as a delete of the target would be previewed; no job is
		// made and no event written.
		cv, err := c.coveredBy(ctx, p, st, tenant.CorrectionTarget{Patient: target.Patient, Study: target.Study, Series: target.Series}, nj.Target.Whole())
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		details := createJobDetails(req)
		maps.Copy(details, facts.Details)
		details[detailValidateOnly] = "true"
		c.recordValidated(d, st, access.Facts{Details: details})
		return &v1.CreateJobResponse{Preview: &v1.JobPreview{Series: cv.Series, Instances: cv.Instances, Bytes: cv.Bytes}}, nil
	}
	out, err := p.CreateJob(ctx, nj, changeEntry(d, facts), c.roleGuard(d, guardRole))
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.sendersChanged(req.GetTenant())
	return &v1.CreateJobResponse{Job: c.newJobViews(d, p, req.GetTenant()).message(ctx, out)}, nil
}
