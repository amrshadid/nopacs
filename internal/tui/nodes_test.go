package tui

import (
	"strings"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// addPeers puts a sender beside the lab's receiver: one node that sends in and
// one that is sent to.
func addPeers(f *fakeserver.Server) {
	addLab(f)
	addProfile(f, "lab1", "research")
	f.CreateSender("lab1", &v1.Sender{Name: "pacs1", Enabled: true, Type: &v1.Sender_Dimse{Dimse: &v1.DimseSender{
		Host: "pacs.example.org", Port: 104, CalledAeTitle: "PACS", CallingAeTitle: "NOPACS"}}})
	f.SetSenderHealth("lab1", "pacs1", &v1.SenderHealth{State: v1.SenderState_SENDER_STATE_UP, LastSuccessTime: timestamp(-3)})
	f.SetReceiverHealth("lab1", "scanner1", &v1.ReceiverHealth{State: v1.ReceiverState_RECEIVER_STATE_UP, Since: timestamp(-24)})
}

// TestNodesShowReceiversAndSendersTogether guards the nodes screen at both
// sizes: one table of what may send in and what is sent to, each with its
// direction, AE title, address, health as a dot with its word, and last
// activity, and the pane under it saying who may call or where it sends.
func TestNodesShowReceiversAndSendersTogether(t *testing.T) {
	forSizes2(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		r.key("1", "enter", "N")
		r.expect("DICOM nodes of lab1  [2 rows]", "DIRECTION", "AE TITLE", "HEALTH", "scanner1", "pacs1", "NOPACS", "PACS",
			"pacs.example.org", ":11199", "● up", "in", "out", "row 1 of 2")
		r.key("down")
		r.expect("pacs1", "Sends to  pacs.example.org", "$ nopacs receiver list lab1")
	})
}

// TestNodeCanBeSwitchedOffAndTested guards the actions on a node: t tries a
// sender step by step and says that a receiver is tried by sending to it, e
// asks for the name before it switches a node off, and the table then says
// disabled in a hollow dot's word.
func TestNodeCanBeSwitchedOffAndTested(t *testing.T) {
	r := newRig(t, 120, 40, addPeers)
	r.key("1", "enter", "N", "t")
	r.expect("a receiver is tried by sending it a study")
	r.key("down", "t")
	r.expect("Test of sender pacs1")
	r.key("esc", "e")
	r.expect("Switch off pacs1", "Its jobs are queued and wait")
	r.key("enter")
	r.expect("not done: type pacs1 exactly")
	r.typeText("pacs1")
	r.key("enter")
	r.expect("sender pacs1 switched off", "○ disabled")
	r.key("e")
	r.expect("Switch on pacs1")
}

// TestAddANodeWalksThroughTheDirection guards the guided form: the first step
// asks which direction and the name, the second asks for what that direction
// needs, the node is added switched off and shows in the table.
func TestAddANodeWalksThroughTheDirection(t *testing.T) {
	r := newRig(t, 120, 40, addPeers)
	r.key("1", "enter", "N", "a")
	r.expect("Add a DICOM node to lab1", "a receiver: it receives from a DICOM peer")
	r.fill("", "ct-2")
	r.key("enter")
	r.expect("Add DICOM receiver ct-2", "AE title", "Callers", "[main]")
	// Storage and de-identification are choices; the profile is the only one.
	r.key("tab", "tab")
	r.fill("CT2", "11200", "", "CT2")
	r.key("enter")
	r.expect("DICOM nodes of lab1  [3 rows]", "ct-2", "receiver ct-2 added, switched off")
	// The sender is the fifth of seven directions, reached from the first by
	// going left past the two nodes.
	r.key("a")
	r.key("left", "left", "left")
	r.key("tab")
	r.typeText("pacs2")
	r.key("enter")
	r.expect("Create sender pacs2", "Its AE title")
	r.fill("peer.example.org", "11112", "PEER", "NOPACS")
	r.key("enter")
	r.expect("DICOM nodes of lab1  [4 rows]", "pacs2")
	_ = time.Second
	if got := r.screen(); !strings.Contains(got, "disabled") {
		t.Errorf("a new node is not shown switched off:\n%s", got)
	}
}

// openNodes opens the nodes screen of the lab tenant for a caller that holds a
// key with the given grants.
func openNodes(t *testing.T, grants []keyGrant, setup func(*fakeserver.Server)) *rig {
	t.Helper()
	r := newKeyRig(t, 120, 40, grants, setup)
	r.key("enter", "enter")
	r.expect("Tenant lab1")
	r.key("N")
	r.expect("DICOM nodes of lab1")
	return r
}

// TestNodeKeysFollowTheRoleAndTheMaskOfTheCaller guards the keys of the nodes
// list: on/off and add are the admin's, test an operator's (a sender's test
// is still an admin's, said on press); an operator sees the nodes and is
// offered test alone; a masked admin may switch a receiver and add one, but
// is refused, before any call, a sender, where the server refuses it.
func TestNodeKeysFollowTheRoleAndTheMaskOfTheCaller(t *testing.T) {
	keys := []string{"on/off", "add a node", "test"}

	r := openNodes(t, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_OPERATOR}}, addPeers)
	helpOf(r, "DICOM nodes of lab1")
	r.refuse(keys[:2]...)
	r.expect("test")
	r.key("esc", "e")
	r.refuse("Switch")
	r.key("a")
	r.refuse("Add a DICOM node")

	r = openNodes(t, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, addPeers)
	helpOf(r, "DICOM nodes of lab1")
	r.expect(keys...)
	r.key("esc", "a", "left", "left", "left")
	r.expect("a sender: it sends to a DICOM peer")

	r = openNodes(t, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(addPeers))
	r.key("a")
	r.expect("a receiver: it receives from a DICOM peer")
	r.refuse("a sender: it sends to a DICOM peer")
	r.key("esc", "down", "e")
	r.expect("a masked key may not change a sender")
	r.refuse("Switch off pacs1")
	if got := r.calls("UpdateSender"); got != 0 {
		t.Errorf("a masked key's switch of a sender made %d calls", got)
	}
	r.key("up", "e")
	r.expect("Switch off scanner1")
}

// TestPortIsFrom1To65535 guards the port a person types into a node: the ends
// are accepted, one past the top and a longer number are refused.
func TestPortIsFrom1To65535(t *testing.T) {
	for in, want := range map[string]int32{"1": 1, "104": 104, "65535": 65535} {
		if got, err := parsePort(in); err != nil || got != want {
			t.Errorf("parsePort(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0", "65536", "65539", "100000", "-1", "+5", "1e3", " 80", "80a"} {
		if got, err := parsePort(in); err == nil {
			t.Errorf("parsePort(%q) = %d, want a refusal", in, got)
		}
	}
}

// TestNodesFollowThePagesOfReceivers guards a tenant with more receivers than
// one page holds: the table follows the pages and counts them all, and the add
// form's hint names the command with a space before the tenant.
func TestNodesFollowThePagesOfReceivers(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPeers(f)
		for i := range 130 {
			f.CreateReceiver("lab1", &v1.Receiver{Name: "extra-" + itoa(int64(1000+i)), Enabled: true, Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 12000 + int32(i), AeTitle: "X"}}})
		}
	})
	r.key("1", "enter")
	// The tenant's screen reads its nodes for its panel; the count is of the
	// nodes screen's own reads.
	before := r.calls("ListReceivers")
	r.key("N")
	r.expect("DICOM nodes of lab1  [132 rows]")
	if got := r.calls("ListReceivers") - before; got != 2 {
		t.Errorf("the receivers were read in %d calls, want 2 pages", got)
	}
	r.key("a")
	r.fill("", "ct-3")
	r.key("enter")
	r.expect("$ nopacs receiver create lab1 ct-3")
}
