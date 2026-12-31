// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"
	"slices"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestAddReceiverChecksTheNameInTheForm guards the name of a receiver: a name
// the server would refuse (a space, a capital) is refused in the form with the
// server's own rule, the cursor goes to the Name field, the refusal is on the
// screen once, and no call is made.
func TestAddReceiverChecksTheNameInTheForm(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		r.key("1", "enter", "r", "a")
		r.put(lblName, "CT Scanner")
		r.put(lblAET, "CT9")
		r.submit()
		r.expectJoined(`Name: "CT Scanner" is not a name`)
		if f := r.formOnTop(); f.fields[f.focus].label != lblName {
			t.Errorf("the cursor is on %q, want the Name field", f.fields[f.focus].label)
		}
		if n := strings.Count(strings.Join(strings.Fields(r.screen()), " "), "is not a name"); n != 1 {
			t.Errorf("the refusal is on the screen %d times, want once:\n%s", n, r.screen())
		}
		if n := r.calls("CreateReceiver"); n != 0 {
			t.Errorf("%d CreateReceiver calls for a name refused in the form", n)
		}
	})
}

// TestAddReceiverRefusalMovesTheCursorToTheWrongField guards a field left
// empty that the receiver needs: the form names it, puts the cursor on it,
// and does not leave the cursor on the last field.
func TestAddReceiverRefusalMovesTheCursorToTheWrongField(t *testing.T) {
	r := newRig(t, 100, 30, addPeers)
	r.key("1", "enter", "r", "a")
	r.put(lblName, "ct-9")
	r.submit()
	r.expect("AE title: the AE title is required")
	if f := r.formOnTop(); f.fields[f.focus].label != lblAET {
		t.Errorf("the cursor is on %q, want the AE title field", f.fields[f.focus].label)
	}
}

// TestFormFootersSayWhatEnterDoes guards the footer of a form: enter moves to
// the next field until the last one, where it does the form's verb.
func TestFormFootersSayWhatEnterDoes(t *testing.T) {
	r := newRig(t, 100, 30, addPeers)
	r.key("1", "enter", "r", "a")
	r.focus(lblName)
	if got := joinKeys(r.m.top().keys()); !strings.Contains(got, "enter next field") || strings.Contains(got, "enter test") {
		t.Errorf("on the first field the keys are %q, want enter to go to the next field", got)
	}
	r.focus(lblEnabled)
	if got := joinKeys(r.m.top().keys()); !strings.Contains(got, "enter test") || strings.Contains(got, "enter next field") {
		t.Errorf("on the last field the keys are %q, want enter to test", got)
	}
}

// TestCommandQuotesWhatAShellWouldSplit guards the command shown under a form:
// an AE title with a space is one word of the command, quoted, so pasting it
// runs what the form would.
func TestCommandQuotesWhatAShellWouldSplit(t *testing.T) {
	r := newRig(t, 140, 40, addPeers)
	r.key("1", "enter", "r", "a")
	r.put(lblName, "ct-9")
	r.put(lblAET, "CT 9")
	r.expect(`--aet 'CT 9'`)
	if got := shellArg("it's"); got != `'it'\''s'` {
		t.Errorf("a quote is written %s", got)
	}
}

// TestAddReceiverPresetsTheOnlyProfile guards the de-identification of a new
// receiver: a tenant with one profile has it picked, and with two none is.
func TestAddReceiverPresetsTheOnlyProfile(t *testing.T) {
	r := newRig(t, 100, 30, addPeers)
	r.key("1", "enter", "r", "a")
	if got := r.formOnTop().valueOf(lblDeid); got != "research@1" {
		t.Errorf("the only profile is not picked: %q", got)
	}
	r = newRig(t, 100, 30, func(f *fakeserver.Server) { addPeers(f); addProfile(f, "lab1", "basic") })
	r.key("1", "enter", "r", "a")
	if got := r.formOnTop().valueOf(lblDeid); got != "" {
		t.Errorf("one of two profiles is picked for the person: %q", got)
	}
}

// TestAddReceiverOffersTheFreeAllottedPorts guards the port of a DICOM
// receiver: the free allotted ports are listed and the first is picked; a port
// a receiver holds is listed after them, as one to share under another AE
// title, and not when that receiver has TLS files, which the form does not
// ask for; and when none is free or shared the form says so before anything is
// typed, naming the setting receiver.ports.
func TestAddReceiverOffersTheFreeAllottedPorts(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) {
		addPeers(f)
		f.CreateReceiver("lab1", &v1.Receiver{Name: "held", Storage: "main",
			Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11120, AeTitle: "HELD"}}})
	})
	r.key("1", "enter", "r", "a")
	f := r.formOnTop()
	port := f.fields[f.index(lblPort)]
	if port.pick == nil || len(port.choices) < 3 || port.choices[0] != "11121" || f.valueOf(lblPort) != "11121" {
		t.Fatalf("the port field is %v picked %q, want the free allotted ports from 11121", port.choices, f.valueOf(lblPort))
	}
	if at := slices.Index(port.choices, "11120"); at < 0 || at < slices.Index(port.choices, "11122") {
		t.Errorf("the port to share is not offered after the free ones: %v", port.choices)
	}
	for _, i := range port.items() {
		if i.word == "11120" && i.desc != "shared with held (AE title HELD, disabled): the AE title must differ" {
			t.Errorf("the port to share is described %q", i.desc)
		}
	}

	none := newRig(t, 100, 30, func(f *fakeserver.Server) {
		addPeers(f)
		f.CreateReceiver("lab1", &v1.Receiver{Name: "held", Storage: "main",
			Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11300, AeTitle: "HELD",
				Tls: &v1.ReceiverTls{CertificateFile: "rx.pem", PrivateKeyFile: "rx.key"}}}})
	})
	if _, err := none.m.c.client.Settings.SetSetting(t.Context(), &v1.SetSettingRequest{Setting: &v1.Setting{Name: "receiver.ports",
		Scope: tenantScope("lab1"), Value: "11300"}}); err != nil {
		t.Fatal(err)
	}
	none.key("1", "enter", "r", "a")
	none.expect("DICOM receivers:", "receiver.ports", "is held by a receiver")
	none.put(lblName, "ct-9")
	none.put(lblAET, "CT9")
	none.submit()
	none.expect("Port:", "receiver.ports")
	if n := none.calls("CreateReceiver"); n != 0 {
		t.Errorf("%d CreateReceiver calls with no port free", n)
	}
}

// TestAddReceiverFormAsksBeforeDroppingWhatWasTyped guards esc on a form that
// gathers many values: with text typed it asks first, a second esc leaves, any
// other key keeps the form, and a form nothing was typed into leaves at once.
func TestAddReceiverFormAsksBeforeDroppingWhatWasTyped(t *testing.T) {
	r := newRig(t, 100, 30, addPeers)
	r.key("1", "enter", "r", "a")
	r.key("esc")
	r.expect("Receivers of lab1")
	r.key("a")
	r.put(lblName, "ct-9")
	r.key("esc")
	r.expect("Add a receiver to lab1", "what you typed is lost if you leave")
	r.key("x")
	r.refuse("what you typed is lost")
	r.key("esc")
	r.expect("what you typed is lost if you leave")
	r.key("esc")
	r.expect("Receivers of lab1")
}

// TestChoiceFieldsTakeOnlyTheArrows guards a field of left and right choices:
// text typed into it, a space included, changes nothing.
func TestChoiceFieldsTakeOnlyTheArrows(t *testing.T) {
	r := newRig(t, 100, 30, addPeers)
	r.key("1", "enter", "r", "a")
	r.focus(lblWho)
	before := r.formOnTop().valueOf(lblWho)
	r.typeText("Dr Example")
	r.key("space")
	if got := r.formOnTop().valueOf(lblWho); got != before {
		t.Errorf("typing into a choice changed it from %q to %q", before, got)
	}
	r.key("right")
	if got := r.formOnTop().valueOf(lblWho); got == before {
		t.Error("the right arrow did not choose")
	}
}

// TestPickerKeepsEveryLetterTypedBeforeItIsOnScreen guards a word typed into a
// picker field faster than the list opens: the first letter opens it and the
// letters that reach the form meanwhile are the list's filter, not lost and not
// the start of a second list.
func TestPickerKeepsEveryLetterTypedBeforeItIsOnScreen(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) {
		addPeers(f)
		f.CreateStorage("lab1", &v1.Storage{Name: "ct1"})
		f.CreateStorage("lab1", &v1.Storage{Name: "ct2"})
	})
	r.key("1", "enter", "r", "a")
	r.focus(lblStorage)
	// The letters are given to the model before the command that opens the
	// list has run, as a fast typist's are.
	var open tea.Cmd
	for i, k := range []string{"c", "t", "1"} {
		next, cmd := r.m.Update(keyMsg(k))
		r.m = next.(model)
		if i == 0 {
			open = cmd
		}
	}
	r.exec(open)
	p, ok := r.m.top().(pickerScreen)
	if !ok {
		t.Fatalf("the screen on top is %T, not the picker", r.m.top())
	}
	if got := p.filter.value(); got != "ct1" {
		t.Errorf("the picker's filter is %q, want every letter typed: ct1", got)
	}
	if len(r.m.stack) > 0 {
		pickers := 0
		for _, s := range r.m.stack {
			if _, is := s.(pickerScreen); is {
				pickers++
			}
		}
		if pickers != 1 {
			t.Errorf("%d pickers on the stack, want one", pickers)
		}
	}
}

// TestReceiverScreenSaysHowToAddAServiceWithoutALetter guards the receiver's
// screen: a block that is not served names the action that adds it by its
// words under Answers, never a letter that does nothing.
func TestReceiverScreenSaysHowToAddAServiceWithoutALetter(t *testing.T) {
	r := newRig(t, 140, 40, addPeers)
	r.key("1", "enter", "N", "enter")
	r.expect("Receiver scanner1", "choose Query/Retrieve under Answers below", "choose worklist under Answers below", "choose commitment under Answers below")
	r.refuse("Q adds", "W adds", "M adds")
}

// TestDeleteReceiverStatesItsUndo guards the removal of a receiver: before the
// name is typed the screen says how to add it again with its real values, and
// what that does not carry back, and it does not say the words of the server's
// reading.
func TestDeleteReceiverStatesItsUndo(t *testing.T) {
	r := newRig(t, 140, 40, addPeers)
	r.key("1", "enter", "r", "d")
	r.expectJoined("Undo: add it again with the same values: nopacs receiver create lab1 scanner1 --storage main",
		"--aet NOPACS", "--port 11199", "It is switched on now")
	r.refuse("Read from the receiver now", "what it receives now")
}

// TestRoutesWithNoRuleOfferTheWayToMakeOne guards the routes list of a
// receiver with none: it says rules are made under versions and offers the
// rule sets, and the empty list of versions offers nothing that needs one.
func TestRoutesWithNoRuleOfferTheWayToMakeOne(t *testing.T) {
	r := newRig(t, 140, 40, routeSetup)
	r.key("enter", "enter", "r", "enter", "r")
	r.expect("Routes of scanner1", "Rules are made under versions", "rule sets")
	r.key("v")
	r.expect("Rule sets of scanner1", "no rule set yet", "make a version")
	r.refuse("hits", "explain", "dry run", "activate")
}

// TestRuleSetEditorFooterNamesMakingTheVersion guards the editor's keys: making
// the version is named in the footer with its own key, not only in the menu
// tab opens, and the key makes it.
func TestRuleSetEditorFooterNamesMakingTheVersion(t *testing.T) {
	r := newRig(t, 140, 40, editorSetup)
	openRuleSets(r)
	r.key("v")
	r.expect("started from no rules")
	if ks := r.m.top().keys(); !strings.Contains(joinKeys(ks), "m make the version") {
		t.Errorf("the editor's keys are %v, want m to make the version", ks)
	}
	r.key("a")
	addRule(r, "all", "Modality", "is present", "", "main", noRuleProfile, "")
	r.key("m")
	r.expect("Make the version for scanner1")
}

// joinKeys writes keys as "key what" pairs on one line.
func joinKeys(ks []keyHelp) string {
	var parts []string
	for _, k := range ks {
		parts = append(parts, k.key+" "+k.what)
	}
	return strings.Join(parts, "; ")
}
