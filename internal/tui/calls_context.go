// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/contexts"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/version"
)

// This file holds what the contexts screen reads and does. A context is a way
// to reach one installation: the file of contexts holds an address and the path
// of a key file, never a key, so nothing here holds or shows a secret.

// switchedMsg is the answer of a switch to another context: the client made for
// it, which already answered who-am-I, and the caller and build it reported.
// The root takes it up, since a switch changes what every screen talks to.
type switchedMsg struct {
	name      string
	client    *client.Client
	where     string
	principal *v1.Principal
	server    version.Info
	// note, when set, is what the bottom line says of the switch in place of
	// the default.
	note string
}

// withoutKeyVariable hides the key variable from the client made for a saved
// context: a context's key comes from its own file only, so a key exported in
// the environment is never sent to another server.
func withoutKeyVariable(getenv func(string) string) func(string) string {
	return func(name string) string {
		if name == client.EnvKey {
			return ""
		}
		return getenv(name)
	}
}

// waitingText says what a context waiting for approval is and what to do. A
// key that was asked for and not approved is unknown to the server, and each
// call with it counts as a failed call of this computer's address and can get
// the address blocked, so the program sends it nowhere until the request is
// decided.
func waitingText(name string) string {
	return "context " + clean(name) + " is waiting for approval: its key was asked for and no administrator has decided yet, so the key does not work and the program sends it nowhere. " +
		"Ask where the request stands with nopacs key request status --context " + clean(name) + ", or wait; an administrator approves it with the request's code"
}

// waitingNote is the line under the Contexts table for a waiting context: it
// fits 80 columns, so the rest is said by waitingRefusal and waitingText.
func waitingNote(name string) string {
	return "key not sent; run nopacs key request status --context " + clean(name) + ", or wait"
}

// waitingRefusal is the screen that answers a choice of a waiting context to
// connect to or make default, before any call.
func waitingRefusal(c *ctx, name string) screen {
	return noticeScreen{base: base{c.newID()}, heading: "Context " + clean(name) + " is waiting for approval", lines: []string{
		"This context holds a key that was asked for with nopacs key request, and no administrator has decided the request yet.",
		"The server does not know the key yet, and every call with it counts as a failed call of this computer's address, so the program sends it nowhere: nothing was asked of any server and nothing was changed.",
		"To see where the request stands: nopacs key request status --context " + clean(name) + ". Or wait: an administrator approves it with the request's code, and the context works from then on.",
	}}
}

// contextsCheckMsg tells the contexts screen to ask every context's server
// whether it is up. It is sent by the screen's own key: the screen asks
// nothing of any server on its own, since a key goes to each server it asks.
type contextsCheckMsg struct{}

// contextRow is a context as the cells of a row, with the one in use and the
// file's default marked, and the state its server was found in when it was
// checked (nil before). The path of its key file and its other files are not
// shown: they are not needed to choose one.
func contextRow(name string, ctxt contexts.Context, inUse, current bool, found *contexts.Result) row {
	note := ""
	switch {
	case inUse && current:
		note = "in use, the default"
	case inUse:
		note = "in use"
	case current:
		note = "the default"
	}
	state := "not checked"
	if found != nil {
		state = found.State.Text()
	}
	return row{cells: []string{name, ctxt.Server, ctxt.Tenant, state, note}, ref: contextEntry{name: name, server: ctxt.Server, inUse: inUse, saved: ctxt, found: found}}
}

// contextEntry is what a row of the contexts screen stands for.
type contextEntry struct {
	name   string
	server string
	inUse  bool
	// saved is the context as the list read it, to tell a switch that the file
	// changed since the person chose.
	saved contexts.Context
	// found is what the check of this context's server found; nil when the
	// screen has not checked.
	found *contexts.Result
}

// contextsCheckTimeout bounds one server's whole check on the screen, the
// health call and the who-am-I call together, as the command bounds it, so a
// server that does not answer holds the list for seconds.
const contextsCheckTimeout = 5 * time.Second

// contextsCheckParallel bounds how many servers the screen asks at once.
const contextsCheckParallel = 8

// contextsPage reads the file of contexts, in a command and never in the
// screen's update, and answers its contexts in order of name in one page. With
// check it also asks every context's server whether it is up, the way
// "nopacs context list --check" does, each with its own key and no other.
func contextsPage(c *ctx, owner, gen int, check bool) tea.Cmd {
	getenv, inUse, dial := c.getenv, c.current, c.dial
	return c.call(owner, func(ctx context.Context) tea.Msg {
		loc, err := contexts.Locate(getenv)
		if err != nil {
			return failMsg{err}
		}
		file, err := contexts.Load(loc)
		if err != nil {
			return failMsg{err}
		}
		names := file.Names()
		found := make([]*contexts.Result, len(names))
		for i, name := range names {
			if file.Contexts[name].Pending {
				// Known from the file alone: the key is never sent to say so.
				found[i] = &contexts.Result{State: contexts.StatePending}
			}
		}
		if check {
			sem := make(chan struct{}, contextsCheckParallel)
			var wg sync.WaitGroup
			for i, name := range names {
				cx := file.Contexts[name]
				if cx.Pending {
					continue
				}
				wg.Add(1)
				sem <- struct{}{}
				go func() {
					defer wg.Done()
					defer func() { <-sem }()
					r := contexts.Check(ctx, dial, client.Config{
						Server: cx.Server, KeyFile: cx.KeyFile, CAFile: cx.CAFile, ClientCert: cx.TLSClientCert, ClientKey: cx.TLSClientKey,
						Getenv: withoutKeyVariable(getenv), Timeout: contextsCheckTimeout,
					}, "context check")
					found[i] = &r
				}()
			}
			wg.Wait()
		}
		rows := make([]row, 0, len(names))
		for i, name := range names {
			rows = append(rows, contextRow(name, file.Contexts[name], name == inUse, name == file.Current, found[i]))
		}
		return pageMsg{gen: gen, rows: rows}
	})
}

// switchContext makes the client of a context from the file, with its server
// and the key in its key file, asks who the key is, and answers the client. It
// replaces nothing itself: when the server does not answer, or does not take
// the key, the program goes on with the one it has, and the error says why. A
// context that changed in the file since the list showed it is not dialed: the
// person agreed to the address they saw.
func switchContext(c *ctx, owner int, name string, seen contexts.Context) tea.Cmd {
	getenv, timeout, dial := c.getenv, c.timeout, c.dial
	return c.call(owner, func(ctx context.Context) tea.Msg {
		loc, err := contexts.Locate(getenv)
		if err != nil {
			return failMsg{err}
		}
		file, err := contexts.Load(loc)
		if err != nil {
			return failMsg{err}
		}
		cx, ok := file.Contexts[name]
		if !ok {
			return failMsg{fault.New(fault.NotFound, "there is no context "+clean(name)+" in "+loc.Path)}
		}
		if cx != seen {
			// The person confirmed the address the list showed; dialing another
			// would send a key somewhere they did not agree to.
			return actionDoneMsg{note: "context " + clean(name) + " changed in the file since the list was made (the server, a file path or the tenant); the list is read again, choose again"}
		}
		if cx.Pending {
			return failMsg{fault.New(fault.Precondition, waitingText(name))}
		}
		cl, err := dial(client.Config{
			Server: cx.Server, KeyFile: cx.KeyFile, CAFile: cx.CAFile, ClientCert: cx.TLSClientCert, ClientKey: cx.TLSClientKey,
			Getenv: withoutKeyVariable(getenv), Timeout: timeout,
		})
		if err != nil {
			return failMsg{err}
		}
		res, err := client.Call(ctx, cl, "context use", func(ctx context.Context) (*v1.WhoAmIResponse, error) {
			return cl.Access.WhoAmI(ctx, &v1.WhoAmIRequest{})
		})
		if err != nil {
			cl.Close()
			return failMsg{err}
		}
		return switchedMsg{name: name, client: cl, where: cl.Target(), principal: res.GetPrincipal(),
			server: version.Info{Version: res.GetServerVersion(), Commit: res.GetServerCommit()}}
	})
}
