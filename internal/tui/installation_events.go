// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file is the installation's own events as they happen
// (MonitorService.Watch with installation_feed): keys, grants, tenants,
// every change of configuration and each backup that ends, each line worded as "nopacs tenant watch
// --installation" words it, with the key that acted and the audit entry that
// records the change, one key away from the audit log. Only the
// installation's admin follows the feed.

// maxInstEvents bounds the events the screen keeps, newest first.
const maxInstEvents = 500

// instKinds are the kinds of event the filter steps through, every kind
// first, each with the event type it shows.
var instKinds = []struct {
	word string
	typ  v1.EventType
}{
	{"every kind", v1.EventType_EVENT_TYPE_UNSPECIFIED},
	{"keys", v1.EventType_EVENT_TYPE_KEY_CHANGED},
	{"grants", v1.EventType_EVENT_TYPE_GRANT_CHANGED},
	{"tenants", v1.EventType_EVENT_TYPE_TENANT_CHANGED},
	{"configuration", v1.EventType_EVENT_TYPE_CONFIG_CHANGED},
	{"backups", v1.EventType_EVENT_TYPE_BACKUP_ENDED},
}

// instFeedTypes are the event types the feed is followed for.
var instFeedTypes = []v1.EventType{v1.EventType_EVENT_TYPE_KEY_CHANGED, v1.EventType_EVENT_TYPE_GRANT_CHANGED,
	v1.EventType_EVENT_TYPE_TENANT_CHANGED, v1.EventType_EVENT_TYPE_CONFIG_CHANGED, v1.EventType_EVENT_TYPE_BACKUP_ENDED}

// instParams is the screen's state beside its rows: the kind shown, the
// events seen (newest first), those that came while the screen was paused,
// and where the feed follows from.
type instParams struct {
	kind      int
	events    []*v1.Event
	held      []*v1.Event
	cursor    string
	following bool
}

// instParamsOf is the screen's state.
func instParamsOf(l listScreen) instParams {
	p, _ := l.params.(instParams)
	return p
}

// instEventMsg is an event of the installation's feed and its cursor.
type instEventMsg struct {
	cursor string
	ev     *v1.Event
}

// instEndedMsg says the feed's stream ended without an event, with the
// position it had read up to.
type instEndedMsg struct{ cursor string }

// instKindMsg tells the screen to show the next kind.
type instKindMsg struct{}

// followInstallation follows the installation's feed after cursor (from now
// when empty) until one event comes, in a call the screen does not wait for:
// leaving the screen stops it.
func followInstallation(c *ctx, owner int, cursor string) tea.Cmd {
	cl := c.client
	return c.follow(owner, func(ctx context.Context) tea.Msg {
		var seen *instEventMsg
		at := cursor
		_ = cl.Watch(ctx, &v1.WatchRequest{Scope: installationScope(), InstallationFeed: true, Cursor: cursor, Types: instFeedTypes},
			func(m *v1.WatchResponse) bool {
				if k := m.GetKeepAlive(); k != nil {
					if k.GetCursor() != "" {
						at = k.GetCursor()
					}
					return true
				}
				if e := m.GetEvent(); e != nil {
					seen = &instEventMsg{cursor: e.GetCursor(), ev: e}
					return false
				}
				return true
			})
		if seen != nil {
			return *seen
		}
		return instEndedMsg{cursor: at}
	})
}

// instKindWord is the kind of an event as the filter names it.
func instKindWord(e *v1.Event) string {
	for _, k := range instKinds[1:] {
		if k.typ == e.GetType() {
			return k.word
		}
	}
	return eventWord(e.GetType())
}

// instRows are the rows of the events the kind shown lets through.
func instRows(c *ctx, p instParams) []row {
	want := instKinds[p.kind].typ
	rows := make([]row, 0, len(p.events))
	for _, e := range p.events {
		if want != v1.EventType_EVENT_TYPE_UNSPECIFIED && e.GetType() != want {
			continue
		}
		line := output.EventSummary(e)
		if line == "" {
			line = "an event this program does not describe (" + eventWord(e.GetType()) + ")"
		}
		at := "-"
		if e.GetTime().IsValid() {
			at = output.Moment(e.GetTime().AsTime(), c.loc)
		}
		rows = append(rows, row{cells: []string{at, instKindWord(e), clean(output.Dash(e.GetTenant())), clean(line)}, ref: e})
	}
	return rows
}

// withEvent keeps an event at the top, the oldest dropped past
// maxInstEvents, and the selection on the row it was on.
func (p instParams) withEvent(e *v1.Event) instParams {
	p.events = append([]*v1.Event{e}, p.events...)
	if len(p.events) > maxInstEvents {
		p.events = p.events[:maxInstEvents]
	}
	return p
}

// instRelease shows the events held while the screen was not to change.
func instRelease(c *ctx, l listScreen, p instParams) (listScreen, instParams) {
	for i := len(p.held) - 1; i >= 0; i-- {
		p = p.withEvent(p.held[i])
	}
	p.held = nil
	l.params = p
	l.rows, l.loaded, l.updated = instRows(c, p), true, c.now()
	l.cursor = max(min(l.cursor, len(l.visible())-1), 0)
	return l, p
}

// instOnMsg takes the feed's events, follows on, steps the kind shown, and
// lets the events held while paused in when the screen reads again.
func instOnMsg(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
	p := instParamsOf(l)
	switch msg := msg.(type) {
	case instEventMsg:
		if msg.cursor != "" {
			p.cursor = msg.cursor
		}
		if c.holdsFeed(l.id, feedBurst) {
			// Held while paused, or slow and not its turn, as many as the
			// screen keeps at most.
			p.held = append([]*v1.Event{msg.ev}, p.held...)
			if len(p.held) > maxInstEvents {
				p.held = p.held[:maxInstEvents]
			}
			// The stream is not opened again meanwhile, so the screen asks
			// nothing of the server: its timer follows on from this cursor
			// once it may.
			p.following = false
			l.params = p
			return l, tickAfter(c, l.id, followAgainAfter), true
		}
		sel, shown := l.selected()
		p = p.withEvent(msg.ev)
		l.params = p
		l.rows, l.loaded, l.updated = instRows(c, p), true, c.now()
		if shown && l.cursor > 0 {
			// A person reading a row keeps it under the cursor, wherever the
			// new event lands among the rows the kind and the / filter let
			// through. On the newest the cursor stays on the newest.
			for i, idx := range l.visible() {
				if l.rows[idx].ref == sel.ref {
					l.cursor = i
				}
			}
		}
		l.cursor = max(min(l.cursor, len(l.visible())-1), 0)
		l.top = l.window(c)
		return l, followInstallation(c, l.id, p.cursor), true
	case instEndedMsg:
		p.following = false
		if msg.cursor != "" {
			p.cursor = msg.cursor
		}
		l.params = p
		if c.refresh <= 0 {
			// Screens do not refresh themselves (Options.NoRefresh).
			return l, nil, true
		}
		return l, tickAfter(c, l.id, followAgainAfter), true
	case tickMsg:
		if p.following {
			return l, nil, true
		}
		slow := c.slow()
		if c.holdsFeed(l.id, feedBurst) {
			return l, tickAfter(c, l.id, followAgainAfter), true
		}
		if slow {
			l, p = instRelease(c, l, p)
		}
		p.following = true
		l.params = p
		return l, followInstallation(c, l.id, p.cursor), true
	case reloadMsg:
		l, _ = instRelease(c, l, p)
		return l, nil, true
	case auditFoundMsg:
		s, cmd := newAuditDetail(c, msg.entry, msg.scope, nil)
		return l, push(s, cmd), true
	case noteMsg:
		return l, say(msg.note), true
	case instKindMsg:
		p.kind = (p.kind + 1) % len(instKinds)
		l.params = p
		l.rows, l.cursor, l.top = instRows(c, p), 0, 0
		return l, say("the feed shows " + instKinds[p.kind].word), true
	}
	return l, nil, false
}

// tenantOrInstallation names where an event happened: a tenant, or the
// installation for an event of its own.
func tenantOrInstallation(tenant string) string {
	if tenant == "" {
		return "the installation"
	}
	return "tenant " + tenant
}

// instPane says under the list what the selected event is, whole.
func instPane(c *ctx, l listScreen, sel *row) []string {
	p := instParamsOf(l)
	ps := []pair{{"Shown", instKinds[p.kind].word + " (tab, then kind shown, changes it); " + num(int64(len(p.events))) + " event(s) since this screen opened"}}
	title := "installation events"
	if sel != nil {
		e, _ := sel.ref.(*v1.Event)
		actor, entry := output.EventActor(e)
		title = eventWord(e.GetType())
		ps = append(ps, pair{"Event", output.EventSummary(e)}, pair{"When", whenText(c, e.GetTime())}, pair{"Where", tenantOrInstallation(e.GetTenant())},
			pair{"Acted", orWords(actor, "the local operator or the server")}, pair{"Audit", orWords(entry, "none: the server's own step")})
		if entry != "" {
			ps = append(ps, pair{"Next", "enter opens the audit log with the entry"})
		}
	}
	return paneCard(c, l.paneRoom(c), title, ps)
}

// newInstallationEvents makes the screen that follows the installation's own
// feed, from now.
func newInstallationEvents(c *ctx) (screen, tea.Cmd) {
	l := newList(c, topicInstEvents, "Installation events", []column{{"TIME", 8, 8}, {"KIND", 4, 13}, {"TENANT", 6, 16}, {"EVENT", 16, 160}},
		"no event yet: keys, grants, tenants and configuration changed from now on appear here as they happen")
	l.params = instParams{following: true}
	l.live = true
	l.crumbText = "events"
	l.openWhat = "audit entry"
	l.cmdOf = func(l listScreen) string {
		cmd := "nopacs tenant watch --installation"
		if t := instKinds[instParamsOf(l).kind].typ; t != v1.EventType_EVENT_TYPE_UNSPECIFIED {
			cmd += " --type " + eventWord(t)
		}
		return cmd
	}
	l.paneRows, l.pane = 9, instPane
	l.onMsg = instOnMsg
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd {
		// No call answers here, so the page is addressed to this screen: one
		// sent bare reaches none, and a feed with no event yet would read
		// "loading" until its first.
		page := deliverMsg{to: l.id, msg: pageMsg{gen: l.gen, rows: instRows(c, instParamsOf(l)), whole: true}}
		return func() tea.Msg { return page }
	}
	l.open = func(c *ctx, l listScreen, r row) tea.Cmd {
		e, _ := r.ref.(*v1.Event)
		return openAuditOf(c, l.id, e)
	}
	l.actions = []action{{key: "f", help: "kind shown", do: func(_ *ctx, self screen, _ any) tea.Cmd {
		id := self.sid()
		return func() tea.Msg { return deliverMsg{to: id, msg: instKindMsg{}} }
	}}}
	nl, cmd := l.start(c)
	return nl, tea.Batch(cmd, followInstallation(c, nl.id, ""))
}

// maxAuditSeekPages bounds the pages of the acting key's entries read to find
// an event's entry: past them the entry is said not found, never another one
// opened in its place.
const maxAuditSeekPages = 10

// auditFoundMsg is the entry an event names, found in its scope's log.
type auditFoundMsg struct {
	entry *v1.AuditEntry
	scope *v1.Scope
}

// openAuditOf finds the audit entry that records an event's change, in the
// installation's log or the tenant's for a tenant's change of configuration,
// among the acting key's entries newest first, a page at a time up to a
// bound, and opens it; when it is not among them it says so plainly.
func openAuditOf(c *ctx, owner int, e *v1.Event) tea.Cmd {
	actor, entry := output.EventActor(e)
	if entry == "" {
		return say("this event has no audit entry: the server took the step itself")
	}
	scope := installationScope()
	if t := e.GetTenant(); t != "" && e.GetConfigChanged() != nil {
		scope = tenantScope(t)
	}
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		req := &v1.ListAuditEntriesRequest{Scope: scope, KeyId: actor, PageSize: pageSize}
		read := 0
		for range maxAuditSeekPages {
			res, err := client.Call(ctx, cl, "audit list", func(ctx context.Context) (*v1.ListAuditEntriesResponse, error) {
				return cl.Audit.ListAuditEntries(ctx, req)
			})
			if err != nil {
				return failMsg{err}
			}
			for _, a := range res.GetEntries() {
				if a.GetId() == entry {
					return auditFoundMsg{entry: a, scope: scope}
				}
			}
			read += len(res.GetEntries())
			if req.PageToken = res.GetNextPageToken(); req.PageToken == "" {
				break
			}
		}
		return noteMsg{note: "audit entry " + clean(entry) + " was not found among the " + num(int64(read)) + " newest entries of key " +
			clean(orWords(actor, "the local operator")) + "; nopacs audit list --key-id " + clean(actor) + " reads further"}
	})
}

// installationWebhooks names the installation's own webhooks where a tenant
// is named, as the command line does: "@" is no character of a tenant's
// name.
const installationWebhooks = "@installation"

// hookTenant is the tenant a webhook request names for a screen's tenant:
// none for the installation's own.
func hookTenant(tenant string) string {
	if tenant == installationWebhooks {
		return ""
	}
	return tenant
}

// isInstallationHooks says whether a webhooks screen is the installation's.
func isInstallationHooks(tenant string) bool { return tenant == installationWebhooks }
