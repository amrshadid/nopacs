// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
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
// withhold. For a masked key a stream leaves out
//
//   - a change of a row's topics (topics_changed) unless the row is one a
//     masked caller's topics answer (tenant.MaskedSeen, the store's own
//     rule: a series or study archived as received is hidden, and a
//     patient none of whose studies is seen);
//   - a job's step and progress (job_step, job_progress) of a job hidden
//     from it (jobHidden);
//   - a reception's step and progress and a study settled
//     (reception_step, reception_progress, study_settled) unless the
//     receiver it arrived at de-identifies what it receives; one that
//     archives as received, or one no longer there, never.
//
// Every other event is carried as to anyone. A decision that cannot be
// made (a read that fails, a store that cannot answer it, an event whose
// payload could not be read back) leaves the event out: the rule fails
// closed. The decisions are made when a page of the feed is read, the
// rows and receivers of the whole page in one read each, so a change by
// search that writes thousands of events costs a read per page, not per
// event; a job's decision is kept for the stream's life, since who made
// it never changes. A row's or a receiver's is made again on each page,
// since a later reception can archive as received into a row that was
// de-identified.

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
// met is hidden, and, for each event of a page read and not yet sent,
// whether it is carried.
type maskedTenant struct {
	jobs map[string]bool
	keep map[string]bool
}

// maxPendingDecisions bounds the decisions a tenant holds for events read
// and not yet sent: a page's (tenant.MaxEventPage) several times over. A
// page read and never sent (a stream that ended between the two) leaves
// its decisions behind; past the bound they are dropped, and an event that
// finds none is judged on its own when sent.
const maxPendingDecisions = 4 * tenant.MaxEventPage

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
		t = &maskedTenant{jobs: map[string]bool{}, keep: map[string]bool{}}
		f.tenants[name] = t
	}
	return t
}

// judgedType reports whether an event of type t is carried to a masked key
// only after a decision; every other type is carried as to anyone.
func judgedType(t tenant.EventType) bool {
	switch t {
	case tenant.EventTopicsChanged, tenant.EventJobStep, tenant.EventJobProgress,
		tenant.EventReceptionStep, tenant.EventReceptionProgress, tenant.EventStudySettled:
		return true
	}
	return false
}

// rejectionType reports whether t is a rejection's event, which a masked
// key never reads: its counts and labels cover rows the key may not see.
func rejectionType(t tenant.EventType) bool {
	switch t {
	case tenant.EventRejectionReceived, tenant.EventRejectionApplied, tenant.EventRejectionIgnored, tenant.EventRejectionWithdrawn,
		tenant.EventRejectionExpired:
		return true
	}
	return false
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
		if judgedType(e.Type) {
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
		if m.Event != nil && rejectionType(m.Event.Type) {
			return nil
		}
		if m.Event == nil || !judgedType(m.Event.Type) {
			return next(ctx, m)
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
		return next(ctx, m)
	}
}

// decide returns, by cursor, whether each of evs (events of judged types
// of the tenant named name) is carried: the rows they name read in one
// call, each receiver read once, each job's decision taken from the
// stream's or read once and kept.
func (f *maskedFeed) decide(ctx context.Context, name string, st tenant.Store, evs []tenant.Event) map[string]bool {
	out := make(map[string]bool, len(evs))
	p, ok := st.(tenant.Pipeline)
	if !ok {
		return out // every event left out
	}
	var ids []string
	named := map[string]bool{}
	receivers := map[string]bool{}
	for _, e := range evs {
		switch q := e.Payload.(type) {
		case *tenant.TopicsChanged:
			if id := topicsRowID(q); !named[id] && tenant.ValidateCatalogID(q.Level, id) == nil {
				named[id] = true
				ids = append(ids, id)
			}
		case *tenant.ReceptionStepReached:
			receivers[q.Receiver] = false
		case *tenant.ReceptionProgressed:
			receivers[q.Receiver] = false
		case *tenant.StudySettled:
			receivers[q.Receiver] = false
		}
	}
	seen := map[string]bool{}
	if len(ids) > 0 {
		// A page holds at most tenant.MaxEventPage events, MaxSeenIDs.
		if s, err := p.SeenByMasked(ctx, ids); err == nil {
			seen = s
		}
	}
	for r := range receivers {
		if r == "" {
			continue
		}
		if got, err := p.Receiver(ctx, r); err == nil {
			receivers[r] = got.Deidentifies()
		}
	}
	for _, e := range evs {
		switch q := e.Payload.(type) {
		case *tenant.TopicsChanged:
			out[e.Cursor] = seen[topicsRowID(q)]
		case *tenant.ReceptionStepReached:
			out[e.Cursor] = receivers[q.Receiver]
		case *tenant.ReceptionProgressed:
			out[e.Cursor] = receivers[q.Receiver]
		case *tenant.StudySettled:
			out[e.Cursor] = receivers[q.Receiver]
		case *tenant.JobStepReached:
			out[e.Cursor] = !f.jobHidden(ctx, name, p, q.Job)
		case *tenant.JobProgressed:
			out[e.Cursor] = !f.jobHidden(ctx, name, p, q.Job)
		default:
			// A payload that could not be read back names what cannot be
			// judged.
			out[e.Cursor] = false
		}
	}
	return out
}

// topicsRowID returns the stable id of the row a change of topics names, at
// its level; empty for an event written before rows had one.
func topicsRowID(q *tenant.TopicsChanged) string {
	switch q.Level {
	case tenant.TopicPatient:
		return q.PatientID
	case tenant.TopicStudy:
		return q.StudyID
	case tenant.TopicSeries:
		return q.SeriesID
	}
	return ""
}

// jobHidden reports whether the job of id of the tenant named name is
// hidden from the stream's key (the package's jobHidden), read once a
// stream; a job that cannot be read, or that the tenant no longer has, is
// hidden and not kept, so a read that failed is tried again.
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
	hidden = jobHidden(ctx, f.d, p, j)
	f.mu.Lock()
	f.tenant(name).jobs[id] = hidden
	f.mu.Unlock()
	return hidden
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
