// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"maps"
	"slices"
	"sync"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/events"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A masked key may see only what was de-identified, and every other
// method answers it so: a row archived as received has no topics for it
// (TopicsOf), a change of topics by search an unmasked key made is no job
// for it (jobHidden), and a reception's original values are withheld from
// it. Its stream of events is held to the same rule: an event is carried
// to it only when everything the event names is something the key may
// read elsewhere, so the feed is no side door to what those methods
// withhold. What each type of event names, and so whether it is judged, is
// in monitor_masked_rules.go. For a masked key a stream leaves out
//
//   - an event that names a row of the catalog, unless every row it names is
//     one a masked caller's topics answer (tenant.MaskedSeen, the store's own
//     rule: a series or study archived as received is hidden, and a
//     patient none of whose studies is seen). A row the catalog no longer
//     holds (deleted, or merged away) is not seen, so its events are left
//     out from then on;
//   - an event of a reception, or of a file quarantined, unless the receiver
//     it arrived at de-identified what it received when the event was
//     written, which the event itself carries: what the receiver does when
//     the feed is read says nothing of what an earlier reception brought.
//     An event written before that was kept is left out, and so is one of a
//     reception whose labels name a study the catalog holds no row of;
//   - a job's step and progress of a job hidden from it (jobHidden);
//   - every event of a rejection.
//
// Every other event is carried as to anyone, but for the counts of a change of
// a whole patient (maskedPayload). A decision that cannot be
// made (a read that fails, a store that cannot answer it, an event whose
// payload could not be read back, a type with no rule) leaves the event
// out: the rule fails closed. The decisions are made when a page of the feed
// is read, the rows of the whole page read together, so a change by search
// that writes thousands of events costs a read per page, not per event; a
// job's decision is kept for the stream's life, since who made it never
// changes, but a read that failed decides only the event it was made for. A
// row's is made again on each page, since a later reception can archive as
// received into a row that was de-identified.

// maskedFeed judges, for one stream of a masked key, which events of each
// tenant it carries. A stream of every tenant reads tenants at once, so it
// is safe for concurrent use.
type maskedFeed struct {
	c       *core
	d       access.Decision
	mu      sync.Mutex
	tenants map[string]*maskedTenant
}

// maskedTenant is what a stream knows of one tenant: whether each job it
// met is hidden, whether its counts are of rows a masked key may read (own,
// jobCountsReadable, never withheld then), and, for each event of a page read
// and not yet sent, whether it is carried.
type maskedTenant struct {
	jobs map[string]bool
	own  map[string]bool
	keep map[string]bool
}

// maxPendingDecisions bounds the decisions a tenant holds for events read
// and not yet sent: a page's (tenant.MaxEventPage) several times over. A
// page read and never sent (a stream that ended between the two) leaves
// its decisions behind; past the bound they are dropped, and an event that
// finds none is judged on its own when sent.
const maxPendingDecisions = 4 * tenant.MaxEventPage

// maxJobsKnown bounds the jobs a tenant's judgments are kept for. A watch
// with no deadline can stay open for weeks and meet every job of a busy
// tenant; past the bound what is known is dropped, and a job met again is
// read and judged again (a job not known has its counts withheld until
// then, never shown).
const maxJobsKnown = 4 * tenant.MaxEventPage

// newMaskedFeed returns the judge of a stream opened by the masked key of
// d.
func newMaskedFeed(c *core, d access.Decision) *maskedFeed {
	return &maskedFeed{c: c, d: d, tenants: map[string]*maskedTenant{}}
}

// tenant returns what the stream knows of the tenant named name; the
// caller holds mu.
func (f *maskedFeed) tenant(name string) *maskedTenant {
	t := f.tenants[name]
	if t == nil {
		t = &maskedTenant{jobs: map[string]bool{}, own: map[string]bool{}, keep: map[string]bool{}}
		f.tenants[name] = t
	}
	return t
}

// reader returns r, whose every page is judged as it is read, for the
// tenant named name whose store is st.
func (f *maskedFeed) reader(name string, st tenant.Store, r events.Reader) events.Reader {
	return maskedReader{Reader: r, f: f, tenant: name, st: st}
}

// maskedReader is a tenant's feed whose pages a maskedFeed judges as they
// are read. It leaves each page whole, so the stream's pace and cursors
// are those of the feed; the send the stream is given leaves out what was
// judged hidden.
type maskedReader struct {
	events.Reader
	f      *maskedFeed
	tenant string
	st     tenant.Store
}

// ReadEvents implements events.Reader.
func (r maskedReader) ReadEvents(ctx context.Context, after string, types []tenant.EventType, limit int) (tenant.EventPage, error) {
	page, err := r.Reader.ReadEvents(ctx, after, types, limit)
	if err == nil {
		r.f.judge(ctx, r.tenant, r.st, page.Events)
	}
	return page, err
}

// judge decides, for each event of evs that needs a decision, whether the
// stream carries it, and keeps the decisions by cursor until each is sent.
func (f *maskedFeed) judge(ctx context.Context, name string, st tenant.Store, evs []tenant.Event) {
	var pending []tenant.Event
	for _, e := range evs {
		if maskedRules[e.Type] == maskedJudged {
			pending = append(pending, e)
		}
	}
	if len(pending) == 0 {
		return
	}
	keep := f.decide(ctx, name, st, pending)
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.tenant(name)
	if len(t.keep)+len(keep) > maxPendingDecisions {
		clear(t.keep)
	}
	for cursor, k := range keep {
		t.keep[cursor] = k
	}
}

// send returns next, leaving out the events the stream may not carry.
func (f *maskedFeed) send(next events.Send) events.Send {
	return func(ctx context.Context, m events.Message) error {
		if m.Event == nil {
			return next(ctx, m)
		}
		switch maskedRules[m.Event.Type] {
		case maskedPlain:
			return next(ctx, m)
		case maskedNever:
			return nil
		case maskedTotals:
			told, ok := f.withheldTotals(ctx, m)
			if !ok {
				return nil
			}
			return next(ctx, told)
		}
		f.mu.Lock()
		t := f.tenant(m.Tenant)
		k, ok := t.keep[m.Event.Cursor]
		delete(t.keep, m.Event.Cursor)
		f.mu.Unlock()
		if !ok {
			// Read by a reader the stream did not judge: judged now, alone.
			st, err := f.c.reg.DataReader(m.Tenant)
			if err != nil {
				return nil
			}
			k = f.decide(ctx, m.Tenant, st, []tenant.Event{*m.Event})[m.Event.Cursor]
		}
		if !k {
			return nil
		}
		told := *m.Event
		told.Payload = f.withheldJobCounts(ctx, m.Tenant, maskedPayload(told.Payload))
		m.Event = &told
		return next(ctx, m)
	}
}

// withheldJobCounts returns p, a job's step or progress with its counts
// cleared and marked as a job's answer clears them (withholdJobCounts),
// when the job's counts are not of rows a masked key may read
// (jobCountsReadable) and the tenant's totals are withheld from the
// stream's key; any other payload as it is. A job the stream did not judge,
// whose kind and maker it does not know, has its counts withheld: the rule
// fails closed.
func (f *maskedFeed) withheldJobCounts(ctx context.Context, name string, p tenant.EventPayload) tenant.EventPayload {
	var job string
	switch q := p.(type) {
	case *tenant.JobStepReached:
		job = q.Job
	case *tenant.JobProgressed:
		job = q.Job
	default:
		return p
	}
	f.mu.Lock()
	own, ok := f.tenant(name).own[job]
	f.mu.Unlock()
	if ok && own {
		return p
	}
	if ok {
		if st, err := f.c.reg.DataReader(name); err == nil && !f.c.countsWithheld(ctx, st) {
			return p
		}
	}
	withheld := tenant.EventJobCounts{CountsWithheld: true}
	switch q := p.(type) {
	case *tenant.JobStepReached:
		c := *q
		withheld.Listed = q.Counts.Listed
		c.Counts = withheld
		return &c
	case *tenant.JobProgressed:
		c := *q
		withheld.Listed = q.Counts.Listed
		c.Counts = withheld
		return &c
	}
	return p
}

// withheldTotals returns m, its event's totals cleared and marked when the
// key may not read them (countsWithheld): a tenant whose store cannot be
// reached withholds them, as the rule fails closed. It reports false for
// an event it cannot clear (a payload of another type, or one that could
// not be read back), which the stream then leaves out.
func (f *maskedFeed) withheldTotals(ctx context.Context, m events.Message) (events.Message, bool) {
	st, err := f.c.reg.DataReader(m.Tenant)
	if err == nil && !f.c.countsWithheld(ctx, st) {
		return m, true
	}
	if err == nil && f.ownPackage(ctx, st, m.Event.Payload) {
		return m, true
	}
	told := *m.Event
	p, ok := withholdTotals(told.Payload)
	if !ok {
		return m, false
	}
	told.Payload = p
	m.Event = &told
	return m, true
}

// ownPackage reports whether p is the event of a download package the
// stream's key made: its counts are of what that key asked for and was
// let read, which DownloadService answers it whole, so its events carry
// them too. A package that cannot be read, or another key's, is not.
func (f *maskedFeed) ownPackage(ctx context.Context, st tenant.Store, p tenant.EventPayload) bool {
	dc, ok := p.(*tenant.DownloadChanged)
	if !ok {
		return false
	}
	ps, ok := st.(tenant.Packages)
	key := callerKeyID(f.d)
	if !ok || key == "" {
		return false
	}
	pk, err := ps.Package(ctx, dc.Package)
	return err == nil && pk.OwnerKey == key
}

// withholdTotals returns a copy of the payload p, of an event of a type
// whose totals a masked key may not read (maskedTotals), with those totals
// cleared and marked; it reports false for a payload of any other type, or
// nil, which has no copy to clear.
func withholdTotals(p tenant.EventPayload) (tenant.EventPayload, bool) {
	switch p := p.(type) {
	case *tenant.StorageSpaceChanged:
		c := *p
		c.UsedBytes, c.FreeBytes, c.CountsWithheld = 0, nil, true
		return &c, true
	case *tenant.QuotaChanged:
		c := *p
		c.UsedBytes, c.UsedInstances, c.CountsWithheld = 0, 0, true
		return &c, true
	case *tenant.ReplicaBehind:
		c := *p
		c.SeriesBehind, c.CountsWithheld = 0, true
		return &c, true
	case *tenant.StorageSwitched:
		c := *p
		c.SeriesDrained, c.CountsWithheld = 0, true
		return &c, true
	case *tenant.CatalogRebuilt:
		c := *p
		c.Instances, c.CountsWithheld = 0, true
		return &c, true
	case *tenant.CommitmentRequested:
		c := *p
		c.Instances, c.CountsWithheld = 0, true
		return &c, true
	case *tenant.CommitmentAnswered:
		c := *p
		c.Committed, c.Failed, c.CountsWithheld = 0, 0, true
		return &c, true
	case *tenant.DownloadChanged:
		c := *p
		c.Files, c.Bytes, c.Parts, c.CountsWithheld = 0, 0, 0, true
		return &c, true
	}
	return nil, false
}

// decide returns, by cursor, whether each of evs (events of judged types
// of the tenant named name) is carried: the rows they name read together,
// each job's decision taken from the stream's or read once and kept.
func (f *maskedFeed) decide(ctx context.Context, name string, st tenant.Store, evs []tenant.Event) map[string]bool {
	out := make(map[string]bool, len(evs))
	p, ok := st.(tenant.Pipeline)
	if !ok {
		return out // every event left out
	}
	names := make([]maskedNames, len(evs))
	var ids []string
	met := map[string]bool{}
	for i, e := range evs {
		n := maskedNamesOf(e.Payload)
		for _, id := range n.rows {
			if tenant.ValidateCatalogID("", id) != nil {
				n.hidden = true
			}
		}
		names[i] = n
		if n.hidden {
			continue
		}
		for _, id := range n.rows {
			if !met[id] {
				met[id] = true
				ids = append(ids, id)
			}
		}
	}
	seen := make(map[string]bool, len(ids))
	for part := range slices.Chunk(ids, tenant.MaxSeenIDs) {
		// A read that fails leaves its rows unseen, for this page alone.
		if s, err := p.SeenByMasked(ctx, part); err == nil {
			maps.Copy(seen, s)
		}
	}
	for i, e := range evs {
		n := names[i]
		carried := !n.hidden
		for _, id := range n.rows {
			carried = carried && seen[id]
		}
		if carried && n.job != "" {
			carried = !f.jobHidden(ctx, name, p, n.job)
		}
		out[e.Cursor] = carried
	}
	return out
}

// jobHidden reports whether the job of id of the tenant named name is
// hidden from the stream's key (the package's jobHidden), read once a
// stream; a job that cannot be read or judged, or that the tenant no longer
// has, is hidden and not kept, so a read that failed is made again for the
// job's next event.
func (f *maskedFeed) jobHidden(ctx context.Context, name string, p tenant.Pipeline, id string) bool {
	f.mu.Lock()
	hidden, ok := f.tenant(name).jobs[id]
	f.mu.Unlock()
	if ok {
		return hidden
	}
	if master.ValidateID("job id", id) != nil {
		return true
	}
	j, err := p.Job(ctx, id)
	if err != nil {
		return true
	}
	hidden, err = judgeJob(ctx, f.d, p, j)
	if err != nil {
		return true
	}
	f.mu.Lock()
	f.tenant(name).rememberJob(id, hidden, !hidden && jobCountsReadable(j))
	f.mu.Unlock()
	return hidden
}

// rememberJob keeps the judgment of the job of id: whether it is hidden and
// whether its counts are of rows the key may read. Past maxJobsKnown jobs
// both are dropped together, so a job is never known as shown but not
// whether its counts are. The caller holds the feed's mu.
func (t *maskedTenant) rememberJob(id string, hidden, own bool) {
	if _, ok := t.jobs[id]; !ok && len(t.jobs) >= maxJobsKnown {
		clear(t.jobs)
		clear(t.own)
	}
	t.jobs[id] = hidden
	t.own[id] = own
}

// maskedTenants is the stream of every tenant for a masked key: each
// tenant's feed judged by the stream's maskedFeed.
type maskedTenants struct {
	feedTenants
	f *maskedFeed
}

// Reader implements events.Tenants.
func (m maskedTenants) Reader(_ context.Context, name string) (events.Reader, error) {
	st, err := m.c.reg.DataReader(name)
	if err != nil {
		return nil, err
	}
	feed, ok := st.(tenant.Events)
	if !ok {
		return nil, fault.New(fault.Unavailable, "the tenant's database keeps no event feed")
	}
	return m.f.reader(name, st, feed), nil
}
