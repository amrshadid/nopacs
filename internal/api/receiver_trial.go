// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/deidjob"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ChangeTrials tries a profile version over what a receiver last received
// (deidjob.Supervisor.TryChange). Config.SenderHealths may implement it, as
// it does SenderChanges; a server that does not answers a trial as
// unavailable.
type ChangeTrials interface {
	// TryChange runs the version over the first file of each series of the
	// receiver's newest studies and returns the counts.
	TryChange(ctx context.Context, tenantName string, t deidjob.ChangeTrial) (deidjob.ChangeTrialResult, error)
}

// detailForced and the details after it name, in the audit entry of a change
// of a receiver's profile, that the change was forced past change control.
const (
	detailForced      = "forced"
	detailForceReason = "force_reason"
	detailTrial       = "trial"
)

// TryReceiverProfile tries a profile version over what a receiver last
// received and records the result (receiver.proto, TryReceiverProfile).
func (s receiverService) TryReceiverProfile(ctx context.Context, req *v1.TryReceiverProfileRequest) (*v1.TryReceiverProfileResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.ReceiverServiceTryReceiverProfileProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := itemName("receiver", req.GetReceiver()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := profileName("profile", req.GetProfile()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if req.GetProfileVersion() < 0 {
		return nil, c.failIn(d, st, invalid("profile_version", "is 0 (the latest) or more"))
	}
	trials, ok := c.senders.(ChangeTrials)
	rec, rok := p.(tenant.ProfileTrials)
	if !ok || !rok {
		return nil, c.failIn(d, st, fault.New(fault.Unavailable, "this server tries no profile version over a receiver's receptions"))
	}
	if _, err := lookupReceiver(ctx, p, req.GetReceiver()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	profiles, err := profilesOf(st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	v, err := readVersion(ctx, profiles, req.GetProfile(), req.GetProfileVersion())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	studies, err := c.values().OnTenant(st).ChangeTrialStudies(ctx)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	got, err := trials.TryChange(ctx, req.GetTenant(), deidjob.ChangeTrial{Receiver: req.GetReceiver(), Profile: v.Ref(), Studies: studies})
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	now := c.now()
	facts := access.Facts{Object: req.GetReceiver(), Details: map[string]string{detailProfile: v.Ref().String(),
		"studies": strconv.FormatInt(got.Studies, 10), "files": strconv.FormatInt(got.Files, 10),
		"changed": strconv.FormatInt(got.Changed, 10), "held": strconv.FormatInt(got.Held, 10)}}
	err = rec.RecordProfileTrial(ctx, tenant.ProfileTrial{Receiver: req.GetReceiver(), Profile: v.Ref(), Tried: now, KeyID: callerKeyID(d),
		Studies: got.Studies, Files: got.Files, Changed: got.Changed, Held: got.Held}, changeEntry(d, facts), c.adminGuard(d))
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	out := &v1.TryReceiverProfileResponse{Profile: v.Name, ProfileVersion: v.Version, Tried: timestamppb.New(now), Studies: got.Studies,
		Files: got.Files, Changed: got.Changed, Held: got.Held, Unchanged: got.Unchanged, Skipped: got.Skipped}
	for _, e := range got.Elements {
		out.Elements = append(out.Elements, &v1.ChangeElement{Tag: e.Tag, Action: e.Action, Files: e.Files})
	}
	for _, h := range got.Holds {
		out.Holds = append(out.Holds, &v1.ChangeHold{Reason: h.Reason, Files: h.Files})
	}
	return out, nil
}

// checkChangeControl judges a change of a receiver's profile against change
// control (changeControl): the receiver is pointed at another profile
// version, or given its first, only when that version was tried over its last
// receptions. A change that is no change of the receiver's profile, or that
// makes the receiver archive as received, is not judged, and may not carry a
// force.
func (c *core) checkChangeControl(ctx context.Context, p tenant.Pipeline, stored, result tenant.Receiver, profileChanged bool,
	req *v1.UpdateReceiverRequest) (access.Facts, error) {
	if !profileChanged || !result.Deidentifies() || result.Profile == stored.Profile {
		if req.GetForce() || req.GetForceReason() != "" {
			return access.Facts{}, invalid("force", "applies only to a change of the receiver's profile to a profile version")
		}
		return access.Facts{}, nil
	}
	return c.changeControl(ctx, p, result.Name, []tenant.ProfileRef{result.Profile}, req.GetForce(), req.GetForceReason())
}

// checkRuleSetChangeControl judges activating rs on the receiver rcv: each
// profile version an archive rule names that the receiver does not already
// run (its own profile, or an archive rule of the rule set it runs now) is
// pointed at, so it needs a trial as a change of the receiver's profile does.
// Without an activation a force is refused.
func (c *core) checkRuleSetChangeControl(ctx context.Context, p tenant.Pipeline, rcv tenant.Receiver, rs tenant.RuleSet, activating bool,
	force bool, reason string) (access.Facts, error) {
	if !activating {
		if force || reason != "" {
			return access.Facts{}, invalid("force", "applies only when a rule set is activated")
		}
		return access.Facts{}, nil
	}
	running := map[tenant.ProfileRef]bool{}
	if rcv.Deidentifies() {
		running[rcv.Profile] = true
	}
	if rcv.Routing.Version != 0 {
		cur, err := p.RuleSet(ctx, rcv.Name, rcv.Routing.Version)
		if err != nil && fault.KindOf(err) != fault.NotFound {
			return access.Facts{}, err
		}
		for _, a := range cur.Archive {
			running[a.Profile] = true
		}
	}
	var refs []tenant.ProfileRef
	for _, a := range rs.Archive {
		if !a.Profile.IsZero() && !running[a.Profile] && !slices.Contains(refs, a.Profile) {
			refs = append(refs, a.Profile)
		}
	}
	if len(refs) == 0 {
		if force || reason != "" {
			return access.Facts{}, invalid("force", "applies only to a rule set that names a profile version the receiver does not run")
		}
		return access.Facts{}, nil
	}
	return c.changeControl(ctx, p, rcv.Name, refs, force, reason)
}

// messageMaskedNewProfile refuses a masked key a new receiver whose profile
// version no person has put in force or tried.
const messageMaskedNewProfile = "a masked key may add a receiver only with the tenant's base profile, a profile version another of its receivers " +
	"de-identifies with now, or one a person's trial passed (TryReceiverProfile); a person adds a receiver with any other version"

// maskedNewProfile judges the profile version ref that a masked key's new
// receiver would de-identify with. A new receiver has received nothing, so
// no trial can be run over its own receptions, and change control
// (changeControl) never judges an add: without this check a masked key
// could write a version that keeps dates, institutions and accession
// numbers and archive with it, untried. It is accepted only when a person
// already chose what it does to files: it is the tenant's base profile
// (deid.base-profile, set by a person only); another receiver of the tenant
// de-identifies with it, as its profile or by an archive rule of the rule
// set it runs; or a trial over another receiver's receptions passed it (at
// least one file read and none held; TryReceiverProfile is refused to a
// masked key, so every trial is a person's). Otherwise the answer is a
// refusal for the caller.
func (c *core) maskedNewProfile(ctx context.Context, p tenant.Pipeline, ref tenant.ProfileRef) error {
	name, version, ok, err := c.values().OnTenant(p).BaseProfile(ctx)
	if err != nil {
		return err
	}
	if ok && (tenant.ProfileRef{Name: name, Version: version}) == ref {
		return nil
	}
	receivers, err := allReceivers(ctx, p)
	if err != nil {
		return err
	}
	for _, rcv := range receivers {
		if rcv.Deidentifies() && rcv.Profile == ref {
			return nil
		}
		if rcv.Routing.Version == 0 {
			continue
		}
		rs, err := p.RuleSet(ctx, rcv.Name, rcv.Routing.Version)
		if err != nil && fault.KindOf(err) != fault.NotFound {
			return err
		}
		for _, a := range rs.Archive {
			if a.Profile == ref {
				return nil
			}
		}
	}
	if rec, ok := p.(tenant.ProfileTrials); ok {
		for _, rcv := range receivers {
			trial, err := rec.ProfileTrial(ctx, rcv.Name, ref)
			if err != nil && fault.KindOf(err) != fault.NotFound {
				return err
			}
			if err == nil && trial.Files > 0 && trial.Held == 0 {
				return nil
			}
		}
	}
	return fault.New(fault.Denied, messageMaskedNewProfile)
}

// changeControl judges pointing receiver at each profile version of refs: a
// version is accepted only when it was tried for the receiver
// (TryReceiverProfile) with at least one file read and none held. Otherwise
// the change is a precondition failure naming the version and why, unless
// force is set with a reason, which makes it and returns the facts of the
// audit entry: that it was forced, why, and what each trial had found.
func (c *core) changeControl(ctx context.Context, p tenant.Pipeline, receiver string, refs []tenant.ProfileRef, force bool,
	reason string) (access.Facts, error) {
	rec, ok := p.(tenant.ProfileTrials)
	if !ok {
		return access.Facts{}, fault.New(fault.Internal, "api: the tenant's store keeps no profile trials")
	}
	var whys, names []string
	var refusal string
	for _, ref := range refs {
		trial, err := rec.ProfileTrial(ctx, receiver, ref)
		why := ""
		switch {
		case fault.KindOf(err) == fault.NotFound:
			why = "untried"
			refusal = "the profile version " + ref.String() + " was not tried over the receiver's last receptions: run TryReceiverProfile, or force the change with a reason"
		case err != nil:
			return access.Facts{}, err
		case trial.Files == 0:
			why = "no_files"
			refusal = "the trial of " + ref.String() + " over the receiver's last receptions read no file, so it shows nothing: try it once the receiver has received data, or force the change with a reason"
		case trial.Held > 0:
			why = "held=" + strconv.FormatInt(trial.Held, 10)
			refusal = "the trial of " + ref.String() + " over the receiver's last receptions found " + strconv.FormatInt(trial.Held, 10) +
				" files it would hold: fix the version, or force the change with a reason"
		}
		if why != "" {
			whys, names = append(whys, ref.String()+":"+why), append(names, ref.String())
		}
	}
	if len(whys) == 0 {
		return access.Facts{}, nil
	}
	if !force {
		return access.Facts{}, fault.New(fault.Precondition, refusal)
	}
	if tenant.ValidateUndoReason(reason) != nil {
		return access.Facts{}, invalid("force_reason", "is required with force: why, 1 to 1,000 characters")
	}
	return access.Facts{Details: map[string]string{detailForced: "true", detailForceReason: clip(reason, 200), detailTrial: clip(strings.Join(whys, ","), 200),
		detailProfile: clip(strings.Join(names, ","), 200)}}, nil
}
