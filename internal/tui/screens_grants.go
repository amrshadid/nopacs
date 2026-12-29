// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// roleChoices are the five roles a grant can give, in the order of the
// contract; uploader is held on a tenant only.
var roleChoices = []string{"reader", "writer", "operator", "admin", "uploader"}

// roleFromChoice is the role a choice word stands for.
func roleFromChoice(word string) v1.Role {
	switch word {
	case "reader":
		return v1.Role_ROLE_READER
	case "writer":
		return v1.Role_ROLE_WRITER
	case "operator":
		return v1.Role_ROLE_OPERATOR
	case "admin":
		return v1.Role_ROLE_ADMIN
	case "uploader":
		return v1.Role_ROLE_UPLOADER
	}
	return v1.Role_ROLE_UNSPECIFIED
}

// newGrantList makes the list of the grants of a key or on a scope.
func newGrantList(c *ctx, f grantFilter) (screen, tea.Cmd) {
	heading := "Grants of key " + clean(f.keyID)
	if f.scope != nil {
		heading = "Grants on " + scopeName(f.scope)
	}
	cols := []column{{"KEY", 12, 14}, {"SCOPE", 10, 40}, {"ROLE", 4, 8}}
	if f.scope != nil {
		// A tenant's grants name each key's holder, which is who the key is.
		cols = []column{{"KEY", 12, 14}, {"HOLDER", 8, 30}, {"SCOPE", 10, 40}, {"ROLE", 4, 8}}
	}
	l := newList(c, topicGrants, heading, cols, "no grant")
	l.params = f
	l.cmd = "nopacs grant list" + grantScopeFlag(f)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return grantsPage(c, l.id, l.gen, token, l.params.(grantFilter))
	}
	if f.scope != nil && c.acc.onInstallation(v1.Role_ROLE_ADMIN) {
		// On a tenant's grants, enter opens the key that holds the grant,
		// which is where its holder is shown. Only an admin on the
		// installation may read a key; a tenant's admin sees the grant.
		l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
			g, _ := r.ref.(*v1.Grant)
			s, cmd := newKeyDetail(c, &v1.Key{Id: g.GetKeyId()}, true)
			return push(s, cmd)
		}
	}
	if f.scope != nil && !grantChangesOffered(c, f) {
		// What a masked key may not do is not offered in the sentence either.
		l.purpose = strings.TrimSuffix(placePurposes["tenant/grants"], " Add a grant or remove one.")
	}
	if grantChangesOffered(c, f) {
		l.actions = []action{
			{key: "a", help: "add a role", do: func(c *ctx, _ screen, _ any) tea.Cmd {
				return newSetGrant(c, f)
			}},
			{key: "d", help: "remove", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				g, _ := ref.(*v1.Grant)
				s, cmd := newUnsetGrant(c, g)
				return push(s, cmd)
			}},
		}
		// A key made from a tenant's grants is made with a role on the tenant
		// at once; only an admin on the installation makes keys.
		if f.scope != nil && c.acc.onInstallation(v1.Role_ROLE_ADMIN) && !c.acc.maskedKey() {
			l.actions = append(l.actions, action{key: "m", help: "make a key with a role here", do: func(c *ctx, _ screen, _ any) tea.Cmd {
				return newKeyFlow(c, f.scope.GetTenant())
			}})
		}
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// The labels of the grant form's fields.
const (
	lblGrantKey   = "Key"
	lblGrantScope = "Scope"
	lblGrantRole  = "Role"
)

// newSetGrant opens the form that gives a key a role. On a tenant's grants
// the key is picked from a list of keys with their holders (every key for an
// admin on the installation, else the keys that already hold a grant on the
// tenant, an id typed for any other); on a key's grants the scope is picked
// from the installation and the tenants the caller may grant on. Nothing is
// picked for the person but the only choice, so a role never lands on a key
// or a tenant nobody chose.
func newSetGrant(c *ctx, filter grantFilter) tea.Cmd {
	if filter.scope == nil {
		heading := "Set a role for key " + clean(filter.keyID)
		want := choiceWant{tenantsFor: v1.Role_ROLE_ADMIN}
		return withChoices(c, "", heading, grantCommand(filter.keyID, "", ""), want, func(c *ctx, set choiceSet) screen {
			var scopes []pickItem
			if c.acc.onInstallation(v1.Role_ROLE_ADMIN) {
				scopes = append(scopes, pickItem{word: "installation", desc: "every tenant, and the installation's own configuration"})
			}
			for _, t := range set.picks[pickTenant] {
				t.desc = "tenant, " + t.desc
				scopes = append(scopes, t)
			}
			scope := pickerField(lblGrantScope, "the installation, or the tenant the role is on", "scope", scopes, "")
			scope.pick.cut = set.cut[pickTenant]
			return grantForm(c, heading, filter, scope)
		})
	}
	tenant := filter.scope.GetTenant()
	heading := "Set a role on " + scopeName(filter.scope)
	want := choiceWant{tenantKeys: true}
	if c.acc.onInstallation(v1.Role_ROLE_ADMIN) {
		want = choiceWant{allKeys: true}
	}
	return withChoices(c, tenant, heading, grantCommand("", tenant, ""), want, func(c *ctx, set choiceSet) screen {
		key := pickerField(lblGrantKey, "the key that gets the role: its id, holder and expiry are listed", "key", set.picks[pickKey], "")
		key.keyID = true
		key.pick.cut = set.cut[pickKey]
		if want.allKeys {
			key.pick.narrow = keyNarrow(set.picks[pickKey], c.loc)
		}
		// A key the caller may not list is named by its id, which the server
		// checks; a whole key typed there is refused before it is drawn.
		key.pick.typed = output.CheckKeyID
		return grantForm(c, heading, filter, key)
	})
}

// grantForm is the form of newSetGrant once its choices are read: the picker
// first, then the role.
func grantForm(c *ctx, heading string, filter grantFilter, first formField) screen {
	intro := "Pick the scope and the role key " + clean(filter.keyID) + " gets there; a role it already holds there is replaced."
	if filter.scope != nil {
		intro = "Pick the key and the role it gets on " + scopeName(filter.scope) + "; a role it already holds there is replaced."
	}
	f := formScreen{
		base:    base{id: c.newID()},
		heading: heading,
		intro:   []string{intro},
		fields:  []formField{first, {label: lblGrantRole, choices: grantRoles(c)}},
		verb:    "set the role",
		topic:   topicGrants,
	}
	f.cmdOf = func(f formScreen) string {
		if filter.scope == nil {
			return grantCommand(filter.keyID, "", f.valueOf(lblGrantRole)) + grantScopeWord(f.valueOf(lblGrantScope))
		}
		return grantCommand(f.valueOf(lblGrantKey), filter.scope.GetTenant(), f.valueOf(lblGrantRole))
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		keyID, scope := filter.keyID, filter.scope
		if scope == nil {
			if f.valueOf(lblGrantScope) == "" {
				return nil, fault.New(fault.Invalid, "pick the scope: enter on it opens the list")
			}
			scope = scopeFromText(f.valueOf(lblGrantScope))
		} else {
			keyID = f.valueOf(lblGrantKey)
			if keyID == "" {
				return nil, fault.New(fault.Invalid, "pick the key: enter on it opens the list")
			}
			if err := output.CheckKeyID(keyID); err != nil {
				return nil, err
			}
		}
		return overForm(f.id, pushGrantSummary(c, filter, keyID, scope, roleFromChoice(f.valueOf(lblGrantRole)))), nil
	}
	return f
}

// grantUndo is how a grant just set or removed is put back: the command of
// the opposite change. before is the role the key held there before, or
// unspecified when it held none (then unsetting puts it back).
func grantUndo(keyID string, scope *v1.Scope, before v1.Role) string {
	where := " --installation"
	if t := scope.GetTenant(); t != "" {
		where = " --tenant " + clean(t)
	}
	if before == v1.Role_ROLE_UNSPECIFIED {
		return "nopacs grant unset " + clean(keyID) + where + " (the key held no role there before)"
	}
	return "nopacs grant set " + clean(keyID) + where + " --role " + output.Role(before) + " (the role it held there before)"
}

// heldRole is the role a key's grants give it on a scope, unspecified when none.
func heldRole(grants []*v1.Grant, scope *v1.Scope) v1.Role {
	for _, g := range grants {
		if scopeText(g.GetScope()) == scopeText(scope) {
			return g.GetRole()
		}
	}
	return v1.Role_ROLE_UNSPECIFIED
}

// pushGrantSummary shows what setting a role does, in words, before it is
// set: the key, the role and where, and that a role the key holds there is
// replaced. Nothing is sent until the role is set from it.
func pushGrantSummary(c *ctx, filter grantFilter, keyID string, scope *v1.Scope, role v1.Role) tea.Cmd {
	s := summaryScreen{base: base{c.newID()}, heading: "Set a role: summary", topic: topicGrants}
	// before is the role the key holds there now, read when the summary opens.
	before := new(v1.Role)
	s.cmd = func() string {
		if scope.GetTenant() == "" {
			return grantCommand(keyID, "", output.Role(role)) + " --installation"
		}
		return grantCommand(keyID, scope.GetTenant(), output.Role(role))
	}
	s.lines = func(*ctx) []string {
		return []string{"Nothing is changed yet.", "",
			"key " + clean(keyID) + " gets " + output.Role(role) + " on " + scopeWords(scope) + "; a role it holds there is replaced.",
			"Its other roles stay. It may do what the role allows from its next request.", "Undone by: " + grantUndo(keyID, scope, *before)}
	}
	s.items = func() []stepChoice {
		return []stepChoice{{"Set the role", "set it now"}, {"Change the values", "back to the form, every value kept"}, {"Cancel", "leave, changing nothing"}}
	}
	s.choose = func(c *ctx, s summaryScreen, label string) (screen, tea.Cmd) {
		switch label {
		case "Change the values":
			return s, back(false, "")
		case "Cancel":
			return s, func() tea.Msg { return backMsg{n: 2} }
		}
		s.busy, s.msg = true, ""
		return s, setGrant(c, s.id, keyID, scope, role, grantUndo(keyID, scope, *before))
	}
	s.answer = func(c *ctx, s summaryScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		if held, ok := msg.(keyGrantsMsg); ok {
			*before = heldRole(held.grants, scope)
			return s, nil, true
		}
		done, ok := msg.(actionDoneMsg)
		if !ok {
			return s, nil, false
		}
		return s, backThen(2, done.note, nil), true
	}
	return push(s, keyGrants(c, s.id, keyID))
}

// grantScopeWordOf is the scope's flag of "nopacs grant set".
func grantScopeWordOf(scope *v1.Scope) string {
	if t := scope.GetTenant(); t != "" {
		return " --tenant " + clean(t)
	}
	return " --installation"
}

// grantCommand is "nopacs grant set" with the key, the role and the tenant
// known so far, a placeholder for each not chosen yet.
func grantCommand(keyID, tenant, role string) string {
	if keyID == "" {
		keyID = "KEY"
	}
	if role == "" {
		role = "ROLE"
	}
	cmd := "nopacs grant set " + clean(keyID) + " --role " + clean(role)
	if tenant != "" {
		cmd += " --tenant " + clean(tenant)
	}
	return cmd
}

// grantScopeWord is the scope's flag of "nopacs grant set" for a scope
// picked: --installation, --tenant NAME, or a placeholder.
func grantScopeWord(scope string) string {
	switch scope {
	case "":
		return " --tenant TENANT"
	case "installation":
		return " --installation"
	}
	return " --tenant " + clean(scope)
}

// newUnsetGrant asks for the key's id to be typed before a grant is taken
// back.
func newUnsetGrant(c *ctx, g *v1.Grant) (screen, tea.Cmd) {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Remove a grant",
		intro: []string{
			"Take away the " + output.Role(g.GetRole()) + " role of key " + g.GetKeyId() + " on " + output.Scope(g.GetScope()) + ".",
			"The key keeps working for whatever its other grants allow.",
		},
		fields:   []formField{{label: "Type the key id", hint: g.GetKeyId()}},
		want:     g.GetKeyId(),
		confirms: true,
		verb:     "remove",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return unsetGrant(c, f.id, g.GetKeyId(), g.GetScope(), "nopacs grant set "+clean(g.GetKeyId())+grantScopeWordOf(g.GetScope())+" --role "+output.Role(g.GetRole())), nil
	}
	return f, nil
}
