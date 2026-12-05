// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/contexts"
	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the key holder's own renewal: the key the program is using
// makes its successor (a key may rotate itself) and the successor is written
// to a file, the file of the context in use replaced whole once the new key is
// safely beside it, the way "nopacs key rotate --out" does. The new key is
// never drawn unless it could not be saved.

// The labels of the renewal form's fields.
const (
	lblRenewOverlap = "Overlap"
	lblRenewSave    = "Save to"
	lblRenewFile    = "New file"
)

// renewInPlace is the choice that replaces the key file of the context in
// use; renewNewFile is the one that writes a file of its own.
const (
	renewInPlace = "the key file of the context in use, replaced"
	renewNewFile = "a new file"
)

// renewedMsg is the answer of a key renewed and saved.
type renewedMsg struct {
	file    string
	inPlace bool
	key     *v1.Key
	old     *v1.Key
}

// newRenewOwnKey makes the form with which the holder of the key the program
// uses renews it. The local operator holds no key and is told so.
func newRenewOwnKey(c *ctx) screen {
	if c.acc != nil && c.acc.keyID == "" {
		return noticeScreen{base: base{c.newID()}, heading: "Renew my key",
			lines: []string{"The program is not using a key: the local operator on the server's own socket sends none. A key's holder renews it here; the local operator makes keys on the Keys screen."}}
	}
	words := make([]string, len(overlapChoices))
	for i, o := range overlapChoices {
		words[i] = o.words
	}
	id := ""
	if c.acc != nil {
		id = c.acc.keyID
	}
	fields := []formField{{label: lblRenewOverlap, choices: words,
		hint: "how long the key in use keeps working beside its successor, so what uses it can switch"}}
	if c.current != "" {
		fields = append(fields, formField{label: lblRenewSave, choices: []string{renewInPlace, renewNewFile},
			hint: "the new key is written beside the old file and renamed over it only once it is whole, so the file is never left empty"})
	}
	fields = append(fields, formField{label: lblRenewFile, hint: "only for a new file: where to write the new key, which must not exist yet, such as ~/.nopacs/new.key"})
	f := formScreen{
		base:    base{c.newID()},
		heading: "Renew my key",
		intro: []string{
			"This renews the key the program is using, " + clean(id) + ": a successor with the same holder and the same roles is made, and written to a file only you can read.",
			"The key in use keeps working for the overlap below, then stops. This program goes on with the old key until it ends: start it again, or switch to the context, before the overlap ends.",
			"To undo: revoke the successor (nopacs key revoke ID) before the overlap ends.",
		},
		fields:  fields,
		verb:    "renew the key",
		refusal: true,
		pop:     1,
		cmd:     "nopacs key rotate " + clean(id) + " --out FILE",
		topic:   topicKeys,
	}
	getenv, cl, ctxt := c.getenv, c.client, c.current
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		inPlace := ctxt != "" && f.valueOf(lblRenewSave) != renewNewFile
		out := ""
		if !inPlace {
			out = expandHome(getenv, f.valueOf(lblRenewFile))
			if out == "" {
				return nil, fault.New(fault.Invalid, "name the new file to write the key to")
			}
			abs, err := filepath.Abs(out)
			if err != nil {
				return nil, fault.Wrap(fault.Invalid, err, "cannot use the path "+clean(out))
			}
			if err := newfile.Absent(abs, "key"); err != nil {
				return nil, err
			}
			out = abs
		}
		overlap := overlapChoices[f.fields[f.index(lblRenewOverlap)].sel].span
		return renewOwnKey(c, f.id, cl, getenv, ctxt, id, out, overlap), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		switch msg := msg.(type) {
		case renewedMsg:
			d := detailScreen{base: base{c.newID()}, heading: "Renewed my key", ref: msg, panels: renewedPanels, topic: topicKeys,
				cmd: "nopacs key rotate " + clean(id) + " --out FILE"}
			return f, func() tea.Msg { return replaceMsg{s: d} }, true
		case keyCreatedMsg:
			// The successor was made but could not be saved: it is shown once,
			// as a new key is, since the server cannot show it again.
			s := newSecretScreen(c, msg.key, msg.secret)
			return f, func() tea.Msg { return replaceMsg{s: s} }, true
		}
		return f, nil, false
	}
	return f
}

// renewOwnKey renews the key in use and saves its successor. For the context's
// own file the file must hold the key in use (its id is compared) before
// anything is renewed, so a key file that is not the one the program runs on
// is never replaced. A successor that cannot be saved is answered as a new
// key, to be shown once, since the server cannot show it again.
func renewOwnKey(c *ctx, owner int, cl *client.Client, getenv func(string) string, ctxt, id, out string, overlap time.Duration) tea.Cmd {
	return c.call(owner, func(ctx context.Context) tea.Msg {
		inPlace := out == ""
		if inPlace {
			loc, err := contexts.Locate(getenv)
			if err != nil {
				return failMsg{err}
			}
			file, err := contexts.Load(loc)
			if err != nil {
				return failMsg{err}
			}
			cx, ok := file.Contexts[ctxt]
			if !ok {
				return failMsg{fault.New(fault.NotFound, "there is no context "+clean(ctxt)+" in "+loc.Path)}
			}
			held, err := client.ReadKey(cx.KeyFile, getenv)
			if err != nil {
				return failMsg{err}
			}
			// A key is "nopacs_", its id and an underscore, then the secret:
			// the id is compared without the secret being taken apart.
			if !strings.HasPrefix(held, "nopacs_"+id+"_") {
				return failMsg{fault.New(fault.Precondition, "the key file of context "+clean(ctxt)+" does not hold the key this program uses ("+clean(id)+"), so it is not replaced: choose a new file")}
			}
			out = cx.KeyFile
		}
		res, err := client.Call(ctx, cl, "key rotate", func(ctx context.Context) (*v1.RotateKeyResponse, error) {
			return cl.Access.RotateKey(ctx, &v1.RotateKeyRequest{Id: id, Overlap: durationpb.New(overlap)})
		})
		if err != nil {
			return failMsg{err}
		}
		if err := newfile.WriteKey(res.GetSecret(), out, inPlace); err != nil {
			return keyCreatedMsg{key: res.GetKey(), secret: newSecret(res.GetSecret())}
		}
		return renewedMsg{file: out, inPlace: inPlace, key: res.GetKey(), old: res.GetRotated()}
	})
}

// renewedPanels say what was done and what to do next.
func renewedPanels(c *ctx, ref any) []panelSpec {
	m, _ := ref.(renewedMsg)
	saved := m.file + ", readable only by you"
	if m.inPlace {
		saved = m.file + ", the key file of the context in use, replaced whole; readable only by you"
	}
	return []panelSpec{
		rowsPanel(c, "New key", []pair{
			{"Id", m.key.GetId()},
			{"Holder", m.key.GetHolder()},
			{"Expires", output.Time(m.key.GetExpireTime(), c.loc)},
			{"Saved in", saved},
		}),
		rowsPanel(c, "Old key", []pair{
			{"Id", m.old.GetId()},
			{"Stops working", output.Time(m.old.GetExpireTime(), c.loc)},
		}),
		rowsPanel(c, "Next", []pair{
			{"This program", "still uses the old key: start it again before the old key stops"},
			{"Undo", "nopacs key revoke " + m.key.GetId() + ", before the old key stops"},
		}),
	}
}
