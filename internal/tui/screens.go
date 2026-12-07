// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file builds the screens: for each, its columns, what a page of it asks
// for, and what its keys open. Every function returns the screen and the
// command that loads it; none of them calls the API.

// installationScope is the scope of the installation itself.
func installationScope() *v1.Scope {
	return &v1.Scope{Kind: &v1.Scope_Installation{Installation: &v1.Installation{}}}
}

// tenantScope is the scope of one tenant.
func tenantScope(name string) *v1.Scope {
	return &v1.Scope{Kind: &v1.Scope_Tenant{Tenant: name}}
}

// scopeFromText reads what a person typed for a scope: the word installation,
// or a tenant's name.
func scopeFromText(s string) *v1.Scope {
	if strings.EqualFold(s, "installation") {
		return installationScope()
	}
	return tenantScope(s)
}

// scopeName words a scope for a heading.
func scopeName(sc *v1.Scope) string {
	if t := sc.GetTenant(); t != "" {
		return "tenant " + clean(t)
	}
	return "the installation"
}

// listDate is a time as a date in the person's zone, for a list, where a cell
// has little room; a detail screen shows the whole time with its offset.
func listDate(ts *timestamppb.Timestamp, loc *time.Location, absent string) string {
	if ts == nil {
		return absent
	}
	return ts.AsTime().In(loc).Format("2006-01-02")
}

// listTime is a time in the person's zone written as every time in the
// program is: the date, the time to the second and the offset from UTC
// (output.TimeLayout), or "-" for none.
func listTime(ts *timestamppb.Timestamp, loc *time.Location) string {
	return output.Time(ts, loc)
}

// newList makes the common part of every list.
func newList(c *ctx, tp topic, heading string, cols []column, empty string) listScreen {
	// A state column has room for its dot as well as its word.
	cols = append([]column(nil), cols...)
	for i := range cols {
		if toned(cols[i].name) {
			cols[i].min += dotWidth
			if cols[i].max > 0 {
				cols[i].max += dotWidth
			}
		}
	}
	return listScreen{base: base{c.newID()}, topic: tp, heading: heading, cols: cols, empty: empty}
}

// ---- tenants ----

// newTenantList makes the list of tenants. It refreshes itself on a timer, so
// a tenant whose database goes down shows its state and reason without a key
// being pressed.
func newTenantList(c *ctx) (screen, tea.Cmd) {
	l := newList(c, topicTenants, "Tenants", []column{{"NAME", 8, 40}, {"DB", 2, 8}, {"STATE", 8, 40}, {"CREATED", 19, 19}},
		"no tenant yet; \"nopacs tenant create\" makes one")
	l.live = true
	l.cmd = "nopacs tenant list"
	l.openWhat = "open tenant"
	l.purpose = tenantsPurpose(c)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return tenantsPage(c, l.id, l.gen, token) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		t, _ := r.ref.(*v1.Tenant)
		// The list leaves out the storage quota, which only a read of one tenant
		// carries.
		s, cmd := newTenantDetail(c, t, true)
		return push(s, cmd)
	}
	l.note = func(r row) string {
		t, _ := r.ref.(*v1.Tenant)
		if t.GetState() == v1.TenantState_TENANT_STATE_READY {
			return ""
		}
		return t.GetName() + " is " + output.State(t.GetState()) + ": " + t.GetStateReason()
	}
	if c.acc.onInstallation(v1.Role_ROLE_ADMIN) {
		l.actions = []action{{key: "a", help: "new", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newCreateTenant(c), nil)
		}}, {key: "d", help: "remove", needsRow: true, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			t, _ := ref.(*v1.Tenant)
			s, cmd := newDeleteTenant(c, t.GetName(), 1)
			return push(s, cmd)
		}}}
		// Removing a tenant, a loss only the host's operator can reclaim, is
		// a person's decision: a masked key is not offered it.
		l.actions = allowed(c, "", l.actions)
		l.empty = "no tenant yet: a makes one"
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newDeleteTenant asks for the tenant's name to be typed before it is
// unregistered, and says what that does and does not do.
func newDeleteTenant(c *ctx, name string, pop int) (screen, tea.Cmd) {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Delete tenant " + clean(name),
		intro: []string{
			"This unregisters tenant " + name + " from the installation.",
			"Nothing is deleted: its database and files stay where they are, and the program says where.",
			"The keys' grants on it are removed; nopacs tenant restore brings the tenant back, and its keys are granted again by hand.",
		},
		fields:   []formField{{label: "Type the name", hint: name}},
		want:     name,
		confirms: true,
		verb:     "remove",
		pop:      pop,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return deleteTenant(c, f.id, name), nil }
	return f, nil
}

// ---- keys ----

// ---- grants ----

// ---- settings ----

// ---- audit ----

// tenantsPurpose is what the tenants list is for, said to this caller: the
// offer to make a tenant is made only to one who may, an admin on the
// installation whose key is not masked.
func tenantsPurpose(c *ctx) string {
	text := placePurposes["tenants"]
	if !c.acc.onInstallation(v1.Role_ROLE_ADMIN) {
		return strings.TrimSuffix(text, ", or make a new one.") + "."
	}
	return text
}
