// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// tenantScreen is the screen of one tenant, drawn as a dashboard: a line of
// what it is, then panels of what it holds, its space, its DICOM nodes and what
// waits for a decision, then the keys that open everything it has, grouped by
// what a person comes to do. The panels come from the tenant's status and its
// node list, asked for beside the tenant itself.
type tenantScreen struct {
	detailScreen
	tenant string
	status *v1.TenantStatus
	// nodes are the rows of the tenant's receivers and senders, and
	// nodesLoaded says they have been read.
	nodes       []row
	nodesLoaded bool
}

// newTenantDetail makes the screen of one tenant and asks for what it shows.
// fetch is true when only the name is known and the rest must be asked for.
// Its places, those the caller may use, stand under the panels as an arrow
// list grouped by what a person comes to do, reached by the arrows and enter.
func newTenantDetail(c *ctx, t *v1.Tenant, fetch bool) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Tenant " + clean(t.GetName()), ref: t}
	d.crumbText = t.GetName()
	d.topic = topicTenant
	d.purpose = placePurposes["tenant"]
	d.autoRefresh = c.refresh > 0
	d.cmd = "nopacs tenant show " + clean(t.GetName()) + "     (and: nopacs tenant status " + clean(t.GetName()) + ")"
	d.refetch = func(c *ctx, id int, ref any) tea.Cmd {
		t, _ := ref.(*v1.Tenant)
		return getTenant(c, id, t.GetName())
	}
	d.actions = allowed(c, t.GetName(), placeActions(c, "tenant", placeArgs{tenant: t.GetName()}))
	d.arrowsOnly = true
	s := tenantScreen{detailScreen: d, tenant: t.GetName()}
	s.body = s.dashboard
	first := []tea.Cmd{getStatus(c, s.id, s.tenant), s.readNodes(c)}
	if c.refresh > 0 {
		first = append(first, tick(c, s.id))
	}
	if !fetch {
		return s, tea.Batch(first...)
	}
	s.loading = true
	return s, tea.Batch(append(first, s.refetch(c, s.id, t))...)
}

// readNodes asks for the tenant's receivers and senders for the nodes panel,
// when the caller may read them; the panel shows the status's receivers and
// senders until they come.
func (s tenantScreen) readNodes(c *ctx) tea.Cmd {
	if !c.acc.onTenant(s.tenant, v1.Role_ROLE_READER) {
		return nil
	}
	return nodesPage(c, s.id, 0, s.tenant)
}

// update takes the tenant's status and its nodes when they arrive, asks for
// them again with the tenant on a reload, and leaves the rest to the detail
// screen.
func (s tenantScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case detailMsg:
		if st, ok := msg.ref.(*v1.TenantStatus); ok {
			s.status = st
			s.updated = c.now()
			s.body = s.dashboard
			return s, nil
		}
	case pageMsg:
		s.nodes, s.nodesLoaded = msg.rows, true
		s.body = s.dashboard
		return s, nil
	case tickMsg:
		// The tenant's counts, nodes and space are read again while it is the
		// screen in front and the refresh is not paused.
		again := tick(c, s.id)
		if c.topID != s.id || s.loading || c.holds(s.id) {
			return s, again
		}
		next, fetch := s.update(c, reloadMsg{})
		return next, tea.Batch(again, fetch)
	case reloadMsg:
		next, cmd := s.detailScreen.update(c, msg)
		if d, ok := next.(detailScreen); ok {
			s.detailScreen = d
		}
		return s, tea.Batch(cmd, getStatus(c, s.id, s.tenant), s.readNodes(c))
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// has says whether the caller may open the place whose registry key is given
// from this screen.
func (s tenantScreen) has(key string) bool {
	for _, a := range s.actions {
		if a.key == key {
			return true
		}
	}
	return false
}

// dashboard draws the tenant's screen: what it is on one line, the panels,
// and the keys in their groups.
func (s tenantScreen) dashboard(c *ctx, ref any) []string {
	t, _ := ref.(*v1.Tenant)
	// The name is in the title above; the line says what kind of tenant it is
	// and whether it answers.
	lines := hangLines(c.st.state(withDot(output.State(t.GetState())))+" · ", output.Database(t.GetDatabaseType())+" database · created "+
		output.Time(t.GetCreateTime(), c.loc), c.w)
	if t.GetStateReason() != "" {
		lines = append(lines, hangLines("why: ", clean(t.GetStateReason()), c.w)...)
	}
	quota := s.status.GetQuota()
	if quota == nil {
		quota = t.GetQuota()
	}
	lines = append(lines, panelGrid(c, []panelSpec{
		holdsPanel(c, s.status),
		spacePanel(c, s.status, quota, false),
		nodesPanel(c, s.status, s.nodes, s.nodesLoaded, s.has, tenantNodesShown(c), c.h < tallTenantHeight),
		waitingPanel(c, s.status, quota, s.has),
	}, c.w)...)
	return lines
}
