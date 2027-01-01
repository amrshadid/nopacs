// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// itoa writes n in decimal.
func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// allowed keeps the keys of a tenant's screen that the caller's grants allow:
// a key that asks a role on the tenant, or on the installation, the caller does
// not hold is left out, so a reader is not offered what only an admin may do.
func allowed(c *ctx, tenant string, actions []action) []action {
	var out []action
	for _, a := range actions {
		switch {
		case a.plain && c.acc.maskedKey():
		case a.installation && !c.acc.onInstallation(v1.Role_ROLE_ADMIN):
		case a.need != 0 && !c.acc.onTenant(tenant, a.need):
		default:
			out = append(out, a)
		}
	}
	return out
}

// ---- status ----

// statusScreen is a tenant's status, refreshed from its event stream: each
// event the tenant commits makes the screen ask for the status again, so
// what it shows follows the archive without a key being pressed. The stream
// is a call the screen does not wait for; leaving the screen stops it.
type statusScreen struct {
	detailScreen
	tenant string
	// cursor is where the stream follows from: the status's event cursor,
	// then the last event's.
	cursor string
	// following says a stream is open.
	following bool
	// waiting says the timer that follows again is armed, so there is one.
	waiting bool
	// gate holds back the reads events cause, so none is lost or doubled.
	gate eventGate
}

// newStatus makes a tenant's status screen and asks for the status.
func newStatus(c *ctx, tenant string) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Status of " + clean(tenant), ref: &v1.TenantStatus{Tenant: tenant}, loading: true}
	d.body = statusBody
	d.topic = topicStatus
	d.autoRefresh = c.refresh > 0
	d.crumbText = "status"
	d.cmd = "nopacs tenant status " + clean(tenant)
	d.refetch = func(c *ctx, id int, _ any) tea.Cmd { return getStatus(c, id, tenant) }
	s := statusScreen{detailScreen: d, tenant: tenant}
	return s, getStatus(c, s.id, tenant)
}

// wait arms the timer that follows the tenant's events again, unless it is
// armed.
func (s statusScreen) wait(c *ctx) (statusScreen, tea.Cmd) {
	if s.waiting {
		return s, nil
	}
	s.waiting = true
	return s, tickAfter(c, s.id, followAgainAfter)
}

// update applies a message: a status starts the stream once, an event
// asks for the status again and follows on, a stream that ended follows
// again after a wait; the rest is the detail screen's.
func (s statusScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case detailMsg:
		st, _ := msg.ref.(*v1.TenantStatus)
		s.ref, s.loading = st, false
		s.updated = c.now()
		if !s.following && st.GetEventCursor() != "" {
			s.cursor, s.following = st.GetEventCursor(), true
			return s, followEvents(c, s.id, s.tenant, s.cursor)
		}
		return s, nil
	case eventSeenMsg:
		s.cursor = msg.cursor
		if c.holds(s.id) {
			// Paused, or slow and not its turn, the screen asks nothing of
			// the server, the stream included: its timer follows on from
			// this cursor once it may, and reads nothing before.
			s.following = false
			return s.wait(c)
		}
		follow := followEvents(c, s.id, s.tenant, s.cursor)
		var now bool
		var wait tea.Cmd
		s.gate, now, wait = s.gate.arrive(c, s.id, s.loading)
		if !now {
			return s, tea.Batch(follow, wait)
		}
		s.loading = true
		return s, tea.Batch(getStatus(c, s.id, s.tenant), follow)
	case flushMsg:
		var now bool
		var wait tea.Cmd
		s.gate, now, wait = s.gate.flush(c, s.id, !c.paused, s.loading)
		if !now {
			return s, wait
		}
		s.loading = true
		return s, getStatus(c, s.id, s.tenant)
	case streamEndedMsg:
		s.following = false
		if c.refresh <= 0 {
			// Screens do not refresh themselves (Options.NoRefresh).
			return s, nil
		}
		return s.wait(c)
	case tickMsg:
		s.waiting = false
		if s.following || s.cursor == "" {
			return s, nil
		}
		slow := c.slow()
		if s.loading || c.holds(s.id) {
			return s.wait(c)
		}
		if slow {
			// Its turn: the status is read whole, and its answer follows on
			// from the feed's end; the timer is for a read that fails.
			s.loading = true
			s, again := s.wait(c)
			return s, tea.Batch(getStatus(c, s.id, s.tenant), again)
		}
		s.following = true
		return s, followEvents(c, s.id, s.tenant, s.cursor)
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// statusBody draws a status as a dashboard: the database's state on one line,
// then panels of what the tenant holds and how fast files move, its space in
// full, its receivers and senders, its replicas and retention, and what waits.
func statusBody(c *ctx, ref any) []string {
	st, _ := ref.(*v1.TenantStatus)
	lines := []string{c.st.bold("Database") + "  " + c.st.state(withDot(output.State(st.GetDatabaseState())))}
	panels := []panelSpec{holdsPanel(c, st), flowPanel(c, st), spacePanel(c, st, st.GetQuota(), true), nodesPanel(c, st, nil, false, noKeys, maxPanelNodes, false)}
	if len(st.GetReplicas()) > 0 || st.GetRetention() != nil {
		panels = append(panels, carePanel(c, st))
	}
	panels = append(panels, waitingPanel(c, st, st.GetQuota(), noKeys))
	return append(lines, panelGrid(c, panels, c.w)...)
}

// flowPanel is how fast files move through the tenant now, and how much waits
// in the incoming area against its limit.
func flowPanel(c *ctx, st *v1.TenantStatus) panelSpec {
	return panelSpec{title: "Flow", lines: func(inner int) []string {
		rate := func(files, bytes float64) string {
			return strconv.FormatFloat(files, 'f', 1, 64) + " files/s, " + output.Human(int64(bytes)) + "/s"
		}
		tp := st.GetThroughput()
		received, archived := rate(tp.GetFilesReceivedPerSecond(), tp.GetBytesReceivedPerSecond()), rate(tp.GetFilesArchivedPerSecond(), tp.GetBytesArchivedPerSecond())
		if tp.GetCountsWithheld() {
			received, archived = output.Withheld, output.Withheld
		}
		lines := labelRow(c, "Received", 8, received, inner)
		lines = append(lines, labelRow(c, "Archived", 8, archived, inner)...)
		in := st.GetCounts().GetIncomingBytes()
		if limit := st.GetIncomingLimitBytes(); limit > 0 {
			return append(lines, meterRows(c, "Incoming", 8, percentBar(in, limit, barCells), output.Human(in)+" of the "+output.Human(limit)+" limit", toneNone, inner)...)
		}
		return append(lines, labelRow(c, "Incoming", 8, output.Human(in)+" not yet archived, no limit set", inner)...)
	}}
}

// carePanel is each replica as a bar of the series it holds in step, and where
// retention stands.
func carePanel(c *ctx, st *v1.TenantStatus) panelSpec {
	return panelSpec{title: "Replicas and retention", lines: func(inner int) []string {
		nameW := 9
		for _, r := range st.GetReplicas() {
			nameW = max(nameW, width(clean(r.GetReplica())))
		}
		nameW = min(nameW, max(inner/3, 6))
		var lines []string
		for _, r := range st.GetReplicas() {
			lines = append(lines, replicaMeter(c, r, nameW, inner)...)
		}
		if rs := st.GetRetention(); rs != nil {
			due := num(rs.GetStudiesDue()) + " studies due"
			if rs.GetCountsWithheld() {
				due = "studies due " + output.Withheld
			}
			v := num(rs.GetRules()) + " rule(s), " + due + ", " + num(rs.GetActiveHolds()) + " hold(s)"
			if rs.GetPaused() {
				v += ", " + c.st.bad("paused") + ": " + rs.GetPauseReason()
			}
			lines = append(lines, labelRow(c, "Retention", nameW, v, inner)...)
		}
		return lines
	}}
}

// replicaMeter draws a replica as a bar of its series in step out of all it
// should hold, with the numbers under it.
func replicaMeter(c *ctx, r *v1.ReplicaStatus, nameW, inner int) []string {
	if r.GetCountsWithheld() {
		return meterRows(c, trunc(clean(r.GetReplica()), nameW), nameW, "", "copy of "+clean(r.GetPrimary())+", series "+output.Withheld, toneNone, inner)
	}
	total := r.GetSeriesInStep() + r.GetSeriesPending() + r.GetSeriesCopying()
	t := toneGood
	if r.GetSeriesPending()+r.GetSeriesCopying() > 0 {
		t = toneWarn
	}
	if r.GetSeriesDamaged() > 0 {
		t = toneBad
	}
	words := num(r.GetSeriesInStep()) + " of " + num(total) + " series in step, copy of " + clean(r.GetPrimary())
	if r.GetSeriesDamaged() > 0 {
		words += ", " + num(r.GetSeriesDamaged()) + " damaged"
	}
	bar := ""
	if total > 0 {
		bar = percentBar(r.GetSeriesInStep(), total, barCells)
	}
	return meterRows(c, trunc(clean(r.GetReplica()), nameW), nameW, bar, words, t, inner)
}
