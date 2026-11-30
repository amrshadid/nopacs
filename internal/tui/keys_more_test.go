package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestNewKeySendsTheRulesAndNoExpiryByDefault guards the new key form at three
// sizes: left at its default the expiry is not sent, so the installation's
// default applies; masked, the networks and the client certificate are sent
// as typed; a certificate that is not a SHA-256 is refused before any call.
func TestNewKeySendsTheRulesAndNoExpiryByDefault(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, nil)
		r.key("2", "n")
		r.typeText("an outside model")
		r.key("tab", "tab", "tab", "right", "tab")
		r.typeText("10.20.0.0/16, 192.0.2.7/32")
		r.key("tab")
		r.typeText("abc")
		r.key("enter")
		r.expect("64 hexadecimal digits")
		r.key("ctrl+u")
		r.typeText(strings.Repeat("ab:", 31) + "ab")
		r.key("enter")
		r.expect(testSecret, "an outside model")
		var req v1.CreateKeyRequest
		lastRequest(t, r, "CreateKey", &req)
		if req.GetExpiry() != nil || !req.GetMasked() || strings.Join(req.GetNetworks(), " ") != "10.20.0.0/16 192.0.2.7/32" ||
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
	r.key("2", "u")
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
	r.key("2", "n")
	r.expect("New key", "a masked key makes only masked keys")
	r.refuseWhole("[no]")
	r.typeText("an agent")
	r.key("shift+tab", "enter")
	var req v1.CreateKeyRequest
	lastRequest(t, r, "CreateKey", &req)
	if !req.GetMasked() {
		t.Errorf("a masked caller asked for a plain key: %v", &req)
	}
}
