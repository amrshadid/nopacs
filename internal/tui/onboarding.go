// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"os"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the form a new tenant is made with and the list of next
// steps it ends on: a storage, a receiver, access, and the tenant's own screen.
// The storage and the receiver are the trial flows of storage_flow.go and
// receiver_flow.go.

// databaseChoices are where a new tenant's database is, in words.
var databaseChoices = []string{"SQLite: a file the server keeps", "Postgres: address in an environment variable", "Postgres: address in a file"}

// tenantMadeMsg is the answer of a tenant made: its name and state.
type tenantMadeMsg struct{ name, state string }

// newCreateTenant asks for a new tenant's name and where its database is. A
// Postgres address is a secret: it is never typed here, only named by the
// environment variable or the file that holds it, read by this program and
// sent to the server, never shown. The tenant made, the form gives way to the
// list of what a tenant needs next.
func newCreateTenant(c *ctx) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "New tenant",
		intro: []string{
			"A tenant is one archive inside the installation: its own catalog, storages, receivers, keys' grants and settings.",
			"With SQLite the server keeps the database as a file in its data directory. For Postgres the database and its login must exist; NoPACs makes only the tables.",
		},
		fields: []formField{
			{label: "Name", hint: "1 to 63 lowercase letters, digits and hyphens, starting with a letter, such as lab1"},
			{label: "Database", choices: databaseChoices},
			{label: "Where", hint: "Postgres only: the variable's name, such as LAB2_DB, or the file's path"},
		},
		verb:    "create",
		pop:     1,
		refusal: true,
		cmd:     "nopacs tenant create NAME [--db-env VAR | --db-file PATH]",
		topic:   topicTenants,
	}
	cl := c.client
	getenv := c.getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		name := f.value(0)
		if name == "" {
			return nil, fault.New(fault.Invalid, "give the tenant a name")
		}
		req := &v1.CreateTenantRequest{Name: name, DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE}
		var dbEnv, dbFile string
		switch where := f.value(2); f.fields[1].sel {
		case 1:
			if where == "" {
				return nil, fault.New(fault.Invalid, "name an environment variable of this program that holds the Postgres address")
			}
			dbEnv = where
		case 2:
			if where == "" {
				return nil, fault.New(fault.Invalid, "name the file that holds the Postgres address")
			}
			dbFile = where
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			// Read here, off the program's loop, with the command line's
			// bound: a file is read to 4 KiB and one byte, and never shown.
			addr, err := output.ReadAddress(getenv, dbEnv, dbFile)
			if err != nil {
				return failMsg{err}
			}
			if addr != "" {
				req.DatabaseType, req.DatabaseAddress = v1.DatabaseType_DATABASE_TYPE_POSTGRES, addr
			}
			res, err := client.Call(ctx, cl, "tenant create", func(ctx context.Context) (*v1.CreateTenantResponse, error) {
				return cl.Tenants.CreateTenant(ctx, req)
			})
			return answer(res, err, func(r *v1.CreateTenantResponse) tea.Msg {
				return tenantMadeMsg{name: name, state: output.State(r.GetTenant().GetState())}
			})
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(tenantMadeMsg)
		if !ok {
			return nil, nil, false
		}
		s, cmd := newTenantSetup(c, m.name, m.state)
		return f, func() tea.Msg { return replaceMsg{s: s, cmd: cmd} }, true
	}
	return f
}

// setupItem is one step of what a new tenant needs.
type setupItem struct {
	label, what, command string
}

// The steps of a tenant's setup, in order.
const (
	setupStorage = iota
	setupReceiver
	setupAccess
	setupOpen
)

// tenantSetup is the list of next steps a tenant ends on once it is made, and
// the place a person returns to after each: a step already done says so, and
// the cursor moves to the next one that is not. Nothing here changes by
// itself; each step is a flow of its own, and the last opens the tenant.
type tenantSetup struct {
	base
	tenant, state string
	cursor        int
	// storages and receivers are the names the tenant holds, nil until read;
	// known says the first read came.
	storages, receivers []string
	known               bool
}

// setupMsg is the answer of the read of what the tenant holds.
type setupMsg struct{ storages, receivers []string }

// newTenantSetup makes the screen and starts its read.
func newTenantSetup(c *ctx, tenant, state string) (screen, tea.Cmd) {
	s := tenantSetup{base: base{c.newID()}, tenant: tenant, state: state}
	return s, s.read(c)
}

// read asks for the tenant's storages and receivers, one page each; a failure
// leaves the steps unmarked, which is only less to say.
func (s tenantSetup) read(c *ctx) tea.Cmd {
	cl, tenant := c.client, s.tenant
	return c.call(s.id, func(ctx context.Context) tea.Msg {
		var out setupMsg
		if res, err := client.Call(ctx, cl, "storage list", func(ctx context.Context) (*v1.ListStoragesResponse, error) {
			return cl.Storages.ListStorages(ctx, &v1.ListStoragesRequest{Tenant: tenant, PageSize: pageSize})
		}); err == nil {
			for _, st := range res.GetStorages() {
				out.storages = append(out.storages, st.GetName())
			}
		}
		if res, err := client.Call(ctx, cl, "receiver list", func(ctx context.Context) (*v1.ListReceiversResponse, error) {
			return cl.Receivers.ListReceivers(ctx, &v1.ListReceiversRequest{Tenant: tenant, PageSize: pageSize})
		}); err == nil {
			for _, r := range res.GetReceivers() {
				out.receivers = append(out.receivers, r.GetName())
			}
		}
		return out
	})
}

// items are the steps with what each is and whether it is done.
func (s tenantSetup) items() []setupItem {
	t := clean(s.tenant)
	done := func(names []string, what string) string {
		if len(names) == 0 {
			return what
		}
		return "done: " + joinNames(names) + ". " + what
	}
	return []setupItem{
		{"Add a storage", done(s.storages, "where archived files are kept: a directory on the server or an S3 bucket"), storageCommand(s.tenant, "NAME", storageDir, nil, false)},
		{"Add a receiver", done(s.receivers, "lets a scanner or a PACS send studies in, to the storage and profile you pick"), "nopacs receiver create " + t + " NAME --storage S --aet T"},
		{"Give access", "let a key's holder read or write this tenant: pick the key and its role", "nopacs grant set KEY ROLE --tenant " + t},
		{"Open the tenant", "its own screen, with everything it holds", "nopacs tenant show " + t},
	}
}

// joinNames lists up to three names and counts the rest.
func joinNames(names []string) string {
	out := ""
	for i, n := range names {
		if i == 3 {
			return out + " and " + itoa(int64(len(names)-3)) + " more"
		}
		if i > 0 {
			out += ", "
		}
		out += clean(n)
	}
	return out
}

// title says which tenant the steps are for.
func (s tenantSetup) title(*ctx) string { return "Next steps for " + clean(s.tenant) }

// command is the command of the step under the cursor.
func (s tenantSetup) command(*ctx) string { return s.items()[s.cursor].command }

// helpTopic is the tenants' page.
func (tenantSetup) helpTopic() topic { return topicTenants }

// editing is false: the list takes no text.
func (tenantSetup) editing() bool { return false }

// keys lists the screen's keys.
func (tenantSetup) keys() []keyHelp {
	return []keyHelp{{"up/down", "move"}, {"enter", "do the step"}, {"esc", "to the tenants"}}
}

// update moves the cursor, does a step, and takes the answer of the read.
func (s tenantSetup) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case setupMsg:
		s.storages, s.receivers = msg.storages, msg.receivers
		if s.known {
			// Back from a step: the cursor goes to the first one not done.
			s.cursor = s.firstUndone()
		}
		s.known = true
	case reloadMsg:
		return s, s.read(c)
	case tea.KeyPressMsg:
		switch msg.String() {
		case "up", "k":
			s.cursor = max(s.cursor-1, 0)
		case "down", "j":
			s.cursor = min(s.cursor+1, setupOpen)
		case "esc":
			return s, func() tea.Msg {
				return backMsg{reload: true, seek: s.tenant, note: "tenant " + clean(s.tenant) + " is " + s.state}
			}
		case "enter":
			return s, s.do(c)
		}
	}
	return s, nil
}

// firstUndone is the first step with nothing yet, or the last step.
func (s tenantSetup) firstUndone() int {
	switch {
	case len(s.storages) == 0:
		return setupStorage
	case len(s.receivers) == 0:
		return setupReceiver
	}
	return setupOpen
}

// do starts the step under the cursor.
func (s tenantSetup) do(c *ctx) tea.Cmd {
	switch s.cursor {
	case setupStorage:
		if !c.acc.onTenantPlain(s.tenant, v1.Role_ROLE_ADMIN) {
			return say("adding a storage is an admin's, and not a masked key's")
		}
		return newCreateStorageFlow(c, s.tenant)
	case setupReceiver:
		return newAddReceiverFlow(c, s.tenant)
	case setupAccess:
		return newSetGrant(c, grantFilter{scope: tenantScope(s.tenant)})
	}
	t := &v1.Tenant{Name: s.tenant}
	return func() tea.Msg {
		d, cmd := newTenantDetail(c, t, true)
		return backMsg{reload: true, seek: s.tenant, then: push(d, cmd)}
	}
}

// view draws what a new tenant needs, the steps done marked.
func (s tenantSetup) view(c *ctx) []string {
	lines := wrap("Tenant "+clean(s.tenant)+" is "+s.state+". It needs a place to keep files, a way for studies to arrive and someone allowed in; each step below is a flow that tests before it saves.", c.w)
	lines = append(lines, "")
	items := make([]stepChoice, 0, setupOpen+1)
	for _, it := range s.items() {
		items = append(items, stepChoice{label: it.label, what: it.what})
	}
	return append(lines, choiceLines(c.st, items, s.cursor, c.w)...)
}
