// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestSettingOfSeveralLinesKeepsItsLines guards a setting of one entry a
// line: its form keeps the line breaks of a paste and of ctrl+j, and the
// request carries them, never spaces in their place.
func TestSettingOfSeveralLinesKeepsItsLines(t *testing.T) {
	r := newRig(t, 120, 40, nil)
	r.key("3")
	selectSetting(t, r, "api.cors-origins")
	r.key("enter")
	r.expect("Change api.cors-origins", "One entry a line")
	r.send(tea.PasteMsg{Content: "https://a.example\nhttps://b.example"})
	r.key("ctrl+j")
	r.typeText("https://c.example")
	r.key("enter")
	r.expect("Nothing is changed yet", "Set it")
	r.key("enter")
	var req v1.SetSettingRequest
	lastRequest(t, r, "SetSetting", &req)
	if got := req.GetSetting().GetValue(); got != "https://a.example\nhttps://b.example\nhttps://c.example" {
		t.Errorf("the value sent is %q, want its lines kept", got)
	}
}

// TestSettingFormRefusesTheValueThatApplies guards every settings form:
// enter on the value that applies now sends nothing, so an inherited value
// never becomes the scope's own by a key pressed.
func TestSettingFormRefusesTheValueThatApplies(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) { addTenants(f, 1) })
	r.key("1", "enter", "s")
	selectSetting(t, r, "quota.warn")
	r.key("enter", "enter")
	r.expect("nothing changed: 90% is what applies now")
	selectSettingAfterEsc(t, r, "receiver.allow-as-received")
	r.key("enter", "enter")
	r.expect("nothing changed: false is what applies now")
	if r.calls("SetSetting") != 0 {
		t.Error("the value that applies was sent as the tenant's own")
	}
}

// selectSettingAfterEsc leaves a form and moves the areas' cursor to a
// setting.
func selectSettingAfterEsc(t *testing.T, r *rig, name string) {
	t.Helper()
	r.key("esc")
	selectSetting(t, r, name)
}

// TestQueryResultsCleanedAfterAMark guards a node's answer drawn again when a
// study is marked: a control character in a value never reaches the screen.
func TestQueryResultsCleanedAfterAMark(t *testing.T) {
	r := openQuery(t, 120, 40, func(f *fakeserver.Server) {
		addPullNodes(f)
		f.SetQueryMatches([]*v1.QueryMatch{{Attributes: []*v1.QueryAttribute{attr("00100010", "PatientName", "EVIL\x1b[2J^NAME"),
			attr("0020000D", "StudyInstanceUID", queryUID1)}}})
	})
	r.pick(lblQLevel, "study")
	r.submit()
	r.expect("[1 row]")
	r.key("x")
	r.expect("[x]")
	for _, l := range r.lines() {
		if hasControl(l) {
			t.Fatalf("a line holds a control character after a mark: %q", l)
		}
	}
}

// TestQueryFormSaysANodeNotRead guards a query opened from a node the form
// did not read: it says so, rather than offering the first node read as if it
// were that one.
func TestQueryFormSaysANodeNotRead(t *testing.T) {
	r := newRig(t, 120, 40, addPullNodes)
	r.key("1", "enter", "N")
	r.exec(newQueryFlow(r.m.c, "lab1", "ghost"))
	r.record()
	r.expect("Node ghost is not among the 2 nodes read")
	r.exec(newRetrieveFlow(r.m.c, "lab1", "ghost", nil))
	r.record()
	r.expect("Node ghost is not among the 2 nodes read")
}

// TestNodesTryNeedsAnOperator guards t on the nodes list: an operator tries
// a node, and is told that testing a sender is an admin's, without a call.
func TestNodesTryNeedsAnOperator(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_OPERATOR}}, addPullNodes)
	r.key("enter", "enter", "N")
	for range 6 {
		if strings.Contains(selectedLine(r), "pacs1") {
			break
		}
		r.key("down")
	}
	r.key("t")
	r.expect("testing a sender is an admin's on the tenant")
	if r.calls("TestSender") != 0 {
		t.Error("an operator's test of a sender was sent")
	}
	for range 6 {
		if strings.Contains(selectedLine(r), "pacs-lab") {
			break
		}
		r.key("down")
	}
	r.key("t")
	r.expect("Try of node pacs-lab")
}

// TestInstallationWebhookOffersTheFeedsTypes guards the event types an
// installation's webhook offers: the four of the installation's feed.
func TestInstallationWebhookOffersTheFeedsTypes(t *testing.T) {
	r := newRig(t, 200, 40, addLab)
	r.key("9", "a")
	r.focus(lblHookTypes)
	r.key("enter")
	r.expect("key-changed", "grant-changed", "tenant-changed", "config-changed")
	r.refuse("study-settled", "job-step")
}

// TestInstallationEventsCursorKeepsItsRowUnderAFilter guards the cursor
// while events come under a / filter: it stays on the row being read, an
// event the filter hides moving nothing.
func TestInstallationEventsCursorKeepsItsRowUnderAFilter(t *testing.T) {
	r := newRig(t, 140, 40, instSetup)
	r.key("7", "/")
	r.typeText("tenant")
	r.key("enter", "down")
	before := selectedLine(r)
	id := r.m.top().sid()
	r.send(deliverMsg{to: id, msg: instEventMsg{cursor: "i9", ev: &v1.Event{Type: v1.EventType_EVENT_TYPE_KEY_CHANGED, Time: timestamp(-1),
		Payload: &v1.Event_KeyChanged{KeyChanged: &v1.KeyChanged{Key: "k00000000888", Change: v1.KeyChange_KEY_CHANGE_REVOKED, AuditEntry: "au-9"}}}}})
	if after := selectedLine(r); after != before {
		t.Errorf("an event the filter hides moved the cursor from %q to %q", before, after)
	}
	r.send(deliverMsg{to: id, msg: instEventMsg{cursor: "i10", ev: &v1.Event{Type: v1.EventType_EVENT_TYPE_TENANT_CHANGED, Time: timestamp(-1),
		Payload: &v1.Event_TenantChanged{TenantChanged: &v1.TenantChanged{Tenant: "lab3", Change: v1.TenantChange_TENANT_CHANGE_CREATED, AuditEntry: "au-10"}}}}})
	if after := selectedLine(r); after != before {
		t.Errorf("an event the filter shows moved the cursor off its row: %q, then %q", before, after)
	}
}
