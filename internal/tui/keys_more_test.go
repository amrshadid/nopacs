// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestNewKeySendsTheRulesAndTheChosenExpiry guards the new key form at three
// sizes: left at its default the expiry is 90 days, sent as chosen; masked,
// the networks and the client certificate are sent as typed, in the one
// request that makes the key after its summary; a certificate that is not a
// SHA-256 is refused before any call.
func TestNewKeySendsTheRulesAndTheChosenExpiry(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, nil)
		r.key("2", "a")
		r.put(lblKeyHolder, "an outside model")
		r.pick(lblKeyMasked, maskedChoices[1])
		r.put(lblKeyNetworks, "10.20.0.0/16, 192.0.2.7/32")
		r.put(lblKeyCert, "abc")
		r.submit()
		r.expect("64 hexadecimal digits")
		r.replace(lblKeyCert, strings.Repeat("ab:", 31)+"ab")
		r.submit()
		r.expect("Nothing is made yet", "key for an outside model", "masked", "only from 10.20.0.0/16, 192.0.2.7/32")
		if got := r.calls("CreateKey"); got != 0 {
			t.Fatalf("%d CreateKey calls before the summary was chosen", got)
		}
		r.key("enter")
		r.expect(testSecret, "an outside model")
		var req v1.CreateKeyRequest
		lastRequest(t, r, "CreateKey", &req)
		if req.GetExpiry() == nil || !req.GetMasked() || strings.Join(req.GetNetworks(), " ") != "10.20.0.0/16 192.0.2.7/32" ||
			req.GetClientCertSha256() != strings.Repeat("ab", 32) {
			t.Errorf("the key asked for is not what was chosen: %v", &req)
		}
	})
}

// TestKeyRulesAreChangedFromTheKeysScreen guards the rules form: it starts at
// what the key holds and sends what was typed, the networks emptied lifting
// the rule.
func TestKeyRulesAreChangedFromTheKeysScreen(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) {
		f.AddKey(&v1.Key{Id: "k00000000100", Holder: "lab robot", Networks: []string{"10.0.0.0/8"}, CreateTime: timestamp(-1)})
	})
	r.key("2", "enter")
	r.expect("Key k00000000100")
	r.key("l")
	r.expect("Rules of key k00000000100", "10.0.0.0/8", "$ nopacs key set k00000000100")
	r.key("ctrl+u")
	r.typeText("192.0.2.0/24")
	r.key("tab", "enter")
	r.expect("the rules of key k00000000100 are saved")
	var req v1.SetKeyRulesRequest
	lastRequest(t, r, "SetKeyRules", &req)
	if req.GetId() != "k00000000100" || strings.Join(req.GetNetworks(), ",") != "192.0.2.0/24" || req.GetClientCertSha256() != "" {
		t.Errorf("the rules sent are not what was typed: %v", &req)
	}
}

// TestSuspendedKeyIsReinstatedByTheOperator guards the reinstate: the local
// operator is offered it on a suspended key, types the word, and the request
// names the key or every suspended key; a caller with a key is not offered it.
func TestSuspendedKeyIsReinstatedByTheOperator(t *testing.T) {
	setup := func(f *fakeserver.Server) {
		f.AddKey(&v1.Key{Id: "k00000000100", Holder: "restored", Suspended: true, CreateTime: timestamp(-1)})
	}
	r := newRig(t, 100, 30, setup)
	r.key("2", "i")
	r.expect("Reinstate suspended keys", "Only the local operator", "$ nopacs key reinstate k00000000100")
	r.key("enter", "enter")
	r.expect("type reinstate exactly")
	r.key("shift+tab")
	r.typeText("reinstate")
	r.key("tab", "right", "enter")
	var req v1.ReinstateKeysRequest
	lastRequest(t, r, "ReinstateKeys", &req)
	if !req.GetAll() {
		t.Errorf("every suspended key was chosen and not asked for: %v", &req)
	}

	r = newKeyRig(t, 100, 30, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, setup)
	r.key("2")
	helpOf(r, "Keys")
	r.refuse("reinstate")
}

// TestMaskedAdminIsOfferedOnlyWhatTheServerAllows guards what a masked admin
// is offered: no storage added (the server refuses a masked key the choice of
// where bytes are written), no import job's files or units (paths are
// original values), and a new key that is masked whatever is chosen, with
// the reason on the form, since the server refuses a masked caller a plain
// key.
func TestMaskedAdminIsOfferedOnlyWhatTheServerAllows(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{role: v1.Role_ROLE_ADMIN}, {tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(heldSetup))
	c := r.m.c
	for _, a := range storageActions(c, "lab1") {
		if a.key == "a" {
			t.Errorf("a masked admin is offered %q %s on the storages", a.key, a.help)
		}
	}
	for _, a := range allowed(c, "lab1", importActions("lab1")) {
		t.Errorf("a masked admin is offered %q %s on an import job", a.key, a.help)
	}
	r.key("2", "a")
	r.expect("New key", "a masked key makes only masked keys")
	r.refuseWhole("[no]")
	r.put(lblKeyHolder, "an agent")
	r.submit()
	r.expect("Make the key")
	r.key("enter")
	var req v1.CreateKeyRequest
	lastRequest(t, r, "CreateKey", &req)
	if !req.GetMasked() {
		t.Errorf("a masked caller asked for a plain key: %v", &req)
	}
}

// TestEveryLengthOfANewKeyIsSeen guards the New key form: with its expiry in
// focus every length is on the screen, "never" among them, on a wide terminal
// and on one of 80 columns. The line once showed two of the five and an arrow,
// so a person could not find how to make a key that never expires.
func TestEveryLengthOfANewKeyIsSeen(t *testing.T) {
	for _, w := range []int{80, 110} {
		r := newRig(t, w, 40, nil)
		r.key("2", "a")
		r.expect("3 more ›")
		r.focus(lblKeyExpires)
		r.expect("30 days", "90 days", "a year", "a date", "never: it works until it is revoked")
		r.refuse("more ›")
		r.pick(lblKeyExpires, "never: it works until it is revoked")
		r.expect("--no-expiry")
	}
}

// TestExtendKeyUntilADate guards the extend form: the command shown follows the
// choice, a date that is none or is before the present end is refused before
// any call, and a good one is sent as the day begins.
func TestExtendKeyUntilADate(t *testing.T) {
	r := newRig(t, 110, 40, func(f *fakeserver.Server) {
		f.AddKey(&v1.Key{Id: "k00000000100", Holder: "lab robot", CreateTime: timestamp(-1), ExpireTime: timestamp(24)})
	})
	r.key("2", "enter")
	r.key("x")
	r.expect("Extend key k00000000100", "$ nopacs key extend k00000000100 --by 30d")
	r.pick(lblExtendBy, "1 year")
	r.expect("--by 365d")
	r.pick(lblExtendBy, "until a date")
	r.put(lblExtendDate, "soon")
	r.submit()
	r.expect("the date is not a date")
	r.replace(lblExtendDate, "2001-01-01")
	r.submit()
	r.expect("choose a later day")
	if got := r.calls("ExtendKey"); got != 0 {
		t.Fatalf("%d ExtendKey calls for dates refused", got)
	}
	r.replace(lblExtendDate, "2099-01-31")
	r.expect("$ nopacs key extend k00000000100 --until 2099-01-31")
	r.submit()
	var req v1.ExtendKeyRequest
	lastRequest(t, r, "ExtendKey", &req)
	if got := req.GetExpireTime().AsTime().In(r.m.c.loc).Format("2006-01-02 15:04"); got != "2099-01-31 00:00" {
		t.Errorf("the new end sent is %s", got)
	}
}

// TestAKeyThatNeverExpiresIsNotExtended guards that the form does not open for
// a key with no end: the screen says why at once.
func TestAKeyThatNeverExpiresIsNotExtended(t *testing.T) {
	r := newRig(t, 110, 40, func(f *fakeserver.Server) {
		f.AddKey(&v1.Key{Id: "k00000000100", Holder: "lab robot", CreateTime: timestamp(-1)})
	})
	r.key("2", "enter")
	r.key("x")
	r.expect("never expires, so it has no end to extend")
	r.refuse("Extend key k00000000100")
}

// TestBarFindsAScreensActions guards that the bar finds what stands in the
// action list of the screen on top by its words, and does it; and that making
// a key is found by the other words a person has for it.
func TestBarFindsAScreensActions(t *testing.T) {
	r := newRig(t, 110, 40, func(f *fakeserver.Server) {
		f.AddKey(&v1.Key{Id: "k00000000100", Holder: "lab robot", CreateTime: timestamp(-1), ExpireTime: timestamp(24)})
	})
	r.key("2", "enter")
	r.key("/")
	r.typeText("extend key")
	r.refuse("nothing matches")
	r.key("enter")
	r.expect("Extend key k00000000100", "--by 30d")
	r.key("esc", "/")
	r.typeText("new token")
	r.expect("make key")
}

// TestRevokeAlsoEndsTheKeysMadeFromIt guards the choice a leaked key needs: a
// key that was renewed offers to revoke its successors, and choosing it
// revokes each.
func TestRevokeAlsoEndsTheKeysMadeFromIt(t *testing.T) {
	r := newRig(t, 110, 40, func(f *fakeserver.Server) {
		f.AddKey(&v1.Key{Id: "k00000000200", Holder: "lab robot", CreateTime: timestamp(-1)})
		f.AddKey(&v1.Key{Id: "k00000000100", Holder: "lab robot", CreateTime: timestamp(-2), SuccessorId: "k00000000200"})
	})
	r.key("/")
	r.typeText("keys")
	r.key("enter")
	for !strings.Contains(r.screen(), "> k00000000100") {
		r.key("down")
	}
	r.key("enter", "r")
	r.expect("Revoke key k00000000100", "k00000000200 was made from it")
	r.pick(lblSuccessors, "and every key made from it")
	r.expect("--with-successors")
	r.put("Type the key id", "k00000000100")
	r.submit()
	if got := r.calls("RevokeKey"); got != 2 {
		t.Errorf("%d RevokeKey calls, want one for each key", got)
	}
	r.expect("2 keys revoked")
}

// TestHelpGivesEachLetterOnce guards the notes a help page keeps by letter: a
// letter written twice gives one action the words of another, as the networks
// of a key once carried the words of lifting a block.
func TestHelpGivesEachLetterOnce(t *testing.T) {
	for topic, page := range helpPages {
		seen := map[string]bool{}
		for _, k := range page.keys {
			if seen[k.key] {
				t.Errorf("the help of %s explains %q twice", topic, k.key)
			}
			seen[k.key] = true
		}
	}
}

// TestTheChoiceSelectedStaysInView guards a short, narrow terminal: whichever
// expiry is selected, the form draws it marked. The lines above it once pushed
// it off the screen.
func TestTheChoiceSelectedStaysInView(t *testing.T) {
	for h := 12; h <= 24; h++ {
		r := newRig(t, 60, h, func(f *fakeserver.Server) { addKeys(f, 1) })
		r.key("2", "a")
		r.focus(lblKeyExpires)
		for range 6 {
			f := r.formOnTop()
			sel := f.fields[f.focus].choices[f.fields[f.focus].sel]
			if want := "[" + strings.Fields(sel)[0]; !strings.Contains(r.screen(), want) {
				t.Errorf("at %d lines the selected %q is not on the screen:\n%s", h, sel, r.screen())
			}
			r.send(keyMsg("right"))
		}
	}
}

// TestAKeyStillBeingReadIsNotChanged guards the moment before a key's screen,
// opened from a grant or an audit entry, holds more than its id: extend does not
// call it a key that never expires.
func TestAKeyStillBeingReadIsNotChanged(t *testing.T) {
	r := newRig(t, 100, 30, addLab)
	r.exec(openExtendKey(r.m.c, &v1.Key{Id: "k1"}))
	r.expect("still being read")
	r.refuse("never expires")
}
