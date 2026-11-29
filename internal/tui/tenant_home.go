package tui

import (
	"sort"
	"strings"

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

// keyOrder is the order the keys of a tenant's screen are offered in, most used
// first, so the footer shows the ones that matter when it cannot show all.
const keyOrder = "cNtehromnwsgabyilxfpuzvd"

// keyGroups say what each key of a tenant's screen is for, in the words of the
// task: the screen lists the keys the caller may use, a group at a time.
var keyGroups = []struct {
	name string
	keys string
}{
	{"Explore", "cNm"},
	{"Data in", "rehoq"},
	{"Data out", "nwy"},
	{"Care", "tbilxfu"},
	{"De-identify", "pz"},
	{"Admin", "gsavd"},
}

// newTenantDetail makes the screen of one tenant and asks for what it shows.
// fetch is true when only the name is known and the rest must be asked for.
func newTenantDetail(c *ctx, t *v1.Tenant, fetch bool) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Tenant " + clean(t.GetName()), ref: t}
	d.crumbText = t.GetName()
	d.topic = topicTenant
	d.autoRefresh = c.refresh > 0
	d.cmd = "nopacs tenant show " + clean(t.GetName()) + "     (and: nopacs tenant status " + clean(t.GetName()) + ")"
	d.refetch = func(c *ctx, id int, ref any) tea.Cmd {
		t, _ := ref.(*v1.Tenant)
		return getTenant(c, id, t.GetName())
	}
	d.actions = []action{
		{key: "g", help: "grants", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			t, _ := ref.(*v1.Tenant)
			s, cmd := newGrantList(c, grantFilter{scope: tenantScope(t.GetName())})
			return push(s, cmd)
		}},
		{key: "s", help: "settings", need: v1.Role_ROLE_READER, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			t, _ := ref.(*v1.Tenant)
			s, cmd := newTenantSettings(c, t.GetName())
			return push(s, cmd)
		}},
		{key: "a", help: "audit", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			t, _ := ref.(*v1.Tenant)
			s, cmd := newAuditList(c, tenantScope(t.GetName()))
			return push(s, cmd)
		}},
		{key: "d", help: "remove", installation: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			t, _ := ref.(*v1.Tenant)
			s, cmd := newRemoveTenant(c, t.GetName(), 2)
			return push(s, cmd)
		}},
	}
	d.actions = append(d.actions, tenantActions(c, t.GetName())...)
	d.actions = allowed(c, t.GetName(), d.actions)
	sort.SliceStable(d.actions, func(i, j int) bool {
		return strings.Index(keyOrder, d.actions[i].key) < strings.Index(keyOrder, d.actions[j].key)
	})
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
		if c.topID != s.id || s.loading || c.paused {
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

// has says whether the caller may press a key on this screen.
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
		nodesPanel(c, s.status, s.nodes, s.nodesLoaded, s.has),
		waitingPanel(c, s.status, quota, s.has),
	}, c.w)...)
	keys := keyColumns(c, s.keyGroupsShown(), c.w)
	if len(lines)+1+len(keys) > c.bodyHeight() {
		// On a short terminal the groups go one to a line, which takes half the
		// height of columns, so the keys stay on the screen without scrolling.
		keys = keyRows(c, s.keyGroupsShown(), c.w)
	}
	if len(lines)+1+len(keys) <= c.bodyHeight() {
		// A blank line sets the keys off from the panels when there is room.
		lines = append(lines, "")
	}
	return append(lines, keys...)
}

// keyGroupsShown are the keys the caller may use, a group at a time, so a
// person sees what the tenant offers and which key opens it.
func (s tenantScreen) keyGroupsShown() []keyColumn {
	help := map[string]string{}
	for _, a := range s.actions {
		help[a.key] = a.help
	}
	var out []keyColumn
	for _, g := range keyGroups {
		col := keyColumn{heading: g.name}
		for _, k := range g.keys {
			if h, ok := help[string(k)]; ok {
				col.keys = append(col.keys, keyHelp{string(k), h})
			}
		}
		out = append(out, col)
	}
	return out
}
