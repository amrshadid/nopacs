package tui

import (
	"context"
	"encoding/hex"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the forms that make a key whole (its expiry, the networks
// it may come from, the client certificate it must come with, and whether it
// is masked), change the rules of one, and let suspended keys work again.

// expiryChoices are the lengths a new key may be made for. The first sends
// none, so the installation's own default lifetime applies, as the command
// line does without --expires.
var expiryChoices = []struct {
	words string
	span  time.Duration
}{
	{"the server's default", -2},
	{"30 days", 30 * 24 * time.Hour},
	{"90 days", 90 * 24 * time.Hour},
	{"365 days", 365 * 24 * time.Hour},
	{"never", 0},
	{"a date", -1},
}

// maskedChoices say what a masked key is, in its choice.
var maskedChoices = []string{"no", "yes: for an outside model or tool"}

// parseCert reads a client certificate's SHA-256 as 64 hexadecimal digits,
// with or without colons, or nothing.
func parseCert(s string) (string, error) {
	s = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), ":", ""))
	if s == "" {
		return "", nil
	}
	if b, err := hex.DecodeString(s); err != nil || len(b) != 32 {
		return "", fault.New(fault.Invalid, "the client certificate is its SHA-256: 64 hexadecimal digits, colons allowed")
	}
	return s, nil
}

// newNewKey makes the form that asks for a holder, an expiry, the networks
// and client certificate a key's requests must come from, and whether it is
// masked. The key itself is not here: the answer replaces this form with the
// screen that shows it, so going back never finds a form with a holder typed
// in and nothing to show for it.
func newNewKey(c *ctx) (screen, tea.Cmd) {
	words := make([]string, len(expiryChoices))
	for i, e := range expiryChoices {
		words[i] = e.words
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "New key",
		cmd:     "nopacs key create --holder TEXT [--expires 90d | --no-expiry] [--network CIDR] [--client-cert-sha256 HEX] [--masked]",
		intro: []string{
			"A key is a credential for a person or a system. It has no rights until it is given a grant (g on the key). The key is shown once, when it is made.",
			"A masked key is for an outside model or tool: it is refused what writes into archived files, deletes in bulk, chooses where data goes, and every value it reads is withheld.",
		},
		fields: []formField{
			{label: "Holder", hint: "who holds the key: a person or a system"},
			{label: "Expires", choices: words},
			{label: "On", hint: "only for \"a date\": the day it stops, such as 2027-01-31"},
			{label: "Masked", choices: maskedChoices},
			{label: "Networks", hint: "optional: the address ranges its requests may come from, such as 10.20.0.0/16,192.0.2.7/32"},
			{label: "Client cert", hint: "optional: the SHA-256 of the TLS client certificate it must come with"},
		},
		verb: "make the key",
	}
	// The server refuses a masked caller a plain key (the secret of one would
	// let it read what its own key is refused), so the choice is not offered.
	callerMasked := c.acc.maskedKey()
	if callerMasked {
		f.fields[3].choices = []string{"yes: a masked key makes only masked keys"}
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		holder := f.value(0)
		if holder == "" || len(holder) > 256 {
			return nil, fault.New(fault.Invalid, "the holder is required and at most 256 bytes")
		}
		req := &v1.CreateKeyRequest{Holder: holder, Masked: callerMasked || f.fields[3].sel == 1, Networks: commaList(f.valueOf("Networks"))}
		cert, err := parseCert(f.valueOf("Client cert"))
		if err != nil {
			return nil, err
		}
		req.ClientCertSha256 = cert
		switch expire := expiryChoices[f.fields[1].sel].span; {
		case expire == -2:
		case expire == 0:
			req.Expiry = &v1.CreateKeyRequest_NeverExpire{NeverExpire: true}
		case expire < 0:
			day, err := time.ParseInLocation("2006-01-02", f.value(2), c.loc)
			if err != nil {
				return nil, fault.New(fault.Invalid, "the date is not a date: write it like 2027-01-31, or choose a length")
			}
			// The key lasts through the day it names.
			left := day.Add(24 * time.Hour).Sub(c.now())
			if left <= 0 {
				return nil, fault.New(fault.Invalid, "the date is in the past: choose a day to come")
			}
			req.Expiry = &v1.CreateKeyRequest_ExpireAfter{ExpireAfter: durationpb.New(left)}
		default:
			req.Expiry = &v1.CreateKeyRequest_ExpireAfter{ExpireAfter: durationpb.New(expire)}
		}
		return createKey(c, f.id, req), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		made, ok := msg.(keyCreatedMsg)
		if !ok {
			return f, nil, false
		}
		s := newSecretScreen(c, made.key, made.secret)
		return f, func() tea.Msg { return replaceMsg{s: s} }, true
	}
	return f, nil
}

// newKeyRules asks for the networks a key's requests may come from and the
// client certificate they must come with, filled with what the key holds; the
// key's next request is judged by them.
func newKeyRules(c *ctx, k *v1.Key) screen {
	id := k.GetId()
	f := formScreen{
		base:    base{c.newID()},
		heading: "Rules of key " + clean(id),
		intro: []string{
			"Key " + output.KeyLabel(k) + " is refused from any address outside its networks, and without the client certificate named, from its next request on. Empty fields lift the rule.",
		},
		fields: []formField{
			filled("Networks", "address ranges such as 10.20.0.0/16,192.0.2.7/32; empty: any address", strings.Join(k.GetNetworks(), ",")),
			filled("Client cert", "the SHA-256 of the TLS client certificate; empty: none asked", k.GetClientCertSha256()),
		},
		verb:    "save",
		pop:     1,
		refusal: true,
		cmd:     "nopacs key set " + clean(id) + " [--network CIDR]... [--client-cert-sha256 HEX]",
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		cert, err := parseCert(f.value(1))
		if err != nil {
			return nil, err
		}
		nets := commaList(f.value(0))
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "key rules", func(ctx context.Context) (*v1.SetKeyRulesResponse, error) {
				return cl.Access.SetKeyRules(ctx, &v1.SetKeyRulesRequest{Id: id, Networks: nets, ClientCertSha256: cert})
			})
			return answer(res, err, func(*v1.SetKeyRulesResponse) tea.Msg {
				return actionDoneMsg{note: "the rules of key " + clean(id) + " are saved"}
			})
		}), nil
	}
	return f
}

// reinstateAction is the key that lets suspended keys work again, offered
// only to the local operator, the one caller the server lets do it.
func reinstateAction(c *ctx) []action {
	if c.acc == nil || !c.acc.operator {
		return nil
	}
	return []action{{key: "u", help: "reinstate", group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
		k, _ := ref.(*v1.Key)
		if !k.GetSuspended() {
			return say("key " + clean(k.GetId()) + " is not suspended: only a key a restore suspended is reinstated")
		}
		return push(newReinstateKeys(c, k), nil)
	}}}
}

// reinstateChoices are which suspended keys a reinstate lets work again.
var reinstateChoices = []string{"this key", "every suspended key"}

// newReinstateKeys asks whether to let one suspended key work again or every
// one, with the word typed: a restore suspends every key it brings back, so a
// key revoked after the backup was made never works again unseen.
func newReinstateKeys(c *ctx, k *v1.Key) screen {
	id := k.GetId()
	f := formScreen{
		base:    base{c.newID()},
		heading: "Reinstate suspended keys",
		intro: []string{
			"A restore suspends every key it brings back, because a key revoked, or a grant removed, after the backup was made would otherwise work again. Reinstate only the keys that should work.",
			"Key " + output.KeyLabel(k) + " is " + output.KeyStatus(k, c.now()) + ". Only the local operator may do this.",
		},
		fields:   []formField{{label: "Type", hint: "reinstate"}, {label: "Which", choices: reinstateChoices}},
		want:     "reinstate",
		confirms: true,
		verb:     "reinstate",
		pop:      1,
		refusal:  true,
		cmd:      "nopacs key reinstate " + clean(id) + "   (every suspended key: nopacs key reinstate --all)",
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		req := &v1.ReinstateKeysRequest{KeyIds: []string{id}}
		if f.fields[1].sel == 1 {
			req = &v1.ReinstateKeysRequest{All: true}
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "key reinstate", func(ctx context.Context) (*v1.ReinstateKeysResponse, error) {
				return cl.Access.ReinstateKeys(ctx, req)
			})
			return answer(res, err, func(r *v1.ReinstateKeysResponse) tea.Msg {
				return actionDoneMsg{note: plural(int(r.GetReinstated()), "key") + " reinstated"}
			})
		}), nil
	}
	return f
}
