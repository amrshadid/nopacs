// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestShortMaximumLifetimeStillOpensTheKeyForm guards the expiry default when
// the installation's longest key lifetime is under 30 days: only "a date" and
// "never" remain, and the form opens on the date instead of failing on an
// index past the choices.
func TestShortMaximumLifetimeStillOpensTheKeyForm(t *testing.T) {
	r := newRig(t, 120, 40, nil)
	if _, err := r.m.c.client.Settings.SetSetting(t.Context(), &v1.SetSettingRequest{Setting: &v1.Setting{Name: "key.max-lifetime", Scope: installationScope(), Value: "7d"}}); err != nil {
		t.Fatal(err)
	}
	r.key("2", "a")
	r.expect("New key", "a date: typed next")
	r.refuseWhole("30 days: until")
	if got := r.formOnTop().value(r.formOnTop().index(lblKeyExpires)); !strings.HasPrefix(got, "a date") {
		t.Errorf("the form opens on %q, want the date", got)
	}
	r.put(lblKeyHolder, "ci")
	r.put(lblKeyDate, fixedNow.AddDate(0, 0, 3).Format("2006-01-02"))
	r.submit()
	r.expect("Nothing is made yet", "key for ci")
}

// TestHelpOverTheSecretNeverQuits guards the screen that shows a secret once:
// help opened over it does not make ctrl+c quit without the question, and the
// help of that screen does not list q as quit.
func TestHelpOverTheSecretNeverQuits(t *testing.T) {
	r := newRig(t, 120, 40, nil)
	r.key("2", "a")
	r.put(lblKeyHolder, "ci")
	r.submit()
	r.key("enter")
	r.expect(testSecret)
	r.key("?")
	if _, ok := r.m.top().(helpScreen); !ok {
		t.Fatalf("the top screen is %T, want the help", r.m.top())
	}
	r.refuseWhole("quit")
	r.key("ctrl+c")
	if r.quit {
		t.Fatal("ctrl+c on the help over the secret quit without asking")
	}
	r.expect(testSecret)
	r.key("ctrl+c")
	if r.quit {
		t.Fatal("ctrl+c on the secret quit without asking")
	}
}

// TestMaskedCallerIsNotOfferedAdminInTheKeyForms guards both role pickers of
// the key flow: a masked key is refused the admin role it would give, so the
// form and the added-role form do not offer it.
func TestMaskedCallerIsNotOfferedAdminInTheKeyForms(t *testing.T) {
	r := maskedAdmin(t)
	r.key("2", "a")
	r.expect("New key")
	for _, w := range r.formOnTop().fields[r.formOnTop().index(lblKeyRole)].choices {
		if w == "admin" {
			t.Errorf("the key form offers admin to a masked caller")
		}
	}
	r.put(lblKeyHolder, "model")
	r.submit()
	r.expect("Nothing is made yet", "Add a role")
	r.key("down", "enter")
	r.expect("Another role for the new key")
	f := r.formOnTop()
	for _, w := range f.fields[f.index(lblKeyRole)].choices {
		if w == "admin" {
			t.Errorf("the added-role form offers admin to a masked caller")
		}
	}
}

// TestWebhookSaveReplayExplainsTheMissingSecret guards a webhook saved by an
// earlier try whose answer was lost: the secret is not there to show, so the
// screen says so and how to get a new one, and then lands on the webhook.
func TestWebhookSaveReplayExplainsTheMissingSecret(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addTenants(f, 1)
		f.AddWebhook("t000", "platform", "https://platform.example/in")
	})
	w, err := r.m.c.client.Webhooks.GetWebhook(t.Context(), &v1.GetWebhookRequest{Tenant: "t000", Name: "platform"})
	if err != nil {
		t.Fatal(err)
	}
	wf := &webhookFlow{tenant: "t000", saved: w.GetWebhook()}
	r.exec(wf.land(r.m.c, "platform"))
	r.expect("made by an earlier try", "cannot be shown again", "rotate it")
	r.key("esc")
	r.expect("Webhook platform")
}

// TestKeyDateRetrySendsTheSameRequest guards a key made for a typed date whose
// answer was lost: the form submitted again later with the same date keeps the
// span of the first summary, so the request is the same one and the server
// replays it instead of refusing a reused idempotency key; the command shown
// says the span that is sent.
func TestKeyDateRetrySendsTheSameRequest(t *testing.T) {
	r := newRig(t, 120, 40, nil)
	r.key("2", "a")
	r.put(lblKeyHolder, "ci")
	r.pickPrefix(lblKeyExpires, "a date")
	r.put(lblKeyDate, fixedNow.AddDate(0, 0, 10).Format("2006-01-02"))
	r.submit()
	r.expect("Nothing is made yet", "--expires 11d")
	r.key("down", "down") // Change the details
	r.key("enter")
	// Thirteen hours later the span worked out afresh would be one day shorter.
	r.m.c.now = func() time.Time { return fixedNow.Add(13 * time.Hour) }
	r.submit()
	r.expect("Nothing is made yet", "--expires 11d")
	r.key("enter")
	r.expect(testSecret)
	req, _ := r.fake.LastRequest(createKeyProc).(*v1.CreateKeyRequest)
	if got := req.GetExpireAfter().AsDuration(); got != 11*24*time.Hour {
		t.Errorf("the request after the form was sent again asks for %v, want the first summary's 264h", got)
	}
}

// TestGrantSummaryUndoNamesTheRoleHeldBefore guards the undo of a role set
// from its summary: it names the role the key held on that place before, or
// says unset when it held none.
func TestGrantSummaryUndoNamesTheRoleHeldBefore(t *testing.T) {
	r := newRig(t, 140, 40, func(f *fakeserver.Server) {
		addKeys(f, 1)
		addTenants(f, 2)
		f.AddGrant("k00000000100", tenantScope("t000"), v1.Role_ROLE_OPERATOR)
	})
	for tenant, want := range map[string]string{
		"t000": "nopacs grant set k00000000100 --tenant t000 --role operator",
		"t001": "nopacs grant unset k00000000100 --tenant t001",
	} {
		r.exec(newSetGrant(r.m.c, grantFilter{scope: tenantScope(tenant)}))
		r.key("enter")
		r.typeText("k00000000100")
		r.key("enter")
		r.key("enter")
		r.expect("Nothing is changed yet", "Undone by: "+want)
		r.key("esc", "esc", "esc")
	}
}

// TestSettingUndoIsTheValueCurrentAtTheChange guards the undo of a setting
// changed from its summary: the value another change set after the list was
// read is the one the undo puts back, not the list's older one.
func TestSettingUndoIsTheValueCurrentAtTheChange(t *testing.T) {
	r := newRig(t, 120, 40, nil)
	r.key("3")
	selectSetting(t, r, "key.default-lifetime")
	r.key("enter", "backspace", "backspace", "backspace")
	r.typeText("30d")
	// Another session changes the value while the form is open.
	if _, err := r.m.c.client.Settings.SetSetting(t.Context(), &v1.SetSettingRequest{Setting: &v1.Setting{Name: "key.default-lifetime", Scope: installationScope(), Value: "45d"}}); err != nil {
		t.Fatal(err)
	}
	r.key("enter")
	r.expect("Nothing is changed yet", "now 45d", "then 30d", "Undone by: nopacs setting set key.default-lifetime 45d")
	r.key("down", "down")
	r.key("up", "up")
	r.key("enter")
	r.expect("undo: nopacs setting set key.default-lifetime 45d")
}
