// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// maxWebhookPages bounds the pages of one listing of a tenant's webhooks,
// so a store that never ends its list cannot hold the worker.
const maxWebhookPages = 1000

// tenantRun is the worker of one tenant: one delivery loop per webhook, so
// a slow endpoint holds back only its own webhook.
type tenantRun struct {
	sup  *Supervisor
	name string
	log  *slog.Logger

	poke    chan struct{}
	retired chan struct{}
	once    sync.Once

	mu    sync.Mutex
	hooks map[string]*hookRun
}

// newTenantRun returns the worker of the tenant named name.
func newTenantRun(s *Supervisor, name string) *tenantRun {
	return &tenantRun{sup: s, name: name, log: s.log.With("tenant", name), poke: make(chan struct{}, 1),
		retired: make(chan struct{}), hooks: map[string]*hookRun{}}
}

// wake makes the worker list its webhooks, and every loop look at its
// webhook, at once. It never blocks.
func (t *tenantRun) wake() {
	select {
	case t.poke <- struct{}{}:
	default:
	}
	t.mu.Lock()
	for _, h := range t.hooks {
		h.nudge()
	}
	t.mu.Unlock()
}

// retire ends the worker.
func (t *tenantRun) retire() { t.once.Do(func() { close(t.retired) }) }

// run lists the tenant's webhooks until retired, then stops their loops.
func (t *tenantRun) run() {
	defer t.sup.wg.Done()
	defer func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		for n, h := range t.hooks {
			delete(t.hooks, n)
			h.retire()
		}
	}()
	var wait time.Duration
	for {
		t.reconcile()
		if t.hookCount() > 0 {
			wait = 0
		} else {
			wait = nextQuiet(wait, t.sup.cfg.Interval)
		}
		timer := time.NewTimer(max(wait, t.sup.cfg.Interval))
		select {
		case <-t.retired:
			timer.Stop()
			return
		case <-t.poke:
			wait = 0
		case <-timer.C:
		}
		timer.Stop()
	}
}

// hookCount returns how many webhooks the tenant has loops for.
func (t *tenantRun) hookCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.hooks)
}

// nextQuiet returns the wait after a look that found nothing to do, given
// the wait before it (0 for the first): interval, then doubled each time up
// to MaxQuietInterval, and never less than interval.
func nextQuiet(cur, interval time.Duration) time.Duration {
	if cur <= 0 {
		return interval
	}
	return min(2*cur, max(MaxQuietInterval, interval))
}

// reconcile starts a loop for each webhook of the tenant that has none and
// retires the loop of each one removed. A tenant that is not ready, or a
// list that cannot be read, changes nothing.
func (t *tenantRun) reconcile() {
	st, err := t.sup.store(t.name)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(t.sup.hard, opTimeout)
	defer cancel()
	names := map[string]bool{}
	page := master.Page{Limit: master.MaxPageLimit}
	for i := 0; ; i++ {
		if i == maxWebhookPages {
			t.log.Warn("webhooks: the list of webhooks did not end; nothing changes")
			return
		}
		rows, next, err := st.ListWebhooks(ctx, page)
		if err != nil {
			t.log.Warn("webhooks: the webhooks could not be listed; nothing changes", "reason", fault.Message(err))
			return
		}
		for _, w := range rows {
			names[w.Name] = true
		}
		if next == "" {
			break
		}
		page.Cursor = next
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	select {
	case <-t.retired:
		return
	default:
	}
	for n := range names {
		if t.hooks[n] == nil {
			h := &hookRun{t: t, name: n, log: t.log.With("webhook", n), nudges: make(chan struct{}, 1), retired: make(chan struct{})}
			t.hooks[n] = h
			t.sup.wg.Add(1)
			go h.run()
		}
	}
	for n, h := range t.hooks {
		if !names[n] {
			delete(t.hooks, n)
			h.retire()
		}
	}
}

// hookRun is the delivery loop of one webhook: one event in flight at a
// time, in the feed's order.
type hookRun struct {
	t    *tenantRun
	name string
	log  *slog.Logger

	nudges  chan struct{}
	retired chan struct{}
	once    sync.Once

	// quiet is the wait of the last look at a webhook that was not active,
	// 0 after one that was (nextQuiet).
	quiet time.Duration

	// client is the HTTP client of the webhook's URL as last read, kept
	// while the URL stays.
	client    *http.Client
	clientURL string
	// clientDests is webhook.destinations as read before the last request,
	// so a change closes the connections dialed under the old value.
	clientDests string
	// lastPassed is when the loop last moved the webhook's place past
	// events its types leave out.
	lastPassed time.Time
}

// nudge makes the loop look at its webhook at once. It never blocks.
func (h *hookRun) nudge() {
	select {
	case h.nudges <- struct{}{}:
	default:
	}
}

// retire ends the loop.
func (h *hookRun) retire() { h.once.Do(func() { close(h.retired) }) }

// closeClient closes the idle connections of the loop's client and lets
// it go: the webhook's URL changed, or the loop ends.
func (h *hookRun) closeClient() {
	if h.client != nil {
		h.client.CloseIdleConnections()
	}
	h.client, h.clientURL, h.clientDests = nil, "", ""
}

// dropConnectionsOnNewDestinations closes the client's idle connections
// when webhook.destinations differs from its value at the last request, or
// cannot be read. Every connection is checked against the list when it is
// dialed (package dialer); a connection kept alive is not dialed again, so
// without this a narrowed list would not reach an endpoint already
// connected. One request is in flight per webhook, so between requests
// every connection is idle and closing them makes the next request dial,
// and be checked, anew. Keep-alive stays on: a webhook delivers one event
// per round trip, and a TLS handshake on each would bound it further.
func (h *hookRun) dropConnectionsOnNewDestinations() {
	if h.client == nil {
		return
	}
	s := h.t.sup
	ctx, cancel := context.WithTimeout(s.hard, opTimeout)
	dests, err := s.cfg.Installation.WebhookDestinations(ctx)
	cancel()
	now := "\x00unread"
	if err == nil {
		now = dests.String()
	}
	if err != nil || now != h.clientDests {
		h.client.CloseIdleConnections()
	}
	h.clientDests = now
}

// run delivers until retired, and closes its client's connections then.
func (h *hookRun) run() {
	defer h.t.sup.wg.Done()
	defer h.closeClient()
	for {
		wait := h.step()
		if wait <= 0 {
			select {
			case <-h.retired:
				return
			default:
				continue
			}
		}
		timer := time.NewTimer(wait)
		select {
		case <-h.retired:
			timer.Stop()
			return
		case <-h.nudges:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// step reads the webhook and, when it is active and due, delivers its next
// event, and returns how long to wait before the next step: 0 for at once.
func (h *hookRun) step() time.Duration {
	s := h.t.sup
	st, err := s.store(h.t.name)
	if err != nil {
		return s.cfg.Interval
	}
	ctx, cancel := context.WithTimeout(s.hard, opTimeout)
	w, err := st.Webhook(ctx, h.name)
	cancel()
	if err != nil {
		if fault.KindOf(err) != fault.NotFound && s.hard.Err() == nil {
			h.log.Warn("webhooks: the webhook could not be read", "reason", fault.Message(err))
		}
		return s.cfg.Interval
	}
	if w.State != tenant.WebhookActive {
		h.quiet = nextQuiet(h.quiet, s.cfg.Interval)
		return h.quiet
	}
	h.quiet = 0
	if now := s.cfg.seams.now(); now.Before(w.NextAttempt) {
		return w.NextAttempt.Sub(now)
	}
	return h.deliver(st, w)
}

// deliver delivers the webhook's next event, or moves its place, and
// returns the wait before the next step.
func (h *hookRun) deliver(st Store, w tenant.Webhook) time.Duration {
	s := h.t.sup
	ctx, cancel := context.WithTimeout(s.hard, opTimeout)
	page, err := st.ReadEvents(ctx, w.Cursor, tenant.WebhookDeliveredTypes(w), 1)
	cancel()
	now := s.cfg.seams.now()
	switch {
	case errors.Is(err, tenant.ErrHistoryChanged):
		// A new history: delivered from its first event, catalog_rebuilt,
		// which tells the platform to read the catalog again.
		ctx, cancel := context.WithTimeout(s.hard, opTimeout)
		first, err := st.ReadEvents(ctx, "", tenant.WebhookDeliveredTypes(w), 1)
		cancel()
		if err != nil {
			return s.cfg.PollInterval
		}
		return h.record(st, tenant.WebhookDelivery{Name: w.Name, From: w.Cursor, Outcome: tenant.WebhookRestarted, History: first.History, Now: now})
	case errors.Is(err, tenant.ErrCursorExpired):
		return h.record(st, tenant.WebhookDelivery{Name: w.Name, From: w.Cursor, Outcome: tenant.WebhookStopped,
			State: tenant.WebhookExpired, Reason: tenant.WebhookReasonCursorExpired, Now: now})
	case err != nil:
		if s.hard.Err() == nil {
			h.log.Warn("webhooks: the feed could not be read", "reason", fault.Message(err))
		}
		return s.cfg.PollInterval
	}
	if w.Cursor == "" && page.History != "" && page.History != w.History {
		// From the empty cursor the feed answers whatever history it holds
		// now, which a second restore may have made after the restart was
		// written: the webhook restarts into that history first, so its row
		// never names one history while it delivers another.
		return h.record(st, tenant.WebhookDelivery{Name: w.Name, From: w.Cursor, Outcome: tenant.WebhookRestarted, History: page.History, Now: now})
	}
	if len(page.Events) == 0 {
		if page.Cursor != w.Cursor && now.Sub(h.lastPassed) >= PassedSaveInterval {
			h.lastPassed = now
			h.record(st, tenant.WebhookDelivery{Name: w.Name, From: w.Cursor, Outcome: tenant.WebhookPassed, To: page.Cursor, Now: now})
		}
		return s.cfg.PollInterval
	}
	ev := page.Events[0]
	if ev.Payload == nil {
		// A type this version does not know: no body can carry it, so it is
		// passed, as every reader of the feed passes it (tenant.Events).
		h.log.Warn("webhooks: an event this version cannot read is passed", "type", string(ev.Type))
		return h.record(st, tenant.WebhookDelivery{Name: w.Name, From: w.Cursor, Outcome: tenant.WebhookPassed, To: ev.Cursor, Now: now})
	}
	if !tenant.WebhookDelivers(w, ev.Type) {
		// A type a webhook is sent only when it names it, read by one that
		// names none (tenant.OptInWebhookEventTypes): passed, as the feed's
		// filter cannot leave it out of every type but it.
		return h.record(st, tenant.WebhookDelivery{Name: w.Name, From: w.Cursor, Outcome: tenant.WebhookPassed, To: ev.Cursor, Now: now})
	}
	outs, early, ok := h.outgoing(w, page.History, ev, now)
	if !ok {
		return h.record(st, early)
	}
	if h.client == nil || h.clientURL != w.URL {
		h.closeClient()
		if ep, err := tenant.ParseWebhookURL(w.URL); err == nil {
			h.client, h.clientURL = s.client(ep.Host, ep.Port), w.URL
		}
	}
	h.dropConnectionsOnNewDestinations()
	start := s.cfg.seams.now()
	// An event of a whole patient makes one request for each of its studies:
	// each carries its own message id, which a receiver that drops what it
	// has seen would otherwise take for one request, and the first that is
	// not delivered ends the attempt, the event delivered again whole (a
	// conditional update or delete does the same twice).
	var res result
	for i, out := range outs {
		id := messageID(page.History, ev.Cursor)
		if i > 0 {
			id += "-" + strconv.Itoa(i)
		}
		if res = s.attempt(s.hard, st, h.t.name, w, h.client, id, out); !res.delivered() {
			break
		}
	}
	d := h.outcome(w, ev, res)
	// Every attempt is a row of the webhook's delivery log, written with the
	// outcome: what the server measured and its fixed phrase only.
	d.Attempted, d.Event, d.Latency = true, ev.Cursor, max(s.cfg.seams.now().Sub(start), 0)
	return h.record(st, d)
}

// outcome returns the delivery's write for what an attempt at ev was
// answered.
func (h *hookRun) outcome(w tenant.Webhook, ev tenant.Event, res result) tenant.WebhookDelivery {
	now := h.t.sup.cfg.seams.now()
	d := tenant.WebhookDelivery{Name: w.Name, From: w.Cursor, Code: res.code, Phrase: res.phrase, Now: now}
	switch {
	case res.delivered():
		d.Outcome, d.To = tenant.WebhookDelivered, ev.Cursor
	case res.gone():
		d.Outcome, d.State, d.Reason = tenant.WebhookStopped, tenant.WebhookDisabled, tenant.WebhookReasonGone
	default:
		isCounted := res.counts()
		attempts := w.Attempt
		if isCounted {
			attempts++
		}
		if isCounted && spent(attempts) {
			d.Outcome, d.State, d.Reason = tenant.WebhookStopped, tenant.WebhookPaused, tenant.WebhookReasonAttemptsRanOut
			break
		}
		d.Outcome, d.Counted = tenant.WebhookRetry, isCounted
		d.NextAttempt = now.Add(wait(attempts, w.ConsecutiveFailures+1, isCounted, res.retryAfter, h.t.sup.cfg.seams.random()))
	}
	return d
}

// record writes a delivery and returns the wait before the next step: at
// once after a delivery, a pass or a place another writer moved; until the
// next attempt after a retry; the interval after a stop.
func (h *hookRun) record(st Store, d tenant.WebhookDelivery) time.Duration {
	s := h.t.sup
	ctx, cancel := context.WithTimeout(s.hard, opTimeout)
	w, err := st.RecordWebhookDelivery(ctx, d)
	cancel()
	switch {
	case errors.Is(err, tenant.ErrWebhookMoved):
		return 0
	case err != nil:
		if s.hard.Err() == nil {
			h.log.Warn("webhooks: the delivery could not be recorded; the event is delivered again", "reason", fault.Message(err))
		}
		return s.cfg.PollInterval
	}
	switch d.Outcome {
	case tenant.WebhookStopped:
		s.cfg.Wake(h.t.name)
		h.log.Warn("webhooks: the webhook stopped", "state", string(w.State), "reason", string(w.Reason), "code", w.LastCode,
			"failures", w.ConsecutiveFailures)
		return s.cfg.Interval
	case tenant.WebhookRetry:
		return max(d.NextAttempt.Sub(s.cfg.seams.now()), time.Millisecond)
	}
	return 0
}

// attempt makes one delivery request of out, signed under the webhook's
// secrets that sign now, after the checks of where it may go: a URL a
// webhook may have, plain http only where the installation allows it (the
// address itself is checked at the connection). A request to a FHIR
// server carries the webhook's credential, opened just before it.
func (s *Supervisor) attempt(ctx context.Context, st Store, tenantName string, w tenant.Webhook, c *http.Client, id string, out outgoing) result {
	ep, err := tenant.ParseWebhookURL(w.URL)
	if err != nil || c == nil {
		return result{phrase: phraseBadURL}
	}
	if ep.Plain {
		rctx, cancel := context.WithTimeout(ctx, opTimeout)
		allowed, err := s.cfg.Installation.WebhookAllowPlainHTTP(rctx)
		cancel()
		if err != nil || !allowed {
			return result{phrase: phrasePlainHTTP}
		}
	}
	ts := s.cfg.seams.now().Unix()
	rctx, cancel := context.WithTimeout(ctx, opTimeout)
	var sig string
	if len(out.signWith) > 0 {
		sig = secret.SignWebhook(out.signWith, id, ts, out.body)
	} else {
		sig, err = s.signed(rctx, tenantName, st, w, id, ts, out.body)
	}
	cancel()
	if err != nil {
		s.log.Warn("webhooks: the webhook's secret could not be opened", "tenant", tenantName, "webhook", w.Name, "reason", fault.Message(err))
		return result{phrase: phraseSecret}
	}
	if out.bearer && len(w.SealedCredential) > 0 {
		rctx, cancel := context.WithTimeout(ctx, opTimeout)
		out.credential, err = s.credential(rctx, tenantName, w)
		cancel()
		if err != nil {
			s.log.Warn("webhooks: the webhook's credential could not be opened", "tenant", tenantName, "webhook", w.Name, "reason", fault.Message(err))
			return result{phrase: phraseCredential}
		}
	}
	return s.post(ctx, c, out, id, ts, sig)
}
