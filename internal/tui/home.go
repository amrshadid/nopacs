// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// maxHomeTenants is how many tenants the home screen asks the status of when
// the caller holds grants on single tenants only; an installation reader gets
// one page of every tenant's status in one call.
const maxHomeTenants = 12

// summaryMsg is the answer of the call that reads what the installation holds:
// the status of each tenant the caller may see, or why it could not be read.
type summaryMsg struct {
	gen     int
	tenants []*v1.TenantStatus
	more    bool
	err     string
}

// summaryCall reads the status of the tenants the caller may see. It is a call
// the home screen follows rather than waits for, and a failure comes back as
// text on the screen, not as an error on the bottom line: a key that may not
// read a status still has a menu.
func summaryCall(c *ctx, owner, gen int) tea.Cmd {
	cl, acc := c.client, c.acc
	return c.follow(owner, func(ctx context.Context) tea.Msg {
		fail := func(err error) tea.Msg { return summaryMsg{gen: gen, err: fault.Message(err)} }
		if acc.onInstallation(v1.Role_ROLE_READER) {
			res, err := client.Call(ctx, cl, "status", func(ctx context.Context) (*v1.GetStatusResponse, error) {
				return cl.Monitor.GetStatus(ctx, &v1.GetStatusRequest{Scope: installationScope(), PageSize: 50})
			})
			if err != nil {
				return fail(err)
			}
			return summaryMsg{gen: gen, tenants: res.GetTenants(), more: res.GetNextPageToken() != ""}
		}
		names := make([]string, 0, len(acc.tenants))
		for n := range acc.tenants {
			names = append(names, n)
		}
		sort.Strings(names)
		out := summaryMsg{gen: gen}
		for i, n := range names {
			if i == maxHomeTenants {
				out.more = true
				break
			}
			res, err := client.Call(ctx, cl, "status", func(ctx context.Context) (*v1.GetStatusResponse, error) {
				return cl.Monitor.GetStatus(ctx, &v1.GetStatusRequest{Scope: tenantScope(n)})
			})
			if err != nil {
				return fail(err)
			}
			out.tenants = append(out.tenants, res.GetTenants()...)
		}
		return out
	})
}

// start asks for the summary afresh; a caller with no grant has nothing to ask
// for.
func (m menuScreen) start(c *ctx) (menuScreen, tea.Cmd) {
	if !c.acc.anyGrant() {
		return m, nil
	}
	m.gen++
	m.asked, m.loading = true, true
	cmd := summaryCall(c, m.id, m.gen)
	if c.refresh > 0 && !m.ticking {
		m.ticking = true
		cmd = tea.Batch(cmd, tick(c, m.id))
	}
	return m, cmd
}

// receiversText words a tenant's receivers: how many are up, and how many are
// not.
func receiversText(st *v1.TenantStatus) string {
	rs := st.GetReceivers()
	if len(rs) == 0 {
		return "none"
	}
	up, down := 0, 0
	for _, r := range rs {
		switch r.GetHealth().GetState() {
		case v1.ReceiverState_RECEIVER_STATE_UP, v1.ReceiverState_RECEIVER_STATE_IDLE:
			up++
		case v1.ReceiverState_RECEIVER_STATE_DOWN:
			down++
		}
	}
	text := itoa(int64(up)) + " up"
	if down > 0 {
		text += ", " + itoa(int64(down)) + " down"
	}
	if other := len(rs) - up - down; other > 0 {
		text += ", " + itoa(int64(other)) + " starting"
	}
	return text
}

// receiversTone is the tone of a receivers cell: bad when one is down, a
// warning when one is starting, gray when there is none, good otherwise.
func receiversTone(text string) tone {
	switch {
	case strings.Contains(text, "down"):
		return toneBad
	case strings.Contains(text, "starting"):
		return toneWarn
	case text == "none":
		return toneOff
	}
	return toneGood
}

// homeCols are the columns of the tenants table of the home screen. The last
// columns are the first left out on a narrow terminal, so the ones a person
// acts on come before the long counts.
var homeCols = []column{
	{name: "TENANT", min: 8, max: 24},
	{name: "PATIENTS", min: 8, max: 9},
	{name: "STUDIES", min: 8, max: 9},
	{name: "SERIES", min: 5, max: 9},
	{name: "INSTANCES", min: 9, max: 12},
	{name: "RECEIVERS", min: 11, max: 26},
	{name: "HELD", min: 4, max: 8},
}

// homeRows are the cells of each tenant's row. A tenant whose database does not
// answer says so in its name cell, with no counts.
func homeRows(sts []*v1.TenantStatus) [][]string {
	rows := make([][]string, 0, len(sts))
	for _, st := range sts {
		name := clean(st.GetTenant())
		n := st.GetCounts()
		rcv := receiversText(st)
		rcv = dotGlyph(receiversTone(rcv)) + " " + rcv
		if n == nil {
			rows = append(rows, []string{name + " (" + clean(output.State(st.GetDatabaseState())) + ")", "-", "-", "-", "-", rcv, "-"})
			continue
		}
		rows = append(rows, []string{name, num(n.GetPatients()), num(n.GetStudies()), num(n.GetSeries()), num(n.GetInstances()),
			rcv, num(n.GetQuarantinedFiles())})
	}
	return rows
}

// roleText words what the caller may do: the local operator everything, a key
// its grants, one per line of text.
func roleText(p *v1.Principal) string {
	if p.GetLocalOperator() != nil {
		return "everything: the local operator"
	}
	var gs []string
	for _, g := range p.GetGrants() {
		scope := "the installation"
		if t := g.GetScope().GetTenant(); t != "" {
			scope = "tenant " + t
		}
		gs = append(gs, output.Role(g.GetRole())+" on "+scope)
	}
	if len(gs) == 0 {
		return "no grant"
	}
	text := strings.Join(gs, ", ")
	if p.GetKey().GetMasked() {
		text += "; masked key: values read from files are withheld"
	}
	return text
}

// homeHead is the top of the home screen: the name, the server and its
// version, who is connected and what that caller may do, and the warning when
// the server's build differs from the program's.
func (m menuScreen) homeHead(c *ctx, who *v1.Principal, caller string, withBanner, compact bool) []string {
	w := c.w
	label := func(s string) string { return c.st.bold(padRight(s, 11)) }
	// The card is as wide as the terminal allows up to 78 cells. It stands under
	// the banner, never beside it, so the name reads first and the card second.
	outer := min(w-4, 78)
	room := max(outer-15, 1)
	version := "unknown"
	if c.server.Version != "" {
		version = clean(c.server.Version)
	}
	texts := []string{label("Server") + trunc(clean(c.where), room), label("Version") + trunc(version, room)}
	if who != nil {
		texts = append(texts, label("Signed in")+trunc(clean(caller), room))
		// What the key may do is read whole: a masked key's line says what is
		// withheld from it, so it wraps under its label instead of being cut.
		for i, l := range wrap(clean(roleText(who)), room) {
			head := label("Access")
			if i > 0 {
				head = strings.Repeat(" ", 11)
			}
			texts = append(texts, head+l)
		}
	}
	var lines []string
	banner := []string(nil)
	if withBanner {
		banner = bannerLines(c)
	}
	title := "NoPACs · medical imaging archive"
	box := card(c, outer, title, texts)
	if compact {
		// The frame's own title line already names the program: on a low terminal
		// the facts stand without the box, two lines shorter.
		box = texts
	}
	switch {
	case banner != nil:
		lines = append(banner, indented(box)...)
	default:
		lines = indented(box)
	}
	if warn := versionWarning(c.server); warn != "" {
		for _, l := range wrap(clean(warn), max(w-2, 10)) {
			lines = append(lines, "  "+c.st.bad(l))
		}
	}
	return lines
}

// indented puts the two-cell margin of the home screen before each line.
func indented(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = "  " + l
	}
	return out
}

// summaryLines draws what the installation holds, in at most room lines: the
// tenants table, then what waits for a decision.
func (m menuScreen) summaryLines(c *ctx, room int) []string {
	if room < 3 || !m.asked || !c.acc.anyGrant() {
		return nil
	}
	lines := []string{"  " + c.st.bold("What the archive holds")}
	switch {
	case m.sumErr != "":
		return append(lines, "  "+c.st.faint(trunc("could not read it: "+clean(m.sumErr), max(c.w-2, 1))))
	case m.loading && m.tenants == nil:
		return append(lines, "  "+c.st.faint("reading the archive"))
	case len(m.tenants) == 0:
		return append(lines, "  "+c.st.faint(trunc("no tenant yet: an admin makes one with \"nopacs tenant create <name>\"", max(c.w-2, 1))))
	}
	rows := homeRows(m.tenants)
	var held int64
	for _, st := range m.tenants {
		held += st.GetCounts().GetQuarantinedFiles()
	}
	// The summary never takes more than room lines: a line that does not fit is
	// left out, never drawn over the menu below it. What goes first is the line
	// that counts the tenants not shown, then the line about held files, then
	// tenant rows down to one.
	budget := room - 2
	shown, heldOn, allowMore := len(rows), held > 0, true
	fits := func() bool {
		more := allowMore && (shown < len(rows) || m.more)
		return shown+boolLines(heldOn)+boolLines(more) <= budget
	}
fit:
	for !fits() {
		switch {
		case shown > 1:
			shown--
		case allowMore:
			allowMore = false
		case heldOn:
			heldOn = false
		default:
			break fit
		}
	}
	extra := len(rows) - shown
	cells := make([]row, len(rows))
	for i, r := range rows {
		cells[i] = row{cells: r}
	}
	widths := layout(homeCols, cells[:shown], c.w-2)
	head := make([]string, len(widths))
	for i, wd := range widths {
		head[i] = fitCell(homeCols[i].name, wd)
	}
	lines = append(lines, c.st.bold("  "+strings.Join(head, "  ")))
	for i := range shown {
		cs := make([]string, len(widths))
		for j, wd := range widths {
			cs[j] = fitCell(rows[i][j], wd)
			switch {
			case j == 5:
				cs[j] = c.st.paint(receiversTone(rows[i][j][len(dotOn)+1:]), cs[j])
			case j == 6 && rows[i][j] != "0" && rows[i][j] != "-":
				cs[j] = c.st.warn(cs[j])
			}
		}
		lines = append(lines, "  "+strings.Join(cs, "  "))
	}
	if allowMore && (extra > 0 || m.more) {
		more := "and " + itoa(int64(max(extra, 0))) + " more tenants: open Tenants"
		if extra <= 0 {
			more = "more tenants than are shown: open Tenants"
		}
		lines = append(lines, "  "+c.st.faint(trunc(more, max(c.w-2, 1))))
	}
	if heldOn {
		text := num(held) + " quarantined file(s) wait for a decision: open a tenant, then choose quarantine"
		lines = append(lines, "  "+c.st.warn(trunc(text, max(c.w-2, 1))))
	}
	return lines
}

// boolLines is the number of lines a part of the summary takes: one when it is
// drawn, none when it is left out.
func boolLines(on bool) int {
	if on {
		return 1
	}
	return 0
}

// view draws the home screen: the head, the summary of the archive and the
// menu, the menu always whole and the tenants taking the room that is left.
func (m menuScreen) view(c *ctx) []string {
	var who *v1.Principal
	var caller string
	if c.acc != nil || c.server.Version != "" {
		who, caller = m.who, m.caller
	}
	lines := m.homeHead(c, who, caller, false, false)
	menu := m.menuLines(c)
	// Two blank lines separate the head, the summary and the menu.
	room := c.bodyHeight() - len(lines) - len(menu) - 2
	// The mark is drawn above the card when there is room for it,
	// with the summary keeping its heading, its column heads, a tenant and the
	// line about held files. The mark costs a line more than it shows, so
	// the blank line under the card goes: the card's edge already sets the
	// summary off.
	gap := true
	// The summary needs its heading, its column heads, a tenant, the line about
	// held files and, with several tenants, the line that counts those not shown.
	// When the menu leaves less than that even with the blank line under the
	// card given up, the card gives up its frame: the facts stand without the
	// box, two lines shorter.
	need := 3
	if len(m.tenants) > 1 {
		need++
	}
	for _, st := range m.tenants {
		if st.GetCounts().GetQuarantinedFiles() > 0 {
			need++
			break
		}
	}
	if room+1 < need && c.acc.anyGrant() {
		if compact := m.homeHead(c, who, caller, false, true); len(compact) < len(lines) {
			room += len(lines) - len(compact)
			lines = compact
		}
	}
	if banner := len(bannerLines(c)); banner > 0 {
		with := m.homeHead(c, who, caller, true, false)
		extra := len(with) - len(lines)
		credit := 1
		// The summary needs its heading, its column heads, a tenant and the line
		// about held files, and a line for the tenants not shown when there are
		// several.
		need := 4
		if len(m.tenants) > 1 {
			need = 5
		}
		if room-extra+credit >= need {
			lines, room, gap = with, room-extra+credit, false
		}
	}
	// The summary is worth more than the blank line between the card and it:
	// on a 24-row terminal the menu leaves room for the summary's heading, its
	// column heads and one tenant only when that line goes.
	if gap && room == 2 {
		gap, room = false, 3
	}
	if sum := m.summaryLines(c, room); len(sum) > 0 {
		if gap {
			lines = append(lines, "")
		}
		lines = append(lines, sum...)
	}
	return append(append(lines, ""), menu...)
}

// menuLines draws the menu: each screen the caller may open, numbered.
func (m menuScreen) menuLines(c *ctx) []string {
	if len(m.items) == 0 {
		return []string{"  " + c.st.faint(trunc("This key holds no grant, so there is nothing to open. Ask an admin for one.", max(c.w-2, 1)))}
	}
	// The labels are the places' titles: the column is as wide as the
	// longest, with two spaces before the words about each.
	labelW := 0
	for _, it := range m.items {
		labelW = max(labelW, width(it.label)+2)
	}
	room := max(c.w-8-labelW, 1)
	var lines []string
	for i, it := range m.items {
		line := "  " + itoa(int64(i+1)) + "  " + padRight(it.label, labelW) + c.st.faint(trunc(it.about, room))
		if i == m.cursor {
			line = c.st.reverse(fit("> "+itoa(int64(i+1))+"  "+padRight(it.label, labelW)+trunc(it.about, room), c.w))
		}
		lines = append(lines, line)
	}
	if !c.acc.anyGrant() {
		lines = append(lines, "  "+c.st.faint(trunc("This key holds no grant, so only the contexts open. Ask an admin for one.", max(c.w-2, 1))))
	}
	return lines
}

// command is the command line's way to the same summary.
func (menuScreen) command(*ctx) string {
	return "nopacs tenant list   (and: nopacs tenant status <tenant>)"
}

// crumb names the home screen in the path.
func (menuScreen) crumb() string { return "home" }
