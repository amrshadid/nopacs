// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/hex"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the forms that make a key whole (its expiry, the networks
// it may come from, the client certificate it must come with, and whether it
// is masked), change the rules of one, and let suspended keys work again.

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
	}
	f.cmdOf = func(f formScreen) string {
		cmd := "nopacs key set " + clean(id)
		for _, n := range commaList(f.value(0)) {
			cmd += " --network " + clean(n)
		}
		if cert := strings.TrimSpace(f.value(1)); cert != "" {
			cmd += " --client-cert-sha256 " + clean(cert)
		}
		return cmd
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
	return []action{{key: "i", help: "reinstate", group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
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
	}
	f.cmdOf = func(f formScreen) string {
		if f.fields[1].sel == 1 {
			return "nopacs key reinstate --all"
		}
		return "nopacs key reinstate " + clean(id)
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
