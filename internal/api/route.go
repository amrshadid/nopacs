// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// routeService is RouteService: each receiver's routing rule set versions,
// kept by the tenant's store (tenant.Routing), what they decide for a file,
// a dry run over a receiver's latest studies, and each rule's hits.
type routeService struct{ c *core }

var _ nopacsv1connect.RouteServiceHandler = routeService{}

// detailActivate is the audit detail of whether a new version was
// activated.
const detailActivate = "activate"

// CreateRuleSet stores a receiver's next rule set version and, when asked,
// points the receiver at it, under the checks of a receiver's change.
func (s routeService) CreateRuleSet(ctx context.Context, req *v1.CreateRuleSetRequest) (*v1.CreateRuleSetResponse, error) {
	return racing(ctx, req.GetIdempotencyKey(), req, s.serveCreateRuleSet)
}

// serveCreateRuleSet serves CreateRuleSet once; racing serves it again after a
// race lost to another request with its idempotency key.
func (s routeService) serveCreateRuleSet(ctx context.Context, req *v1.CreateRuleSetRequest) (*v1.CreateRuleSetResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.RouteServiceCreateRuleSetProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), map[string]string{detailActivate: strconv.FormatBool(req.GetActivate())})
	if err != nil {
		return nil, err
	}
	if err := itemName("receiver", req.GetReceiver()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	// A request sent again with its idempotency key is answered the
	// version the first made, so a retry makes no second version of the
	// same rules.
	var first string
	if d, first, err = c.keyedCreate(ctx, d, st, req, req.GetIdempotencyKey(), false); err != nil {
		return nil, c.failIn(d, st, err)
	} else if first != "" {
		out, err := c.repeatedRuleSet(ctx, p, first)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		c.record(d, st, master.OutcomeDone, "", repeatFacts(first))
		return out, nil
	}
	rs, err := ruleSetValues("rule_set", req.GetReceiver(), req.GetRuleSet())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	defaceMarks, err := c.checkRuleSetDeface(ctx, d, p, &rs, true)
	if fault.KindOf(err) == fault.Denied {
		return nil, c.markRefused(d, req.GetTenant(), err)
	} else if err != nil {
		return nil, c.failIn(d, st, err)
	}
	facts := access.Facts{Details: map[string]string{detailActivate: strconv.FormatBool(req.GetActivate())}}
	if ruleSetNames(rs) {
		rcv, err := lookupReceiver(ctx, p, req.GetReceiver())
		if err != nil {
			return nil, c.failWith(d, st, facts, err)
		}
		identifying, err := checkRuleSetLabels(d, rcv, rs, req.GetAllowIdentifyingLabels())
		if fault.KindOf(err) == fault.Denied {
			return nil, c.markRefused(d, req.GetTenant(), err)
		} else if err != nil {
			return nil, c.failWith(d, st, facts, err)
		}
		facts.Details = withIdentifyingLabels(facts.Details, identifying)
	}
	if req.GetActivate() {
		// Under the lock a change of a receiver's de-identification takes,
		// so the profile the destination profiles are judged against is
		// the one the receiver has when the version runs.
		c.places.Lock()
		defer c.places.Unlock()
		rcv, err := lookupReceiver(ctx, p, req.GetReceiver())
		if err != nil {
			return nil, c.failWith(d, st, facts, err)
		}
		if err := c.checkRuleSetProfiles(ctx, p, rcv, rs); err != nil {
			return nil, c.layerFail(d, st, facts, err)
		}
		forced, err := c.checkRuleSetChangeControl(ctx, p, rcv, rs, true, req.GetForce(), req.GetForceReason())
		if err != nil {
			return nil, c.failWith(d, st, facts, err)
		}
		maps.Copy(facts.Details, forced.Details)
	} else if _, err := c.checkRuleSetChangeControl(ctx, p, tenant.Receiver{}, tenant.RuleSet{}, false, req.GetForce(), req.GetForceReason()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := p.CreateRuleSet(ctx, rs, req.GetActivate(), c.now(), changeEntry(d, facts), c.ruleDefaceGuard(d, defaceMarks))
	if err != nil {
		return nil, c.failWith(d, st, facts, fieldOf("rule_set", err))
	}
	if req.GetActivate() {
		c.receiversChanged(req.GetTenant())
		return &v1.CreateRuleSetResponse{RuleSet: ruleSetMessage(out, out.Version)}, nil
	}
	return &v1.CreateRuleSetResponse{RuleSet: ruleSetMessage(out, 0)}, nil
}

// repeatedRuleSet answers a repeated CreateRuleSet with the version the
// first made, named by its entry's object, "receiver@version", and the
// receiver's active version now.
func (c *core) repeatedRuleSet(ctx context.Context, p tenant.Pipeline, first string) (*v1.CreateRuleSetResponse, error) {
	receiver, version, ok := strings.Cut(first, "@")
	n, err := strconv.ParseInt(version, 10, 32)
	if !ok || err != nil {
		return nil, fault.New(fault.Internal, "the version an earlier request made cannot be read")
	}
	active, err := activeVersion(ctx, p, receiver)
	if err != nil {
		return nil, err
	}
	rs, err := p.RuleSet(ctx, receiver, int32(n))
	if err != nil {
		return nil, err
	}
	return &v1.CreateRuleSetResponse{RuleSet: ruleSetMessage(rs, active)}, nil
}

// layerFail is failWith, the refusal of a destination profile that loosens
// a layer below it carrying its problems (problemsError).
func (c *core) layerFail(d access.Decision, st tenant.Store, facts access.Facts, err error) error {
	out := c.failWith(d, st, facts, err)
	var lr *layerRefusal
	if errors.As(err, &lr) {
		return problemsError(out, lr.problems)
	}
	return out
}

// activeVersion returns the version the receiver runs, 0 for none.
func activeVersion(ctx context.Context, p tenant.Pipeline, receiver string) (int32, error) {
	r, err := lookupReceiver(ctx, p, receiver)
	if err != nil {
		return 0, err
	}
	return r.Routing.Version, nil
}

// GetRuleSet answers one version of a receiver's rule set, or the one it
// runs.
func (s routeService) GetRuleSet(ctx context.Context, req *v1.GetRuleSetRequest) (*v1.GetRuleSetResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.RouteServiceGetRuleSetProcedure)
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
	if err := ruleVersion("version", req.GetVersion()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	active, err := activeVersion(ctx, p, req.GetReceiver())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	rs, err := p.RuleSet(ctx, req.GetReceiver(), req.GetVersion())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.done(d, st)
	return &v1.GetRuleSetResponse{RuleSet: ruleSetMessage(rs, active)}, nil
}

// ListRuleSets answers a page of a receiver's versions, the newest first.
func (s routeService) ListRuleSets(ctx context.Context, req *v1.ListRuleSetsRequest) (*v1.ListRuleSetsResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.RouteServiceListRuleSetsProcedure)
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
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	// A receiver removed keeps its versions, which still read: the active
	// one is then none.
	active, err := activeVersion(ctx, p, req.GetReceiver())
	if err != nil && fault.KindOf(err) != fault.NotFound {
		return nil, c.failIn(d, st, err)
	}
	items, next, err := p.ListRuleSets(ctx, req.GetReceiver(), page)
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	c.done(d, st)
	out := &v1.ListRuleSetsResponse{NextPageToken: next}
	for _, rs := range items {
		out.RuleSets = append(out.RuleSets, ruleSetMessage(rs, active))
	}
	return out, nil
}

// ActivateRuleSet points a receiver at one of its versions, or at none.
func (s routeService) ActivateRuleSet(ctx context.Context, req *v1.ActivateRuleSetRequest) (*v1.ActivateRuleSetResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.RouteServiceActivateRuleSetProcedure)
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
	if err := ruleVersion("version", req.GetVersion()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.places.Lock()
	defer c.places.Unlock()
	var forced access.Facts
	defaceMarks := false
	if req.GetVersion() != 0 {
		rcv, err := lookupReceiver(ctx, p, req.GetReceiver())
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		rs, err := p.RuleSet(ctx, req.GetReceiver(), req.GetVersion())
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		if err := c.checkRuleSetProfiles(ctx, p, rcv, rs); err != nil {
			return nil, c.layerFail(d, st, access.Facts{}, err)
		}
		if defaceMarks, err = c.checkRuleSetDeface(ctx, d, p, &rs, false); fault.KindOf(err) == fault.Denied {
			return nil, c.markRefused(d, req.GetTenant(), err)
		} else if err != nil {
			return nil, c.failIn(d, st, err)
		}
		identifying, err := checkRuleSetLabels(d, rcv, rs, req.GetAllowIdentifyingLabels())
		if fault.KindOf(err) == fault.Denied {
			return nil, c.markRefused(d, req.GetTenant(), err)
		} else if err != nil {
			return nil, c.failIn(d, st, err)
		}
		forced, err = c.checkRuleSetChangeControl(ctx, p, rcv, rs, true, req.GetForce(), req.GetForceReason())
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		forced.Details = withIdentifyingLabels(forced.Details, identifying)
	} else if _, err := c.checkRuleSetChangeControl(ctx, p, tenant.Receiver{}, tenant.RuleSet{}, false, req.GetForce(), req.GetForceReason()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := p.ActivateRuleSet(ctx, req.GetReceiver(), req.GetVersion(), c.now(), changeEntry(d, forced), c.ruleDefaceGuard(d, defaceMarks))
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.receiversChanged(req.GetTenant())
	resp := &v1.ActivateRuleSetResponse{}
	if out.Version != 0 {
		resp.RuleSet = ruleSetMessage(out, out.Version)
	}
	return resp, nil
}

// GetRouteHits answers how many receptions each rule of a receiver routed and
// how many files each discard rule dropped, or what the discard rules dropped
// of one study.
func (s routeService) GetRouteHits(ctx context.Context, req *v1.GetRouteHitsRequest) (*v1.GetRouteHitsResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.RouteServiceGetRouteHitsProcedure)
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
	if err := ruleVersion("version", req.GetVersion()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	hits, err := routeHits(ctx, st, p, req)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.done(d, st)
	// A receiver that archives as received counts receptions a masked key's
	// reads leave out while the mask is off; one that cannot be read is
	// taken as one, as the rule fails closed.
	withheld := false
	if c.maskedTotals(ctx, d, st) {
		r, err := p.Receiver(ctx, req.GetReceiver())
		withheld = err != nil || !r.Deidentifies()
	}
	out := &v1.GetRouteHitsResponse{}
	for _, h := range hits {
		m := hitMessage(h)
		if withheld {
			m.Receptions, m.Series, m.CountsWithheld = 0, 0, true
			m.Files, m.Bytes, m.Studies, m.UnjudgedFiles = 0, 0, 0, 0
		}
		out.Hits = append(out.Hits, m)
	}
	return out, nil
}

// routeHits reads the hits a request asks for: of every rule of the receiver,
// or of its discard rules over the one study its labels name.
func routeHits(ctx context.Context, st tenant.Store, p tenant.Pipeline, req *v1.GetRouteHitsRequest) ([]tenant.RouteHit, error) {
	if req.GetPatientLabel() == "" && req.GetStudyLabel() == "" {
		return p.RouteHits(ctx, req.GetReceiver(), req.GetVersion())
	}
	path := label.Path{Patient: req.GetPatientLabel(), Study: req.GetStudyLabel()}
	if err := tenant.ValidateLabel("patient", path.Patient); err != nil {
		return nil, fieldOf("patient_label", err)
	}
	if err := tenant.ValidateLabel("study", path.Study); err != nil {
		return nil, fieldOf("study_label", err)
	}
	study, err := p.CatalogStudy(ctx, path.Patient, path.Study)
	if err != nil {
		return nil, relabeled(ctx, st, path, err)
	}
	hits, err := p.StudyDiscards(ctx, req.GetReceiver(), study.StudyUID)
	if v := req.GetVersion(); v != 0 {
		hits = slices.DeleteFunc(hits, func(h tenant.RouteHit) bool { return h.Version != v })
	}
	return hits, err
}
