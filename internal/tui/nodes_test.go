// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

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
// sender step by step and says that a receiver is tried by sending to it, s
// asks for the name before it switches a node off, and the table then says
// disabled in a hollow dot's word.
func TestNodeCanBeSwitchedOffAndTested(t *testing.T) {
	r := newRig(t, 120, 40, addPeers)
	r.key("1", "enter", "N", "t")
	r.expect("a receiver is tried by sending it a study")
	r.key("down", "t")
	r.expect("Test of sender pacs1")
	r.key("esc", "s")
	r.expect("Switch off pacs1", "Its jobs are queued and wait")
	r.key("enter")
	r.expect("not done: type pacs1 exactly")
	r.typeText("pacs1")
	r.key("enter")
	r.expect("sender pacs1 switched off", "○ disabled")
	r.key("s")
	r.expect("Switch on pacs1")
}

// TestAddANodeWalksThroughTheDirection guards the guided add: the first step
// asks which kind, each kind then opens its own tested flow (a receiver, a
// sender), and what was added stands in the table switched off, the sender
// only after its test passed and Add was chosen.
func TestAddANodeWalksThroughTheDirection(t *testing.T) {
	r := newRig(t, 120, 40, addPeers)
	r.key("1", "enter", "N", "a")
	r.expect("Add a DICOM node to lab1", "a receiver: it lets a scanner or a PACS send studies in", "a sender: a peer this tenant sends studies to",
		"$ nopacs receiver create lab1 NAME")
	r.submit()
	r.expect("Add a receiver to lab1", "Callers")
	r.put(lblName, "ct-2")
	r.put(lblAET, "CT2")
	r.put(lblPort, "11200")
	r.put(lblCallers, "CT2")
	r.submit()
	r.expect("Every step passed", "port 11200 can be bound")
	r.key("enter")
	r.expect("What the sender must set to reach receiver ct-2", "CT2")
	r.key("enter", "esc")
	r.expect("DICOM nodes of lab1  [3 rows]", "ct-2")
	r.key("a")
	r.pick("It is", directions[dirSender])
	r.expect("$ nopacs sender create lab1 NAME --type dimse")
	r.submit()
	r.expect("Add a sender to lab1", "$ nopacs sender create lab1 NAME --type dimse")
	r.put(lblName, "pacs2")
	r.put(lblSHost, "peer.example.org")
	r.put(lblPort, "11112")
	r.put(lblSCalled, "PEER")
	r.submit()
	r.expect("Every step passed", "> Add")
	if got := r.calls("CreateSender"); got != 1 {
		t.Fatalf("the test made %d CreateSender calls, want 1", got)
	}
	r.key("enter")
	r.expect("What the peer must allow so sender pacs2 can send to it")
	r.key("enter")
	r.expect("Sender pacs2")
	r.key("esc")
	r.expect("DICOM nodes of lab1  [4 rows]", "pacs2")
	if got := r.screen(); !strings.Contains(got, "disabled") {
		t.Errorf("a new sender is not shown switched off:\n%s", got)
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
// list: switch, change, remove and add are the admin's, test an operator's (a sender's test
// is still an admin's, said on press); an operator sees the nodes and is
// offered test alone; a masked admin may switch a receiver and add one, but
// is refused, before any call, a sender, where the server refuses it.
func TestNodeKeysFollowTheRoleAndTheMaskOfTheCaller(t *testing.T) {
	keys := []string{"switch on or off", "add a node:", "test:", "change:", "remove:"}

	r := openNodes(t, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_OPERATOR}}, addPeers)
	helpOf(r, "DICOM nodes of lab1")
	r.refuse("add a node:", "change:", "remove:")
	requirePlaces(t, r, false, "switch on or off")
	r.expect("test:")
	r.key("esc", "s")
	r.refuse("Switch")
	r.key("e")
	r.refuse("Change receiver")
	r.key("a")
	r.refuse("Add a DICOM node")

	r = openNodes(t, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, addPeers)
	helpOf(r, "DICOM nodes of lab1")
	for _, k := range keys {
		if strings.HasSuffix(k, ":") {
			r.expect(k)
		} else {
			requirePlaces(t, r, true, k)
		}
	}
	r.key("esc", "a")
	r.pick("It is", directions[dirSender])
	r.expect("$ nopacs sender create lab1 NAME --type dimse")

	r = openNodes(t, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(addPeers))
	r.key("a")
	r.expect("a receiver: it lets a scanner or a PACS send studies in")
	f := r.formOnTop()
	if got := f.fields[f.index("It is")].choices; len(got) != 1 {
		t.Errorf("a masked key is offered %d kinds to add, want only the receiver", len(got))
	}
	r.key("esc", "down", "s")
	r.expect("a masked key may not change a sender")
	r.key("e")
	r.expect("a masked key may not change a sender")
	r.refuse("Switch off pacs1")
	if got := r.calls("UpdateSender"); got != 0 {
		t.Errorf("a masked key's switch of a sender made %d calls", got)
	}
	r.key("up", "s")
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
	r.submit()
	r.expect("Add a receiver to lab1", "$ nopacs receiver create lab1 NAME --test-only")
}
