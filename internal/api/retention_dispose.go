// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// disposeTokenPrefix starts every token a disposal's preview answers, so
// a token of another kind (a delete's, a switch's) is told apart at once.
const disposeTokenPrefix = "k1."

// disposeMACLength is how many bytes of the HMAC-SHA-256 a disposal's
// token keeps: 128 bits, as RFC 2104 5 allows a truncated MAC, so the token
// stays within the contract's 128 bytes.
const disposeMACLength = 16

// keyedDisposeConfirm wraps the store's disposal token in a MAC under the
// installation's confirm key, so only this server makes a token a disposal
// takes: the store's token is a digest a client could compute from what
// the preview shows. The store's token stays readable inside it, so a
// disposal sent again after its job deleted the studies (when no preview
// would list them any more) still finds the job its token made.
func keyedDisposeConfirm(key *secret.DerivedKey, token string) (string, error) {
	mac, err := key.MAC([]byte(token))
	if err != nil {
		return "", err
	}
	return disposeTokenPrefix + token + "." + base64.RawURLEncoding.EncodeToString(mac[:disposeMACLength]), nil
}

// unkeyDisposeConfirm returns the store's token inside a token
// keyedDisposeConfirm made, or a precondition failure for any other.
func unkeyDisposeConfirm(key *secret.DerivedKey, keyed string) (string, error) {
	bad := precondition("the confirm token is not one this server's preview of a disposal gave")
	rest, ok := strings.CutPrefix(keyed, disposeTokenPrefix)
	i := strings.LastIndexByte(rest, '.')
	if !ok || i < 0 {
		return "", bad
	}
	token, got := rest[:i], rest[i+1:]
	if _, _, ok := tenant.DisposeConfirmParts(token); !ok {
		return "", bad
	}
	mac, err := key.MAC([]byte(token))
	if err != nil {
		return "", err
	}
	want := base64.RawURLEncoding.EncodeToString(mac[:disposeMACLength])
	if !hmac.Equal([]byte(got), []byte(want)) {
		return "", bad
	}
	return token, nil
}

// confirmKey derives the installation's key for confirm tokens.
func (c *core) confirmKey() (*secret.DerivedKey, error) {
	return c.keys.Derive(secret.ConfirmToken)
}

// disposalMessage returns a disposal's preview as the contract writes it.
func disposalMessage(p tenant.DisposalPreview, confirm string) *v1.DisposalPreview {
	m := &v1.DisposalPreview{Rule: p.Rule, StudiesNotListed: p.NotListed, StudiesHeld: p.Held, Counts: correctionCounts(p.Counts),
		Confirm: confirm, Studies: make([]*v1.DueStudy, 0, len(p.Studies))}
	for _, s := range p.Studies {
		m.Studies = append(m.Studies, dueMessage(s))
	}
	return m
}

// checkDispose returns the Invalid error of a disposal request, and the
// most studies its preview lists.
func checkDispose(req *v1.DisposeRequest) (int, error) {
	if err := itemName("rule", req.GetRule()); err != nil {
		return 0, err
	}
	if err := tenant.ValidateUndoReason(req.GetReason()); err != nil {
		return 0, fieldOf("reason", err)
	}
	switch {
	case req.GetValidateOnly() && req.GetConfirm() != "":
		return 0, invalid("confirm", "is empty with validate_only")
	case !req.GetValidateOnly() && req.GetConfirm() == "":
		return 0, invalid("confirm", "is the confirm token of a preview (validate_only) of the same rule")
	case len(req.GetConfirm()) > tenant.MaxConfirmLength:
		return 0, invalid("confirm", "is at most 128 bytes")
	case req.GetMaxStudies() < 0 || req.GetMaxStudies() > tenant.MaxDisposeStudies:
		return 0, invalid("max_studies", "is 0 to 1000; 0 asks for 100")
	}
	limit := int(req.GetMaxStudies())
	if limit == 0 {
		limit = tenant.DefaultDisposeStudies
	}
	return limit, nil
}

// Dispose answers a disposal's preview and its token, or queues the
// dispose job a token was given for; a token used already answers its job.
func (s retentionService) Dispose(ctx context.Context, req *v1.DisposeRequest) (*v1.DisposeResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.RetentionServiceDisposeProcedure)
	if err != nil {
		return nil, err
	}
	facts := access.Facts{Details: map[string]string{detailValidateOnly: strconv.FormatBool(req.GetValidateOnly())}}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), facts.Details)
	if err != nil {
		return nil, err
	}
	limit, err := checkDispose(req)
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	facts.Details[detailReason] = req.GetReason()
	dp, err := disposal(st)
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	key, err := c.confirmKey()
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	chosen, err := chosenStudies(ctx, p, req.GetStudies(), req.GetValidateOnly())
	if err != nil && !req.GetValidateOnly() && fault.KindOf(err) == fault.NotFound {
		// A disposal sent again after its job deleted the studies finds
		// no study by an id any more; its token alone finds the job it
		// made, and a token not yet used is refused as matching nothing.
		chosen, err = nil, nil
	}
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	facts.Details[detailChosen] = strconv.Itoa(len(chosen))
	if len(chosen) > 0 {
		most, err := c.maxPerPass(ctx, st)
		if err != nil {
			return nil, c.failWith(d, st, facts, err)
		}
		if len(chosen) > most {
			return nil, c.failWith(d, st, facts, precondition("more studies are chosen than the tenant's retention.max-per-pass, "+strconv.Itoa(most)))
		}
	}
	if req.GetValidateOnly() {
		most, err := c.maxPerPass(ctx, st)
		if err != nil {
			return nil, c.failWith(d, st, facts, err)
		}
		if limit > most && len(chosen) == 0 {
			return nil, c.failWith(d, st, facts, invalid("max_studies", "is no more than the tenant's retention.max-per-pass, "+strconv.Itoa(most)))
		}
		var pv tenant.DisposalPreview
		if len(chosen) > 0 {
			pv, err = dp.PreviewChosenDisposal(ctx, req.GetRule(), chosen, c.now())
		} else {
			pv, err = dp.PreviewDisposal(ctx, req.GetRule(), limit, c.now())
		}
		if err != nil {
			return nil, c.failWith(d, st, facts, ruleError(err))
		}
		keyed, err := keyedDisposeConfirm(key, pv.Confirm)
		if err != nil {
			return nil, c.failWith(d, st, facts, err)
		}
		facts.Details[detailStudies] = strconv.Itoa(len(pv.Studies))
		c.record(d, st, master.OutcomeDone, "", facts)
		return &v1.DisposeResponse{Preview: disposalMessage(pv, keyed)}, nil
	}
	token, err := unkeyDisposeConfirm(key, req.GetConfirm())
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	id := c.newID()
	if master.ValidateID("job id", id) != nil {
		return nil, c.failWith(d, st, facts, fault.New(fault.Internal, "api: the id source made a job id that is not valid"))
	}
	facts.Details[detailJob] = id
	job, pv, _, err := dp.QueueDispose(ctx, tenant.DisposeQueue{ID: id, Rule: req.GetRule(), Reason: req.GetReason(), Confirm: token,
		KeyID: callerKeyID(d), Studies: chosen, Now: c.now()}, changeEntry(d, facts), c.roleGuard(d, master.RoleAdmin))
	if err != nil {
		return nil, c.failWith(d, st, facts, ruleError(err))
	}
	return &v1.DisposeResponse{Preview: disposalMessage(pv, ""), Job: c.newJobViews(d, p, req.GetTenant()).message(ctx, job)}, nil
}
