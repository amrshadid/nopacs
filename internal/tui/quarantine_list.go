// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file builds the screens of a tenant's quarantine: the files held now,
// one held file drawn as panels (why it is held, what it is, and the two
// decisions), and the form that rejects one.

// newQuarantineList makes the list of a tenant's quarantined files held
// now, newest first; a file opens on its detail, where it is released or
// rejected.
func newQuarantineList(c *ctx, tenant string) (screen, tea.Cmd) {
	// st is the filter the list is under; the screens that decide the files
	// shown read it, so they decide what the list shows and nothing else.
	st := &heldFilters{}
	l := newList(c, topicQuarantine, "Quarantine of "+clean(tenant), []column{{"ID", 8, 26}, {"REASON", 8, 40}, {"RECEIVER", 8, 40}, {"DEVICE", 6, 30}, {"BYTES", 5, 10}, {"QUARANTINED", 11, 19}},
		"no file is held in quarantine")
	l.live = true
	l.watch = tenant
	l.crumbText = "quarantine"
	l.cmd = "nopacs quarantine list " + clean(tenant)
	l.cmdOf = func(listScreen) string {
		return strings.TrimSpace("nopacs quarantine list " + clean(tenant) + " " + st.flags())
	}
	l.openWhat = "decide"
	l.paneRows, l.pane = 9, func(c *ctx, l listScreen, sel *row) []string {
		lines := quarantinePane(c, l, sel)
		if st.any() {
			lines = append([]string{c.st.faint(trunc("filtered: "+clean(st.words())+"; f changes the filter", c.w))}, lines...)
		}
		return lines
	}
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return quarantinePage(c, l.id, l.gen, token, tenant, *st)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		f, _ := r.ref.(*v1.QuarantinedFile)
		return push(newQuarantineDetail(c, tenant, f), nil)
	}
	l.actions = allowed(c, tenant, append(quarantineListActions(tenant, st), action{key: "f", help: "filter by reason, cause, receiver or device", group: "Show",
		do: func(c *ctx, self screen, _ any) tea.Cmd {
			var seen []row
			if l, ok := self.(listScreen); ok {
				seen = l.rows
			}
			return newHeldFilterFlow(c, tenant, st, seen)
		}}))
	nl, cmd := l.start(c)
	return nl, cmd
}

// newQuarantineDetail makes the screen of one quarantined file, with the
// keys that release it or reject it, each of which asks first.
func newQuarantineDetail(c *ctx, tenant string, f *v1.QuarantinedFile) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Quarantined file " + clean(f.GetId()), ref: f}
	d.crumbText = f.GetId()
	d.cmd = "nopacs quarantine show " + clean(tenant) + " " + clean(f.GetId())
	d.topic = topicQuarantine
	d.panels = func(c *ctx, ref any) []panelSpec {
		f, _ := ref.(*v1.QuarantinedFile)
		return quarantinePanels(c, tenant, f)
	}
	d.actions = []action{
		{key: "r", help: "release", group: "Decide", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			f, _ := ref.(*v1.QuarantinedFile)
			return newReleaseFlow(c, tenant, f)
		}},
		{key: "d", help: "reject", group: "Decide", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			f, _ := ref.(*v1.QuarantinedFile)
			return push(newRejectFile(c, tenant, f.GetId()), nil)
		}},
	}
	d.actions = allowed(c, tenant, append(d.actions, heldFileActions(tenant)...))
	return d
}

// newRejectFile asks for the reason and for the file's id typed again, then
// rejects it: its bytes are removed for good and its record stays.
func newRejectFile(c *ctx, tenant, id string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Reject " + clean(id),
		intro: []string{
			"This removes the file's bytes for good; its record stays, with the reason.",
		},
		fields:   []formField{{label: "Type the id", hint: id}, {label: "Reason", hint: "why it is rejected"}},
		want:     id,
		confirms: true,
		verb:     "reject",
		pop:      2,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		reason := f.value(1)
		if reason == "" {
			return nil, fault.New(fault.Invalid, "say why the file is rejected")
		}
		return rejectFile(c, f.id, tenant, id, reason), nil
	}
	return f
}

// quarantinePanels are the panels of a quarantined file: why it is held, what
// it is, when, and while it is held what each decision does.
func quarantinePanels(c *ctx, tenant string, f *v1.QuarantinedFile) []panelSpec {
	why := []pair{{"Reason", output.QuarantineReason(f.GetReason())}, {"Means", quarantineWhy(f.GetReason())}}
	keys := make([]string, 0, len(f.GetDetails()))
	for k := range f.GetDetails() {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		why = append(why, pair{k, f.GetDetails()[k]})
	}
	why = append(why, pair{"Next", output.QuarantineNext(tenant, f)})
	kept := "yes: the bytes are kept, so it can be released"
	if !f.GetContentKept() {
		kept = "no: only its record is held"
	}
	caller := ""
	if cl := f.GetCaller(); cl != nil {
		caller = cl.GetCallingAeTitle()
		if cl.GetAddress() != "" {
			caller = orWords(caller, "a caller") + " from " + cl.GetAddress()
		}
	}
	panels := []panelSpec{
		rowsPanel(c, "Why", why),
		rowsPanel(c, "What", []pair{{"State", output.QuarantineState(f.GetState())}, {"Receiver", f.GetReceiver()}, {"Reception", f.GetReception()},
			{"Caller", caller}, {"Import job", f.GetImportJob()}, {"Size", output.Human(f.GetSizeBytes())}, {"Bytes kept", kept}}),
		rowsPanel(c, "When", []pair{{"Held", whenText(c, f.GetQuarantineTime())}, {"Decided", whenText(c, f.GetDecideTime())},
			{"Release why", f.GetReleaseReason()}, {"Released to", f.GetReleaseReception()}, {"Reject why", f.GetRejectReason()}}),
	}
	if f.GetState() == v1.QuarantineState_QUARANTINE_STATE_HELD {
		release, reject := decisionLines(f)
		panels = append(panels, rowsPanel(c, "The two decisions", []pair{{"r release", strings.TrimPrefix(release, "r: ")}, {"d reject", strings.TrimPrefix(reject, "d: ")}}))
	}
	// The UIDs and the checksum do not break, so their panel takes the whole
	// width, last, where scrolling reaches it.
	file := rowsPanel(c, "File", []pair{{"SOP class", f.GetSopClassUid()}, {"Instance", f.GetSopInstanceUid()}, {"Study", f.GetStudyInstanceUid()},
		{"Series", f.GetSeriesInstanceUid()}, {"Syntax", f.GetTransferSyntaxUid()}, {"SHA-256", f.GetSha256()}})
	file.wide = true
	return append(panels, file)
}
