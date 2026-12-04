// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestPickerOpensNarrowsAndPicks guards the picker on the grant form of a
// tenant: enter opens the list of keys with their holders, typing narrows it
// (anywhere in the id or the holder, any case), the command line shows the
// key under the cursor before it is picked, esc keeps the value the field
// had, enter picks and moves on, and the grant is set on the key picked.
func TestPickerOpensNarrowsAndPicks(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) { addKeys(f, 3); addTenants(f, 1) })
		r.exec(newSetGrant(r.m.c, grantFilter{scope: tenantScope("t000")}))
		r.expect("Set a role on tenant t000", "none picked: enter opens the list of 3", "$ nopacs grant set KEY --role reader --tenant t000")

		r.key("enter")
		r.expect("Pick a key for key", "k00000000100", "holder 0", "k00000000102", "3 of 3 shown")
		r.typeText("HOLDER 2")
		r.expect("k00000000102", "1 of 3 shown", "$ nopacs grant set k00000000102 --role reader --tenant t000")
		r.refuse("k00000000100")

		// esc keeps the value the field had: none.
		r.key("esc")
		r.expect("none picked", "$ nopacs grant set KEY --role reader --tenant t000")
		if got := r.formOnTop().valueOf(lblGrantKey); got != "" {
			t.Fatalf("esc changed the field to %q", got)
		}

		r.key("enter", "down", "down", "enter")
		r.expect("k00000000102  (holder 2", "$ nopacs grant set k00000000102 --role reader --tenant t000")
		if f := r.formOnTop(); f.fields[f.focus].label != lblGrantRole {
			t.Fatalf("the pick did not move on to the role: focus on %q", f.fields[f.focus].label)
		}
		r.key("right", "right")
		r.expect("$ nopacs grant set k00000000102 --role operator --tenant t000")
		r.key("enter")
		r.expect("Nothing is changed yet", "Set the role")
		r.key("enter")
		req, _ := r.fake.LastRequest("/nopacs.v1.AccessService/SetGrant").(*v1.SetGrantRequest)
		if req.GetKeyId() != "k00000000102" || req.GetRole() != v1.Role_ROLE_OPERATOR || req.GetScope().GetTenant() != "t000" {
			t.Fatalf("SetGrant sent %v", req)
		}
		r.expect("key k00000000102 now holds operator on tenant t000")
	})
}

// TestGrantSetFromAKeyPicksTheScope guards the grant form of a key: the scope
// is picked among the installation and every tenant, nothing is picked for
// the person, and the grant goes to the tenant picked.
func TestGrantSetFromAKeyPicksTheScope(t *testing.T) {
	r := newRig(t, 80, 24, func(f *fakeserver.Server) { addKeys(f, 1); addTenants(f, 3) })
	r.exec(newSetGrant(r.m.c, grantFilter{keyID: "k00000000100"}))
	r.expect("Set a role for key k00000000100", "none picked", "$ nopacs grant set k00000000100 --role reader --tenant TENANT")
	r.submit()
	r.expect("pick the scope: enter on it opens the list")
	if got := r.calls("SetGrant"); got != 0 {
		t.Fatalf("SetGrant was called %d times with no scope", got)
	}
	r.focus(lblGrantScope)
	r.key("enter")
	r.expect("installation", "every tenant", "t000", "t001", "t002", "tenant, ready, sqlite", "4 of 4 shown")
	r.typeText("t001")
	r.key("enter")
	r.expect("$ nopacs grant set k00000000100 --role reader --tenant t001")
	r.key("enter")
	r.expect("Nothing is changed yet", "Set the role")
	r.key("enter")
	req, _ := r.fake.LastRequest("/nopacs.v1.AccessService/SetGrant").(*v1.SetGrantRequest)
	if req.GetKeyId() != "k00000000100" || req.GetScope().GetTenant() != "t001" || req.GetRole() != v1.Role_ROLE_READER {
		t.Fatalf("SetGrant sent %v", req)
	}
}

// TestScopePickerFollowsTheCallersGrants guards that a picker of tenants
// never offers one the server would refuse the caller: a key that is an
// admin of t000 and a reader of t001 is offered t000 alone, and not the
// installation, without any list of tenants being read.
func TestScopePickerFollowsTheCallersGrants(t *testing.T) {
	grants := []keyGrant{{tenant: "t000", role: v1.Role_ROLE_ADMIN}, {tenant: "t001", role: v1.Role_ROLE_READER}}
	r := newKeyRig(t, 100, 30, grants, func(f *fakeserver.Server) { addTenants(f, 3) })
	r.exec(newSetGrant(r.m.c, grantFilter{keyID: "k00000000001"}))
	r.expect("Set a role for key k00000000001", "t000  (tenant, your role: admin")
	if got := r.calls("ListTenants"); got != 0 {
		t.Errorf("ListTenants was called %d times for a caller with no installation role", got)
	}
	if got := r.formOnTop().fields[0].choices; !slices.Equal(got, []string{"t000"}) {
		t.Errorf("the scopes offered are %v, want [t000]", got)
	}

	items, cut, err := readTenantPicks(context.Background(), nil, &access{tenants: map[string]v1.Role{"t002": v1.Role_ROLE_OPERATOR, "t001": v1.Role_ROLE_ADMIN}}, v1.Role_ROLE_OPERATOR)
	if err != nil || cut || len(items) != 2 || items[0].word != "t001" || items[1].word != "t002" {
		t.Errorf("readTenantPicks = %v, %v, %v; want t001 and t002 in order", items, cut, err)
	}
}

// TestGrantKeyPickerOfATenantAdminTakesATypedID guards the key picker of a
// caller who may not list every key: it offers the keys that hold a grant on
// the tenant, takes an id typed that is none of them, and sends it.
func TestGrantKeyPickerOfATenantAdminTakesATypedID(t *testing.T) {
	r := newKeyRig(t, 100, 30, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_ADMIN}}, func(f *fakeserver.Server) {
		addTenants(f, 1)
		addKeys(f, 2)
	})
	r.exec(newSetGrant(r.m.c, grantFilter{scope: tenantScope("t000")}))
	r.expect("Set a role on tenant t000")
	r.key("enter")
	r.typeText("k00000000101")
	r.expect("use this as typed")
	r.key("enter")
	r.expect("k00000000101  (typed)")
	r.key("enter")
	r.expect("Nothing is changed yet", "Set the role")
	r.key("enter")
	req, _ := r.fake.LastRequest("/nopacs.v1.AccessService/SetGrant").(*v1.SetGrantRequest)
	if req.GetKeyId() != "k00000000101" {
		t.Fatalf("SetGrant sent %v", req)
	}
}

// TestSettingPickedFitsTheValueField guards the plain settings form: the
// setting is picked among those the scope may set (a tenant's overrides
// only), the value field is then fitted to it and holds what applies now,
// and the setting is set with the value typed.
func TestSettingPickedFitsTheValueField(t *testing.T) {
	table := testSettings()
	r := newRig(t, 100, 32, func(f *fakeserver.Server) { addTenants(f, 1) })
	r.exec(newSetSetting(r.m.c, tenantScope("t000"), 0))
	r.expect("Set a setting on tenant t000", "Setting", "none picked", "pick the setting first")
	offered := r.formOnTop().fields[0].choices
	if !slices.Contains(offered, "test.retention") {
		t.Fatalf("test.retention is not offered: %v", offered)
	}
	for _, n := range offered {
		if d, _ := table.Lookup(n); !d.TenantOverride && !d.TenantOnly {
			t.Errorf("%s is offered on a tenant, which may not set it", n)
		}
	}
	if len(offered) == len(table.Names()) {
		t.Errorf("every setting is offered on a tenant")
	}
	r.typeText("test.retention")
	r.key("enter")
	r.expect("Value", "365d", "$ nopacs setting set test.retention 365d --tenant t000")
	r.key("ctrl+u")
	r.typeText("30d")
	r.expect("$ nopacs setting set test.retention 30d --tenant t000")
	r.key("enter")
	r.expect("Nothing is changed yet", "Set it")
	r.key("enter")
	req, _ := r.fake.LastRequest("/nopacs.v1.SettingsService/SetSetting").(*v1.SetSettingRequest)
	if st := req.GetSetting(); st.GetName() != "test.retention" || st.GetValue() != "30d" || st.GetScope().GetTenant() != "t000" {
		t.Fatalf("SetSetting sent %v", req)
	}

	// A setting that is true or false is a choice of the two, not a text.
	var boolName string
	for _, n := range table.Names() {
		if d, _ := table.Lookup(n); d.Form == settings.FormBool && !d.TenantOnly {
			boolName = n
			break
		}
	}
	if boolName == "" {
		t.Fatal("the settings table has no setting that is true or false")
	}
	r.exec(newSetSetting(r.m.c, installationScope(), 0))
	r.key("enter")
	r.typeText(boolName)
	for range 50 {
		if p, ok := r.m.top().(pickerScreen); !ok {
			break
		} else if w, _ := p.current(); w == boolName {
			break
		}
		r.key("down")
	}
	r.key("enter")
	f := r.formOnTop()
	if v := f.fields[1]; !slices.Equal(v.choices, []string{"true", "false"}) {
		t.Fatalf("the value of %s is not a choice of true and false: %+v", boolName, v)
	}
	r.expect("Now: ", "$ nopacs setting set "+boolName+" "+f.value(1))
}

// TestDependentChoicesFollowTheirParent guards a field whose choices depend
// on another's value (a profile's versions after the profile): picking the
// parent reads the child's choices again, the child's value for the old
// parent is cleared, and the answer of a read for an older parent that comes
// late is dropped rather than shown as the choices of the newer one.
func TestDependentChoicesFollowTheirParent(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) {
		addTenants(f, 1)
		for range 3 {
			f.AddProfileVersion("t000", "basic")
		}
		f.AddProfileVersion("t000", "strict")
	})
	profile := pickerField("Profile", "", "profile", []pickItem{{word: "basic"}, {word: "strict"}}, "basic")
	version := pickerField("Version", "", "version", nil, "")
	version.pick.parent, version.pick.read = "Profile", profileVersionsOf("t000")
	f := formScreen{base: base{id: r.m.c.newID()}, heading: "Pick a version", fields: []formField{profile, version}, verb: "ok"}
	f.submit = func(*ctx, formScreen) (tea.Cmd, error) { return nil, nil }
	f, cmd := f.startReads(r.m.c)
	r.exec(push(f, cmd))
	if got := r.formOnTop().fields[1].choices; !slices.Equal(got, []string{"3", "2", "1"}) {
		t.Fatalf("the versions of basic are %v, want newest first [3 2 1]", got)
	}
	r.focus("Version")
	r.key("enter", "down", "down", "enter")
	if got := r.formOnTop().value(1); got != "1" {
		t.Fatalf("the version picked is %q, want 1", got)
	}
	r.focus("Profile")
	before := r.formOnTop().fields[1].pick.gen
	r.key("right")
	f = r.formOnTop()
	if got := f.fields[1].choices; !slices.Equal(got, []string{"1"}) || f.value(1) != "1" {
		t.Fatalf("after strict the versions are %v (value %q), want [1] picked", got, f.value(1))
	}
	// A late answer of the read for basic is dropped.
	r.send(deliverMsg{to: f.id, msg: pickReadMsg{field: 1, gen: before, items: []pickItem{{word: "3"}, {word: "2"}, {word: "1"}}}})
	if got := r.formOnTop().fields[1].choices; !slices.Equal(got, []string{"1"}) {
		t.Fatalf("a late answer for the old profile replaced the choices: %v", got)
	}

	// A receiver's rule sets are read for the receiver the parent names.
	_, _, _ = ruleSetsOf("t000")(context.Background(), r.m.c.client, "raw")
	if req, _ := r.fake.LastRequest("/nopacs.v1.RouteService/ListRuleSets").(*v1.ListRuleSetsRequest); req.GetReceiver() != "raw" || req.GetTenant() != "t000" {
		t.Errorf("the rule sets were asked as %v", req)
	}
}

// TestPickerOverACutList guards a list longer than a picker reads: the picker
// says it holds the first 1,000 and that typing narrows those, and narrowing
// still finds a key among them.
func TestPickerOverACutList(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) { addKeys(f, choiceMost+5); addTenants(f, 1) })
	r.exec(newSetGrant(r.m.c, grantFilter{scope: tenantScope("t000")}))
	r.key("enter")
	r.expect("first 1,000", "1,000 of 1,000 shown")
	r.typeText("holder 999")
	r.expect("k00000001099", "1 of 1 shown")
}

// TestKeyPickerNarrowsByIdPrefixOnTheServer guards a cut list of every key:
// typing an id prefix asks the server for the keys that start with it (the id
// prefix of ListKeys), so a key past the first 1,000 is found; a holder's name
// is answered from the list read, without a call that the server would refuse.
func TestKeyPickerNarrowsByIdPrefixOnTheServer(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) { addKeys(f, choiceMost+5); addTenants(f, 1) })
	r.exec(newSetGrant(r.m.c, grantFilter{scope: installationScope()}))
	r.key("enter")
	r.expect("first 1,000", "1,000 of 1,000 shown")
	r.typeText("k00000001104")
	r.expect("k00000001104", "1 of 1 shown")
	req, _ := r.fake.LastRequest("/nopacs.v1.AccessService/ListKeys").(*v1.ListKeysRequest)
	if req.GetIdPrefix() == "" || !strings.HasPrefix("k00000001104", req.GetIdPrefix()) {
		t.Fatalf("the narrowing asked %v, want an id prefix of k00000001104", req)
	}
	for range len("k00000001104") {
		r.key("backspace")
	}
	r.expect("first 1,000", "1,000 of 1,000 shown")
	r.typeText("holder ")
	before := r.calls("ListKeys")
	r.typeText("5")
	r.expect("holder 5")
	if got := r.calls("ListKeys"); got != before {
		t.Errorf("text past a space made %d more ListKeys calls, want none", got-before)
	}
}

// TestKeyIDPrefixOK guards which typed texts are sent as an id prefix.
func TestKeyIDPrefixOK(t *testing.T) {
	for text, want := range map[string]bool{"": false, "k0001": true, "a_b-C9": true, "holder 5": false, "abcdefghijklm": false, "abcdefghijkl": true, "é": false} {
		if got := keyIDPrefixOK(text); got != want {
			t.Errorf("keyIDPrefixOK(%q) = %v, want %v", text, got, want)
		}
	}
}

// TestCatalogPickerWalksTheLevels guards the catalog picker: patients first,
// right goes down to the studies of the one under the cursor and to its
// series, left goes up, enter picks the level shown, and the field takes the
// path as the commands write it.
func TestCatalogPickerWalksTheLevels(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, catalogSetup)
		target := catalogField("Target", "", catalogSpec{tenant: "t000", shallowest: levelStudy, deepest: levelSeries}, "")
		f := formScreen{base: base{id: r.m.c.newID()}, heading: "Pick a target", fields: []formField{target, {label: "Reason"}}, verb: "ok"}
		f.cmdOf = func(f formScreen) string { return "nopacs hold place t000 " + f.valueOf("Target") }
		f.submit = func(*ctx, formScreen) (tea.Cmd, error) { return nil, nil }
		r.exec(push(f, nil))
		r.expect("none picked: enter opens the catalog of t000")
		r.key("enter")
		r.expect("Pick a patient of t000", "pat-a", "1 studies", "$ nopacs hold place t000 pat-a")
		r.key("enter")
		r.expect("pick a study or below: right goes down")
		r.key("right")
		r.expect("Pick a study of t000 › patient pat-a", "stu-1", "20240105", "$ nopacs hold place t000 pat-a/stu-1")
		r.key("right")
		r.expect("Pick a series of t000 › patient pat-a › study stu-1", "ser-1", "ser-2", "2 of 2 shown")
		r.typeText("report")
		r.expect("ser-2", "1 of 2 shown")
		r.key("right")
		r.expect("Pick a series") // the deepest level goes no further
		r.key("left")
		r.expect("Pick a study of t000 › patient pat-a", "stu-1")
		r.key("enter")
		if got := r.formOnTop().valueOf("Target"); got != "pat-a/stu-1" {
			t.Fatalf("the target picked is %q, want pat-a/stu-1", got)
		}
		r.expect("pat-a/stu-1", "$ nopacs hold place t000 pat-a/stu-1")
		if r.calls("ListStudies") == 0 || r.calls("ListSeries") == 0 {
			t.Errorf("the levels were not read: studies %d, series %d", r.calls("ListStudies"), r.calls("ListSeries"))
		}
	})
}

// TestPickerKeysLeaveExistingFormsAlone guards the keys of forms without a
// picker: enter still moves to the next field and sends from the last, and
// left and right still choose among a few words.
func TestPickerKeysLeaveExistingFormsAlone(t *testing.T) {
	r := newRig(t, 80, 24, nil)
	sent := false
	f := formScreen{base: base{id: r.m.c.newID()}, heading: "Plain", verb: "ok",
		fields: []formField{{label: "Name"}, {label: "Kind", choices: []string{"a", "b", "c"}}}}
	f.submit = func(*ctx, formScreen) (tea.Cmd, error) { sent = true; return nil, nil }
	r.exec(push(f, nil))
	r.typeText("x")
	r.key("enter")
	if got := r.formOnTop().focus; got != 1 {
		t.Fatalf("enter on the first field moved to %d", got)
	}
	r.key("right")
	if got := r.formOnTop().value(1); got != "b" {
		t.Fatalf("right chose %q", got)
	}
	r.key("enter")
	if !sent {
		t.Fatal("enter on the last field did not send the form")
	}
	if !strings.Contains(r.screen(), "waiting for the server") {
		t.Errorf("the form did not say it waits:\n%s", r.screen())
	}
}

// TestAPickerHeadingTakesTheArticleOfItsNoun guards the heading of a picker:
// it says "a" before a noun that starts with a consonant sound and "an"
// before a vowel sound, as "Pick an element" and "Pick an instance", never
// "Pick a element".
func TestAPickerHeadingTakesTheArticleOfItsNoun(t *testing.T) {
	for noun, want := range map[string]string{
		"element": "an element", "instance": "an instance", "series": "a series", "study": "a study", "patient": "a patient",
		"profile version": "a profile version", "unit": "a unit", "umbrella": "an umbrella", "hour": "an hour", "UID": "a UID",
		"SOP class": "an SOP class", "CT": "a CT", "key": "a key", "": "",
	} {
		if got := withArticle(noun); got != want {
			t.Errorf("withArticle(%q) = %q, want %q", noun, got, want)
		}
	}
	p := pickerScreen{opts: pickerOpts{what: "element"}, form: formScreen{fields: []formField{{label: "Element"}}}}
	if got := p.title(nil); got != "Pick an element for element" {
		t.Errorf("the heading of an element picker is %q", got)
	}
}
