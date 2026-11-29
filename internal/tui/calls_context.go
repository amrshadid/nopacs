package tui

import (
	"context"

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

// contextRow is a context as the cells of a row, with the one in use and the
// file's default marked. The path of its key file and its other files are not
// shown: they are not needed to choose one.
func contextRow(name string, ctxt contexts.Context, inUse, current bool) row {
	note := ""
	switch {
	case inUse && current:
		note = "in use, the default"
	case inUse:
		note = "in use"
	case current:
		note = "the default"
	}
	return row{cells: []string{name, ctxt.Server, ctxt.Tenant, note}, ref: contextEntry{name: name, server: ctxt.Server, inUse: inUse, saved: ctxt}}
}

// contextEntry is what a row of the contexts screen stands for.
type contextEntry struct {
	name   string
	server string
	inUse  bool
	// saved is the context as the list read it, to tell a switch that the file
	// changed since the person chose.
	saved contexts.Context
}

// contextsPage reads the file of contexts, in a command and never in the
// screen's update, and answers its contexts in order of name in one page.
func contextsPage(c *ctx, owner, gen int) tea.Cmd {
	getenv, inUse := c.getenv, c.current
	return c.call(owner, func(context.Context) tea.Msg {
		loc, err := contexts.Locate(getenv)
		if err != nil {
			return failMsg{err}
		}
		file, err := contexts.Load(loc)
		if err != nil {
			return failMsg{err}
		}
		rows := make([]row, 0, len(file.Contexts))
		for _, name := range file.Names() {
			rows = append(rows, contextRow(name, file.Contexts[name], name == inUse, name == file.Current))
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
