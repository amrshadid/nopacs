// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// setSettingProc is the procedure of the call that sets a setting.
const setSettingProc = "/nopacs.v1.SettingsService/SetSetting"

// TestSettingIsSetFromItsSummaryAndPutBack guards a change of a setting on
// the areas screen: a summary preview says what is now, what it becomes and
// the command that puts it back before anything is sent; Cancel sends
// nothing; Set it sets the value and the note ends with the undo; u then asks
// again and puts the setting back to the value it held, or removes the value
// when it held none.
func TestSettingIsSetFromItsSummaryAndPutBack(t *testing.T) {
	r := newRig(t, 120, 40, nil)
	r.key("3")
	selectSetting(t, r, "key.default-lifetime")
	r.key("enter")
	r.expect("Change key.default-lifetime")
	r.key("backspace", "backspace", "backspace")
	r.typeText("30d")
	r.key("enter")
	// The summary is the preview: nothing is sent before it is chosen.
	r.expect("Nothing is changed yet", "now 90d", "then 30d", "Undone by: nopacs setting unset key.default-lifetime")
	r.key("down", "down", "enter")
	if r.calls("SetSetting") != 0 {
		t.Fatalf("SetSetting was called %d times before Set it", r.calls("SetSetting"))
	}
	r.expect("Settings of the installation")
	selectSetting(t, r, "key.default-lifetime")
	r.key("enter", "backspace", "backspace", "backspace", "backspace")
	r.typeText("30d")
	r.key("enter", "enter")
	r.expect("set key.default-lifetime on installation; undo: nopacs setting unset key.default-lifetime")
	if r.calls("SetSetting") != 1 {
		t.Fatalf("%d SetSetting calls, want one", r.calls("SetSetting"))
	}

	// The next change puts the value it replaced in its note.
	selectSetting(t, r, "key.default-lifetime")
	r.key("enter", "backspace", "backspace", "backspace")
	r.typeText("60d")
	r.key("enter")
	r.expect("then 60d", "Undone by: nopacs setting set key.default-lifetime 30d")
	r.key("enter")
	r.expect("undo: nopacs setting set key.default-lifetime 30d")
	r.key("u")
	r.expect("Put key.default-lifetime back: summary", "goes back to 30d", "Put it back")
	r.key("enter")
	r.expect("key.default-lifetime is back to what installation held before")
	req, _ := r.fake.LastRequest(setSettingProc).(*v1.SetSettingRequest)
	if req.GetSetting().GetValue() != "30d" {
		t.Errorf("the undo set %v, want 30d", req)
	}
	r.key("u")
	r.expect("nothing to undo")
}

// TestSecretSettingIsWithheldAndHasNoUndo guards a setting that is a secret:
// the summary says its value is withheld, the command and the note never
// hold what was typed, and the screen offers no undo for it, since the
// value it replaced was never shown and cannot be put back.
func TestSecretSettingIsWithheldAndHasNoUndo(t *testing.T) {
	const typed = "fast=/srv/typed-secret-path"
	r := newRig(t, 120, 40, nil)
	r.key("3")
	selectSetting(t, r, "storage.directory-roots")
	r.key("enter")
	r.typeText(typed)
	r.key("enter")
	r.expect("Nothing is changed yet", "now withheld", "then withheld", "cannot be undone here")
	for i, f := range r.frames[len(r.frames)-1:] {
		for _, line := range strings.Split(f, "\n") {
			if strings.Contains(line, "typed-secret-path") && (strings.HasPrefix(strings.TrimSpace(line), "$ ") || strings.Contains(line, "then")) {
				t.Errorf("frame %d shows the secret value in a command or the summary: %q", i, line)
			}
		}
	}
	r.key("enter")
	r.expect("set storage.directory-roots on installation", "cannot be undone here")
	if strings.Contains(r.m.note, "typed-secret-path") {
		t.Errorf("the note holds the secret value: %q", r.m.note)
	}
	r.key("u")
	r.expect("nothing to undo")
	r.refuse("Put storage.directory-roots back")
	if r.calls("SetSetting") != 1 || r.calls("UnsetSetting") != 0 {
		t.Errorf("%d SetSetting and %d UnsetSetting calls, want one and none", r.calls("SetSetting"), r.calls("UnsetSetting"))
	}
}

// TestGrantIsSetFromItsSummary guards a grant: the summary preview names the
// key, the role and where, and the command that undoes it, before anything
// is sent; going back to change the values leaves the form ready, not
// waiting for the server; Cancel sends nothing; Set the role sends one
// request and the note ends with the undo.
func TestGrantIsSetFromItsSummary(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) { addKeys(f, 1); addTenants(f, 2) })
	r.key("2", "enter", "g", "a")
	r.focus(lblGrantScope)
	r.key("enter", "down", "enter")
	r.submit()
	// The summary is the preview: nothing is sent before it is chosen.
	r.expect("Nothing is changed yet", "key k00000000100 gets reader on t000", "Undone by: nopacs grant unset k00000000100 --tenant t000")
	r.key("down", "enter")
	r.refuse("waiting for the server")
	r.expect("Set a role for key k00000000100", "t000")
	r.submit()
	r.key("down", "down", "enter")
	r.expect("Grants of key k00000000100")
	if r.calls("SetGrant") != 0 {
		t.Fatalf("SetGrant was called %d times without Set the role", r.calls("SetGrant"))
	}
	r.key("a")
	r.focus(lblGrantScope)
	r.key("enter", "down", "enter")
	r.submit()
	r.key("enter")
	r.expect("now holds reader on tenant t000", "undo: nopacs grant unset k00000000100 --tenant t000")
	if r.calls("SetGrant") != 1 {
		t.Errorf("%d SetGrant calls, want one", r.calls("SetGrant"))
	}
}
