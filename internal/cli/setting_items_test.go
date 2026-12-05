// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
)

// TestListSettingsChangeOneItem guards "setting add" and "setting remove",
// which change one item of a setting that holds many and keep the rest;
// "setting set", which replaces the list, says what it dropped; a setting of
// one value is refused by add; and a create refused for a host that a
// setting does not list prints the exact command that allows it.
func TestListSettingsChangeOneItem(t *testing.T) {
	r := newRig(t)
	r.must("setting", "set", "sender.destinations", "a.example\nb.example")

	add := r.run("setting", "add", "sender.destinations", "c.example")
	if add.code != 0 || !strings.Contains(add.stdout, "a.example\nb.example\nc.example") && !strings.Contains(add.stdout, "c.example") {
		t.Fatalf("add: %+v", add)
	}
	if got := document(t, r.run("setting", "get", "sender.destinations", "--json"))["setting"].(map[string]any)["value"]; got != "a.example\nb.example\nc.example" {
		t.Errorf("add must keep the others and append: %q", got)
	}
	if got := r.run("setting", "add", "sender.destinations", "c.example"); got.code != 0 || !strings.Contains(got.stderr, "already lists c.example; nothing changed") {
		t.Errorf("an item already there: %+v", got)
	}
	if got := r.run("setting", "remove", "sender.destinations", "b.example"); got.code != 0 {
		t.Fatalf("remove: %+v", got)
	}
	if got := document(t, r.run("setting", "get", "sender.destinations", "--json"))["setting"].(map[string]any)["value"]; got != "a.example\nc.example" {
		t.Errorf("remove must keep the others: %q", got)
	}
	if got := r.run("setting", "remove", "sender.destinations", "zz.example"); got.code != 0 || !strings.Contains(got.stderr, "does not list zz.example; nothing changed") {
		t.Errorf("an item not there: %+v", got)
	}
	set := r.run("setting", "set", "sender.destinations", "d.example")
	if set.code != 0 || !strings.Contains(set.stderr, "no longer listed: a.example, c.example") || !strings.Contains(set.stderr, "setting add and setting remove") {
		t.Errorf("set must say what it dropped: %+v", set)
	}
	if got := r.run("setting", "add", "key.default-lifetime", "30d"); got.code != 2 || !strings.Contains(got.stderr, "holds one value, not a list of items") {
		t.Errorf("a setting of one value: %+v", got)
	}

	r.must("tenant", "create", "lab1")
	r.fake.FailWith(nopacsv1connect.SenderServiceCreateSenderProcedure, connect.CodeFailedPrecondition,
		"sender.host: the installation's sender.destinations does not list this host")
	got := r.run("sender", "create", "lab1", "pacs", "--type", "dimse", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS")
	if got.code != 5 || !strings.Contains(got.stderr, "nopacs: an admin of the installation allows it with: nopacs setting add sender.destinations pacs.lab.example\n") {
		t.Errorf("a refused host must print the command that allows it: %+v", got)
	}
}

// TestSettingSetNamesOnlyWhatIsNoLongerCovered guards the note after "setting
// set" of a destinations list: a line that is written differently but still
// covered (the same host with more ports) is not called dropped; one
// narrowed or gone is.
func TestSettingSetNamesOnlyWhatIsNoLongerCovered(t *testing.T) {
	r := newRig(t)
	r.must("setting", "set", "sender.destinations", "127.0.0.1 ports=12294")
	wide := r.run("setting", "set", "sender.destinations", "127.0.0.1 ports=12290,12291,12294")
	if wide.code != 0 || strings.Contains(wide.stderr, "no longer listed") {
		t.Errorf("a line widened was called dropped: %+v", wide)
	}
	narrow := r.run("setting", "set", "sender.destinations", "127.0.0.1 ports=12290")
	if narrow.code != 0 || !strings.Contains(narrow.stderr, "no longer listed: 127.0.0.1 ports=12290,12291,12294") {
		t.Errorf("a line narrowed was not called dropped: %+v", narrow)
	}
}
