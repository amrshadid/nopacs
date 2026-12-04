// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/lookupcsv"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file builds the screens of a tenant's lookup tables: the list, which
// holds a name and a count of codes and never a value or a code, and the
// import of codes a person chose from a CSV. A value in the file is the
// patient's own: it is read when the person says go, held on one screen,
// sent, and dropped with the screen; no note, log or command carries it.

// lookupColumns are the columns of the list of lookup tables.
var lookupColumns = []column{{"TABLE", 5, 40}, {"CODES", 5, 12}}

// newLookupList makes the list of a tenant's lookup tables with how many codes
// each holds. An admin adds codes to a table from a file.
func newLookupList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicLookup, "Lookup tables of "+clean(tenant), lookupColumns, "no lookup table yet; a: add codes from a file makes one")
	l.crumbText = "lookup tables"
	l.cmd = "nopacs profile lookup list " + clean(tenant)
	l.noPane = true
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return lookupPage(c, l.id, l.gen, token, tenant) }
	if c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
		l.actions = []action{{key: "a", help: "add codes from a file", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			table := ""
			if t, ok := ref.(*v1.LookupTable); ok {
				table = t.GetName()
			}
			return newLookupImportFlow(c, tenant, table)
		}}}
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// lookupPage asks for one page of a tenant's lookup tables.
func lookupPage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "profile lookup list", func(ctx context.Context) (*v1.ListLookupTablesResponse, error) {
			return cl.Deid.ListLookupTables(ctx, &v1.ListLookupTablesRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListLookupTablesResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetTables()))
			for _, t := range r.GetTables() {
				rows = append(rows, row{cells: []string{t.GetName(), num(t.GetCodes())}, ref: t})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// readLookupTables reads every lookup table of the tenant, for a picker.
func readLookupTables(ctx context.Context, cl *client.Client, tenant string) ([]pickItem, error) {
	var items []pickItem
	_, err := readList(ctx, func(ctx context.Context, token string) (int, string, error) {
		res, err := client.Call(ctx, cl, "profile lookup list", func(ctx context.Context) (*v1.ListLookupTablesResponse, error) {
			return cl.Deid.ListLookupTables(ctx, &v1.ListLookupTablesRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		for _, t := range res.GetTables() {
			items = append(items, pickItem{word: t.GetName(), desc: num(t.GetCodes()) + " codes"})
		}
		return len(res.GetTables()), res.GetNextPageToken(), err
	})
	return items, err
}

// The labels of the import form.
const (
	lblLookupTable = "Table"
	lblLookupFile  = "File"
)

// newLookupImportFlow reads the tenant's tables, then opens the import form.
func newLookupImportFlow(c *ctx, tenant, table string) tea.Cmd {
	return readThen(c, "Add codes to a lookup table of "+clean(tenant), "nopacs profile lookup import "+clean(tenant)+" TABLE FILE", topicLookup,
		func(ctx context.Context, cl *client.Client) (any, error) { return readLookupTables(ctx, cl, tenant) },
		func(c *ctx, v any) (screen, tea.Cmd) {
			items, _ := v.([]pickItem)
			return newLookupImportForm(c, tenant, table, items), nil
		})
}

// lookupImportMsg is a file of codes read.
type lookupImportMsg struct {
	table   string
	path    string
	entries []*v1.LookupEntry
}

// newLookupImportForm asks which table the codes go into (one of the tenant's,
// or a new one typed) and the file that holds them.
func newLookupImportForm(c *ctx, tenant, table string, tables []pickItem) formScreen {
	tf := pickerField(lblLookupTable, "the table; type a new name to make one", "lookup table", tables, table)
	tf.pick.typed = func(text string) error {
		if text == "" || len(text) > 64 || strings.ContainsAny(text, " \t/") {
			return fault.New(fault.Invalid, "a table's name is 1 to 64 characters with no space or slash")
		}
		return nil
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Add codes to a lookup table of " + clean(tenant),
		intro: []string{
			"A CSV file of value and code, and optionally issuer and namespace. Each value is stored as its keyed hash under the tenant's naming key, never as given.",
			"All entries are stored or none; an import never shows a value or a code, and the server allows 10 an hour for a key.",
		},
		fields:  []formField{tf, {label: lblLookupFile, hint: "the CSV file on this machine"}},
		verb:    "read the file",
		topic:   topicLookup,
		refusal: true,
	}
	f.cmdOf = func(f formScreen) string {
		return "nopacs profile lookup import " + clean(tenant) + " " + orWords(clean(f.valueOf(lblLookupTable)), "TABLE") + " " + orWords(clean(f.valueOf(lblLookupFile)), "FILE")
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		table, path := f.valueOf(lblLookupTable), f.valueOf(lblLookupFile)
		if table == "" || path == "" {
			return nil, fault.New(fault.Invalid, "pick or type the table, and give the path of the file")
		}
		return c.call(f.id, func(context.Context) tea.Msg {
			es, err := lookupcsv.ReadFile(path)
			if err != nil {
				return failMsg{err}
			}
			return lookupImportMsg{table: table, path: path, entries: es}
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(lookupImportMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		return f, push(newLookupImportPlan(c, tenant, m), nil), true
	}
	return f
}

// newLookupImportPlan says what the import will do before it does it: how many
// entries, into which table, all or none. The server has no preview of an
// import, so the plan is counted here and says so. s sends the entries; the
// screen's own copy of them is dropped when it is left.
func newLookupImportPlan(c *ctx, tenant string, m lookupImportMsg) screen {
	plan := planView{
		counts: []planCount{{"Entries", int64(len(m.entries)), ""}},
		notes: []string{
			"into the table " + m.table + "; a table that does not exist is made by its first code",
			"all are stored or none: a code twice, or a value already given another code, refuses the whole file",
			"no value and no code is shown, noted or logged; the audit entry holds counts only",
		},
		computedHere: true,
	}
	d := detailScreen{base: base{c.newID()}, heading: "Add " + num(int64(len(m.entries))) + " codes to " + clean(m.table), topic: topicLookup, crumbText: "plan",
		cmd: "nopacs profile lookup import " + clean(tenant) + " " + clean(m.table) + " " + clean(m.path),
		panels: func(c *ctx, _ any) []panelSpec {
			return []panelSpec{{title: "Plan", wide: true, lines: func(inner int) []string { return planLines(c.st, plan, inner) }}}
		}}
	d.actions = []action{
		{key: "e", help: "choose another file", group: "Import", do: func(c *ctx, _ screen, _ any) tea.Cmd { return back(false, "") }},
		{key: "s", help: "store the codes", group: "Import", do: func(c *ctx, self screen, _ any) tea.Cmd {
			cl := c.client
			return c.call(self.sid(), func(ctx context.Context) tea.Msg {
				res, err := client.Call(ctx, cl, "profile lookup import", func(ctx context.Context) (*v1.ImportLookupCodesResponse, error) {
					return cl.Deid.ImportLookupCodes(ctx, &v1.ImportLookupCodesRequest{Tenant: tenant, Table: m.table, Entries: m.entries})
				})
				if err != nil {
					return failMsg{err}
				}
				return actionDoneMsg{note: "table " + res.GetTable() + ": " + strconv.Itoa(int(res.GetAdded())) + " added, " + strconv.Itoa(int(res.GetUnchanged())) +
					" unchanged, " + num(res.GetCodes()) + " codes in all; undo: the table keeps its codes, a wrong one is corrected by importing a file the server accepts for it"}
			})
		}},
	}
	return lookupPlanScreen{detailScreen: d}
}

// lookupPlanScreen leaves the import when it ends.
type lookupPlanScreen struct{ detailScreen }

// update turns the import's answer into the end of the flow.
func (s lookupPlanScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch m := msg.(type) {
	case actionDoneMsg:
		return s, backThen(2, m.note, nil)
	case failMsg:
		return s, say(refusalLine(m.err))
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}
