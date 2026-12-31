// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"
	"strconv"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The bounds of a dry run: the studies asked for by default, and the
// metadata files one run reads at most (one per series), so what one request
// costs is bounded whatever the studies hold. A study past the bound is
// answered unreadable, never judged in part.
const (
	DefaultDryRunStudies = 100
	MaxDryRunSeries      = 20000
)

// DryRunRoutes answers what a rule set would decide for the receiver's
// latest studies beside what routed them.
func (s routeService) DryRunRoutes(ctx context.Context, req *v1.DryRunRoutesRequest) (*v1.DryRunRoutesResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.RouteServiceDryRunRoutesProcedure)
	if err != nil {
		return nil, err
	}
	n := int(req.GetStudies())
	if n == 0 {
		n = DefaultDryRunStudies
	}
	details := map[string]string{detailVersion: strconv.Itoa(int(req.GetVersion())), detailStudies: strconv.Itoa(n)}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), details)
	if err != nil {
		return nil, err
	}
	facts := access.Facts{Details: details}
	fail := func(err error) error { return c.failWith(d, st, facts, err) }
	if err := itemName("receiver", req.GetReceiver()); err != nil {
		return nil, fail(err)
	}
	if err := ruleVersion("version", req.GetVersion()); err != nil {
		return nil, fail(err)
	}
	if n < 1 || n > tenant.MaxDryRunStudies {
		return nil, fail(invalid("studies", "is from 1 to "+strconv.Itoa(tenant.MaxDryRunStudies)+"; 0 asks for "+strconv.Itoa(DefaultDryRunStudies)))
	}
	rc, err := lookupReceiver(ctx, p, req.GetReceiver())
	if err != nil {
		return nil, fail(err)
	}
	rs, err := p.RuleSet(ctx, req.GetReceiver(), req.GetVersion())
	if err != nil {
		return nil, fail(err)
	}
	studies, err := p.RecentStudies(ctx, req.GetReceiver(), n)
	if err != nil {
		return nil, fail(err)
	}
	stores := c.newReadStores(p, req.GetTenant())
	defer stores.Close()
	run := dryRun{c: c, p: p, d: d, tenant: req.GetTenant(), rs: rs, rules: rs.Compile(), stores: stores, budget: MaxDryRunSeries,
		removed: map[tenant.ProfileRef]func(query.Field) bool{}, receiverStorage: rc.Storage}
	run.discard = newDiscardTally(run.rules)
	out := &v1.DryRunRoutesResponse{Version: rs.Version, DiscardRules: run.discard.rules}
	for _, sess := range studies {
		m, err := run.study(ctx, sess)
		if err != nil {
			return nil, fail(err)
		}
		switch m.GetOutcome() {
		case v1.DryRunOutcome_DRY_RUN_OUTCOME_SAME:
			out.Same++
		case v1.DryRunOutcome_DRY_RUN_OUTCOME_CHANGED:
			out.Changed++
		default:
			out.Unknown++
		}
		out.Studies = append(out.Studies, m)
		out.Instances += m.GetInstances()
		out.DroppedInstances += m.GetDroppedInstances()
		out.UnknownInstances += m.GetUnknownInstances()
	}
	c.record(d, st, master.OutcomeDone, "", facts)
	return out, nil
}

// dryRun is one dry run's state: the rules tried, the storages it reads,
// the reads it has left, and the profiles' judgments it made.
type dryRun struct {
	c       *core
	d       access.Decision
	p       tenant.Pipeline
	tenant  string
	rs      tenant.RuleSet
	rules   *tenant.CompiledRules
	stores  *checkedread.Stores
	budget  int
	removed map[tenant.ProfileRef]func(query.Field) bool
	// receiverStorage is where the receiver archives a study no archive rule
	// chooses.
	receiverStorage string
	// discard counts what the discard rules would have dropped.
	discard *discardTally
}

// sameTarget says the archive choice the rules make for a study (the rule at
// index chosen, or none when it is negative) sends it where it was archived
// and de-identifies it as it was, though another rule, or none, chose it
// then: a study whose target does not change is not changed by the version.
// A rule with a naming rule of its own files the study under other labels,
// so it is never the same.
func (r *dryRun) sameTarget(chosen int, sess tenant.RoutedStudy) bool {
	storage, profile := r.receiverStorage, tenant.ProfileRef{}
	if chosen >= 0 {
		rule := r.rs.Archive[chosen]
		if rule.Naming != nil {
			return false
		}
		if rule.Storage != "" {
			storage = rule.Storage
		}
		profile = rule.Profile
	}
	return storage == sess.Storage && profile == sess.Route.Profile
}

// readable reports whether err is a failure of one study's files (its
// metadata file missing, damaged or not online), which makes that study
// unreadable rather than the whole run a failure.
func readable(err error) bool {
	switch fault.KindOf(err) {
	case fault.DataLoss, fault.NotFound:
		return false
	}
	return true
}

// study tries the rules on one study: its first series' first instance,
// by Series and SOP Instance UID, as live routing reads a reception's first
// file, and each series' first instance for a series filter. With discard
// rules every instance is judged first, and the others see what is left.
func (r *dryRun) study(ctx context.Context, sess tenant.RoutedStudy) (*v1.DryRunStudy, error) {
	m := &v1.DryRunStudy{PatientLabel: sess.PatientLabel, StudyLabel: sess.StudyLabel, RecordedVersion: sess.Route.RuleSet,
		RecordedArchiveRule: sess.Route.Route}
	for _, x := range sess.Matches {
		if x.Phase == tenant.PhaseForward {
			m.RecordedForwardRules = append(m.RecordedForwardRules, x.Rule)
		}
	}
	slices.Sort(m.RecordedForwardRules)
	unreadable := func(why string) (*v1.DryRunStudy, error) {
		m.Unreadable, m.Outcome = why, v1.DryRunOutcome_DRY_RUN_OUTCOME_UNKNOWN
		return m, nil
	}
	seriesList, err := r.seriesList(ctx, sess)
	if err != nil {
		return nil, err
	}
	if len(seriesList) == 0 {
		return unreadable("the study holds no series")
	}
	if len(seriesList) > r.budget {
		return unreadable("the run's bound of " + strconv.Itoa(MaxDryRunSeries) + " metadata files is reached")
	}
	caller := tenant.Caller{CallingAETitle: sess.Route.CallingAE, CalledAETitle: sess.Route.CalledAE}
	// kept is each series' first instance the discard rules leave: what a
	// reception would have been routed by. Without discard rules it is the
	// series' first, "".
	kept := make([]string, len(seriesList))
	if r.rules.Discards() {
		k, why, err := r.discards(ctx, sess, seriesList, m)
		if err != nil {
			return nil, err
		}
		if why != "" {
			return unreadable(why)
		}
		kept = kept[:0]
		var left []tenant.CatalogSeries
		for i, uid := range k {
			if uid != "" {
				kept, left = append(kept, uid), append(left, seriesList[i])
			}
		}
		if seriesList = left; len(left) == 0 {
			// Every instance dropped: the study would not have been made, and
			// no other rule would have seen it.
			m.Outcome = v1.DryRunOutcome_DRY_RUN_OUTCOME_CHANGED
			return m, nil
		}
	}
	firsts := make([]*query.Input, len(seriesList))
	inputOf := func(i int) (*query.Input, error) {
		if firsts[i] != nil {
			return firsts[i], nil
		}
		r.budget--
		path := label.Path{Patient: sess.PatientLabel, Study: sess.StudyLabel, Series: seriesList[i].Label}
		h, err := r.c.archivedFirst(ctx, r.p, r.tenant, path, kept[i], r.stores)
		if err != nil {
			return nil, err
		}
		// The header read is the original when the study was archived as
		// received, which a masked key may not learn through the answer.
		if err := refuseAsReceived(r.d, h.held); err != nil {
			return nil, err
		}
		removed, err := removedBy(ctx, r.p, h.held.Profile, r.removed)
		if err != nil {
			return nil, err
		}
		s := query.Input{Dataset: h.ds, Catalog: tenant.RouteCatalog(caller), Removed: removed, Now: r.c.now()}
		firsts[i] = &s
		return &s, nil
	}
	first, err := inputOf(0)
	if err != nil {
		if readable(err) {
			return nil, err
		}
		return unreadable("its first series' metadata file cannot be read")
	}
	ev := r.rules.Evaluate(*first)
	switch {
	case ev.Unusable != "":
		return unreadable("archive rule " + ev.Unusable + " cannot be evaluated over its header")
	case ev.Archive >= 0:
		m.ArchiveRule = r.rs.Archive[ev.Archive].Name
	}
	m.ArchiveUnknown = ev.ArchiveUnknown
	for _, i := range ev.ForwardUnknown {
		m.ForwardUnknown = append(m.ForwardUnknown, r.rs.Forward[i].Name)
	}
	for _, i := range ev.Forward {
		name := r.rs.Forward[i].Name
		if !r.rules.SeriesFiltered(i) {
			m.ForwardRules = append(m.ForwardRules, name)
			continue
		}
		held, unknown := false, false
		for j := range seriesList {
			s, err := inputOf(j)
			if err != nil {
				if readable(err) {
					return nil, err
				}
				unknown = true
				continue
			}
			o := r.rules.Series(i, *s)
			switch {
			case o.Unusable != "" || o.Truth == query.Unknown:
				unknown = true
			case o.Truth == query.True:
				held = true
			}
			if held {
				break
			}
		}
		switch {
		case held:
			m.ForwardRules = append(m.ForwardRules, name)
		case unknown:
			m.ForwardUnknown = append(m.ForwardUnknown, name)
		}
	}
	slices.Sort(m.ForwardRules)
	switch {
	case m.GetDroppedInstances() > 0:
		m.Outcome = v1.DryRunOutcome_DRY_RUN_OUTCOME_CHANGED
	case m.ArchiveUnknown || len(m.ForwardUnknown) > 0 || m.GetUnknownInstances() > 0:
		m.Outcome = v1.DryRunOutcome_DRY_RUN_OUTCOME_UNKNOWN
	case m.ArchiveRule == m.RecordedArchiveRule && slices.Equal(m.ForwardRules, m.RecordedForwardRules):
		m.Outcome = v1.DryRunOutcome_DRY_RUN_OUTCOME_SAME
	case slices.Equal(m.ForwardRules, m.RecordedForwardRules) && r.sameTarget(ev.Archive, sess):
		m.Outcome = v1.DryRunOutcome_DRY_RUN_OUTCOME_SAME
	default:
		m.Outcome = v1.DryRunOutcome_DRY_RUN_OUTCOME_CHANGED
	}
	return m, nil
}

// series returns the study's series in order of Series Instance UID, the
// order a reception's series are routed in, at most the run's reads left
// and one more (so a study past the bound is seen to be).
func (r *dryRun) seriesList(ctx context.Context, sess tenant.RoutedStudy) ([]tenant.CatalogSeries, error) {
	var out []tenant.CatalogSeries
	page := master.Page{Limit: MaxPageSize}
	for {
		got, err := r.p.ListSeries(ctx, tenant.SeriesFilter{PatientLabel: sess.PatientLabel, StudyLabel: sess.StudyLabel, Order: tenant.OrderLabel}, page)
		if fault.KindOf(err) == fault.NotFound {
			// The study was deleted or relabeled since it was listed.
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, got.Items...)
		if got.Next == "" || len(out) > r.budget {
			break
		}
		page.Cursor = got.Next
	}
	slices.SortFunc(out, func(a, b tenant.CatalogSeries) int {
		switch {
		case a.SeriesUID < b.SeriesUID:
			return -1
		case a.SeriesUID > b.SeriesUID:
			return 1
		}
		return 0
	})
	return out, nil
}
