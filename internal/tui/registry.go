// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// This file is the program's map of itself: every screen a person can reach,
// as a place with what it is called, where it is reached from, the command of
// the command line that does the same, the API methods it calls and how a
// change it makes is undone. The home screen's menu, a tenant's screen, the
// bar and the reference page of the screens are all made from it, so a new
// screen is named once and is found everywhere.

// Place is one screen of the interactive program a person can reach: what it
// is called, the command that does the same, the API methods it calls and
// how its change is undone. The bar offers places; the reference page of the
// screens is generated from them.
type Place struct {
	// ID is stable: "tenant/storages", "tenant/storage", "tenant/storage/add".
	ID string
	// Parent is the place it is reached from, for the path and the bar.
	Parent string
	// Words are what the bar matches and what a menu calls it: "storages".
	Words string
	// also are more words the bar finds the place by, which it does not show:
	// what else a person calls it.
	also string
	// Title is the screen's title: "Storages of {tenant}".
	Title string
	// Group is the heading it stands under on its parent's screen: "Data in".
	Group string
	// Key is its letter on its parent's screen.
	Key string
	// Command is the command of the command line that does the same:
	// "nopacs storage list {tenant}".
	Command string
	// Methods are every API method the screen calls, as "Service.Method".
	Methods []string
	// Undo is the command that undoes its change, or "cannot be undone: ..."
	// with why; empty for a place that only reads.
	Undo string
	// Topic is its help page.
	Topic string
	// Purpose is what the screen is for, in a sentence or two: the line the
	// program draws under the title of every screen that does not explain
	// itself in its body (a form does, in its introduction).
	Purpose string
	// Actions are the actions its list or detail screen offers: the letter
	// of each that has a shared one, then its words. Filled by Places.
	Actions []string

	// about is the line a menu writes beside it.
	about string
	// offMenu leaves the place out of the home menu, which has no room for
	// another line on a small terminal; its own key opens it.
	offMenu bool
	// need is what the caller must hold for the place to be offered.
	need need
	// jump says the bar offers it: it opens from the tenant and a name alone.
	jump bool
	// rows is the kind of thing the rows of a list place name in their first
	// cell, which the bar remembers ("storage"); thing is the kind a place
	// shows one of, opened by its name from its parent list.
	rows, thing string
	// open makes the screen. A nil screen with a command is a flow that reads
	// what it needs first and then opens its screen.
	open func(c *ctx, a placeArgs) (screen, tea.Cmd)
}

// placeArgs are what a place is opened with: the tenant it is in, the name
// of the thing it shows, when it shows one, and the name of a second thing
// the few places that join two need (the primary a replica copies).
type placeArgs struct {
	tenant, name, other string
}

// need is what a caller must hold for a place to be offered. The server
// checks every call whatever is offered: this only keeps the program from
// offering what would be refused.
type need struct {
	// role is the least role on the tenant; installation asks for an admin on
	// the installation; plain leaves the place out for a masked key; anyone
	// offers it to a caller with no grant at all.
	role         v1.Role
	installation bool
	plain        bool
	anyone       bool
	// holder offers the place to a caller that is a key, not the local
	// operator: what a key does to itself.
	holder bool
	// local offers the place to the local operator alone, the one caller the
	// server lets do it.
	local bool
	// byKey leaves the place out for the local operator, which holds no key:
	// what it makes belongs to a key.
	byKey bool
}

// The needs most places have.
var (
	anyGrantNeed = need{}
	readerNeed   = need{role: v1.Role_ROLE_READER}
	writerNeed   = need{role: v1.Role_ROLE_WRITER}
	operatorNeed = need{role: v1.Role_ROLE_OPERATOR}
	adminNeed    = need{role: v1.Role_ROLE_ADMIN}
	instNeed     = need{installation: true}
)

// allows says whether a caller's grants let it use a place in a tenant. A
// caller not known yet (nil, before "whoami" answers) is offered everything,
// as access itself has it.
func (n need) allows(a *access, tenant string) bool {
	switch {
	case n.anyone:
		return true
	case n.local:
		return a == nil || a.operator
	case n.holder:
		return a == nil || a.keyID != ""
	case n.plain && a.maskedKey():
		return false
	case n.byKey && a != nil && a.operator:
		return false
	case n.installation:
		return a.onInstallation(v1.Role_ROLE_ADMIN)
	case n.role != 0:
		return a.onTenant(tenant, n.role)
	}
	return a.anyGrant()
}

// placesOnce builds the registry once, at first use: the places' open
// functions name the screens, and the screens ask the registry for their
// places, so it cannot be a package variable's initializer.
var (
	placesOnce sync.Once
	allPlaces  []Place
	placeIndex map[string]int
)

// registry is every place, in menu order.
func registry() []Place {
	placesOnce.Do(func() {
		for _, part := range [][]Place{installationPlaces(), tenantPlaces(), storagePlaces(), nodePlaces(), dataPlaces(),
			carePlaces(), quarantinePlaces(), uploadPlaces(), deidPlaces()} {
			allPlaces = append(allPlaces, part...)
		}
		placeIndex = make(map[string]int, len(allPlaces))
		for i, p := range allPlaces {
			if p.Purpose == "" {
				allPlaces[i].Purpose = placePurposes[p.ID]
			}
			placeIndex[p.ID] = i
		}
	})
	return allPlaces
}

// Places is every place of the program, in menu order.
func Places() []Place {
	out := make([]Place, len(registry()))
	copy(out, registry())
	for i := range out {
		out[i].Methods = append([]string(nil), out[i].Methods...)
		out[i].Actions = append([]string(nil), placeKeyTable[out[i].ID]...)
	}
	return out
}

// placeByID is the place with an id.
func placeByID(id string) (Place, bool) {
	registry()
	i, ok := placeIndex[id]
	if !ok {
		return Place{}, false
	}
	return allPlaces[i], true
}

// children are the places reached from a place, in menu order.
func children(parent string) []Place {
	var out []Place
	for _, p := range registry() {
		if p.Parent == parent {
			out = append(out, p)
		}
	}
	return out
}

// chain is a place and the places above it, from the first under home to the
// place itself: the path a jump rebuilds.
func chain(p Place) []Place {
	out := []Place{p}
	for p.Parent != "" && p.Parent != "home" {
		parent, ok := placeByID(p.Parent)
		if !ok {
			break
		}
		out = append([]Place{parent}, out...)
		p = parent
	}
	return out
}

// fill puts a place's tenant and name in one of its templates.
func fill(text string, a placeArgs) string {
	return strings.NewReplacer("{tenant}", clean(a.tenant), "{name}", clean(a.name), "{other}", clean(a.other)).Replace(text)
}

// placeRef is the place a screen on the stack stands for, with what it was
// opened with.
type placeRef struct {
	id   string
	args placeArgs
}

// openPlace opens a place: its screen is pushed and recorded as that place,
// so the hint line can fall back to the place's command and a test can tell
// which place is on top. A flow, which opens its screen once what it reads
// has come, records the place for the next screen pushed.
func openPlace(c *ctx, p Place, a placeArgs) tea.Cmd {
	s, cmd := p.open(c, a)
	ref := placeRef{id: p.ID, args: a}
	c.visited(ref)
	switch {
	case s == nil:
		c.nextPlace = &ref
		return cmd
	case seeking(s):
		// One thing opened from its list: the list stands for the list's
		// place, and the thing's screen, pushed when the row is found, for
		// this one.
		c.tag(s.sid(), placeRef{id: p.Parent, args: a})
		c.nextPlace = &ref
		return push(s, cmd)
	}
	c.tag(s.sid(), ref)
	return push(s, cmd)
}

// seeking says a screen is a list asked to open one of its rows once it
// comes.
func seeking(s screen) bool {
	l, ok := s.(listScreen)
	return ok && l.seekOpen
}

// tag records the place a screen stands for.
func (c *ctx) tag(sid int, ref placeRef) {
	if c.places == nil {
		c.places = map[int]placeRef{}
	}
	c.places[sid] = ref
}

// placeOf is the place a screen stands for, if it was opened as one.
func (c *ctx) placeOf(sid int) (placeRef, bool) {
	ref, ok := c.places[sid]
	return ref, ok
}

// visited puts a place first among the last five opened, which the bar
// offers before anything is typed.
func (c *ctx) visited(ref placeRef) {
	out := []placeRef{ref}
	for _, r := range c.recent {
		if r != ref && len(out) < recentPlaces {
			out = append(out, r)
		}
	}
	c.recent = out
}

// recentPlaces is how many places the bar offers before anything is typed.
const recentPlaces = 5

// placeAction is a place as an action of its parent's screen: its letter, its
// words, its group, and what the caller must hold.
func placeAction(p Place, a placeArgs) action {
	return action{key: p.Key, help: p.Words, group: p.Group, need: p.need.role, installation: p.need.installation, plain: p.need.plain,
		do: func(c *ctx, _ screen, _ any) tea.Cmd { return openPlace(c, p, a) }}
}

// groupOrder is the order of the groups on a screen made from places: what a
// person comes to look at first, then data coming in and going out, then the
// care of what is kept, and the administration last.
var groupOrder = []string{"Explore", "Data in", "Data out", "Care", "De-identify", "Admin"}

// placeActions are the places under a parent as the actions of its screen,
// those the caller may use, their groups in groupOrder.
func placeActions(c *ctx, parent string, a placeArgs) []action {
	var out []action
	for _, p := range children(parent) {
		if p.Key == "" || !p.need.allows(c.acc, a.tenant) {
			continue
		}
		out = append(out, placeAction(p, a))
	}
	rank := func(g string) int {
		if i := slices.Index(groupOrder, g); i >= 0 {
			return i
		}
		return len(groupOrder)
	}
	at := func(k string) int {
		if i := strings.Index(keyOrder, k); i >= 0 {
			return i
		}
		return len(keyOrder)
	}
	slices.SortStableFunc(out, func(x, y action) int {
		if d := rank(x.group) - rank(y.group); d != 0 {
			return d
		}
		return at(x.key) - at(y.key)
	})
	return out
}

// keyOrder is the order of the letters within a group, most used first, so
// the footer shows the ones that matter when it cannot show all.
const keyOrder = "cNmrRhoOnwyWSbilxfCpzgsAvd"

// The adapters below make a place's open function from the shapes the
// screens' constructors have.

// byTenant opens a screen made from the tenant alone.
func byTenant(f func(c *ctx, tenant string) (screen, tea.Cmd)) func(c *ctx, a placeArgs) (screen, tea.Cmd) {
	return func(c *ctx, a placeArgs) (screen, tea.Cmd) { return f(c, a.tenant) }
}

// formOf opens a form made from the tenant alone.
func formOf(f func(c *ctx, tenant string) screen) func(c *ctx, a placeArgs) (screen, tea.Cmd) {
	return func(c *ctx, a placeArgs) (screen, tea.Cmd) { return f(c, a.tenant), nil }
}

// formByName opens a form made from the tenant and a name.
func formByName(f func(c *ctx, tenant, name string) screen) func(c *ctx, a placeArgs) (screen, tea.Cmd) {
	return func(c *ctx, a placeArgs) (screen, tea.Cmd) { return f(c, a.tenant, a.name), nil }
}

// listByName opens a list made from the tenant and a name.
func listByName(f func(c *ctx, tenant, name string) (screen, tea.Cmd)) func(c *ctx, a placeArgs) (screen, tea.Cmd) {
	return func(c *ctx, a placeArgs) (screen, tea.Cmd) { return f(c, a.tenant, a.name) }
}

// flowOf opens a flow that reads its choices from the tenant, then opens its
// form.
func flowOf(f func(c *ctx, tenant string) tea.Cmd) func(c *ctx, a placeArgs) (screen, tea.Cmd) {
	return func(c *ctx, a placeArgs) (screen, tea.Cmd) { return nil, f(c, a.tenant) }
}

// fetched is a screen opened with only the name of its thing, with the read
// that fills in the rest: the refetch its reload runs.
func fetched(s screen, cmd tea.Cmd) (screen, tea.Cmd) {
	id := s.sid()
	return s, tea.Batch(cmd, func() tea.Msg { return deliverMsg{to: id, msg: reloadMsg{}} })
}

// rowOf opens the screen of one thing of a list by its name: the list is
// asked for and the row whose first cell is the name is opened when it comes,
// as enter on it would.
func rowOf(list func(c *ctx, tenant string) (screen, tea.Cmd)) func(c *ctx, a placeArgs) (screen, tea.Cmd) {
	return func(c *ctx, a placeArgs) (screen, tea.Cmd) {
		s, cmd := list(c, a.tenant)
		if l, ok := s.(listScreen); ok {
			l.seek, l.seekOpen = a.name, true
			return l, cmd
		}
		return s, cmd
	}
}
