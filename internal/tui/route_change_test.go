// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"path/filepath"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// ruleSetFile writes a rule set's JSON, as "nopacs route export" writes one,
// whose one archive rule names a profile version, so activating it needs a
// trial or a forced activation.
func ruleSetFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rules.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const profiledRuleSet = `{"archiveRules":[{"name":"lab-new","storage":"main","when":"Modality = \"MR\"","profile":{"name":"research","version":1}}],"comment":"from the file"}`

// TestNewRuleSetVersionIsMadeFromAFileAndLandsNotRunning guards the creation of
// a version from a JSON file: the file is read and sent as the command sends it
// (the receiver, the rules, a comment that replaces the file's), never with an
// activation; a file that is not a rule set is refused before anything is sent;
// a refusal for a storage the tenant lacks shows its reason on the form and
// stores nothing; and a made version lands on a screen that says it is not
// running and offers its dry run, with the receiver still on its earlier
// version.
func TestNewRuleSetVersionIsMadeFromAFileAndLandsNotRunning(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, routeSetup)
		makeRuleSets(t, r)
		openRuleSets(r)
		r.key("n")
		r.expect("Make a rule set version for scanner1 from a file", "File", "Comment")
		r.refuse("Activate", "Force")
		creates, activations := r.fake.RouteChanges()
		base, baseActs := len(creates), len(activations)

		// No file, a file that is not there, a misspelled field: nothing is sent.
		r.key("enter", "enter")
		r.expect("give the path of the rule set's file")
		r.key("up")
		r.typeText(filepath.Join(t.TempDir(), "absent.json"))
		r.key("enter", "enter")
		if w >= 200 {
			r.expect("cannot read")
		}
		r.key("up", "ctrl+u")
		r.typeText(ruleSetFile(t, `{"archiveRule":[]}`))
		r.key("enter", "enter")
		if w >= 200 {
			r.expect("is not a rule set")
		}
		if got, _ := r.fake.RouteChanges(); len(got) != base {
			t.Fatalf("a version was sent from a file that is not a rule set")
		}

		// A storage the tenant lacks is refused by the server: shown on the form.
		r.key("up", "ctrl+u")
		r.typeText(ruleSetFile(t, `{"archiveRules":[{"name":"lab-x","storage":"absent"}]}`))
		r.key("enter", "enter")
		r.expect("the tenant has no storage named absent")
		if n := countVersions(t, r); n != 2 {
			t.Fatalf("a rule naming a storage the tenant lacks was stored: %d versions", n)
		}
		base++

		// Made: the comment replaces the file's, nothing is activated.
		r.key("up", "ctrl+u")
		r.typeText(ruleSetFile(t, profiledRuleSet))
		r.key("enter")
		r.typeText("by hand")
		r.key("enter")
		creates, activations = r.fake.RouteChanges()
		if len(creates) != base+1 || len(activations) != baseActs {
			t.Fatalf("the version was not sent as a creation alone: %d creations, %d activations", len(creates)-base, len(activations)-baseActs)
		}
		q := creates[len(creates)-1]
		if q.GetTenant() != "t000" || q.GetReceiver() != "scanner1" || q.GetActivate() || q.GetForce() || q.GetForceReason() != "" ||
			q.GetRuleSet().GetArchiveRules()[0].GetName() != "lab-new" || q.GetRuleSet().GetArchiveRules()[0].GetProfile().GetName() != "research" ||
			q.GetRuleSet().GetComment() != "by hand" {
			t.Fatalf("the request: %v", q)
		}
		r.expect("Rule set scanner1@3 is made, not running", "try it on the latest studies", "Running", "no")
		if n := countVersions(t, r); n != 3 {
			t.Fatalf("%d versions held, want 3", n)
		}
		r.key("esc")
		r.expect("Rule sets of scanner1", "by hand")
		r.expectRow("1", "yes")
	})
}

// countVersions counts the receiver's rule set versions the server holds.
func countVersions(t *testing.T, r *rig) int {
	t.Helper()
	res, err := r.m.c.client.Routes.ListRuleSets(t.Context(), &v1.ListRuleSetsRequest{Tenant: "t000", Receiver: "scanner1"})
	if err != nil {
		t.Fatal(err)
	}
	return len(res.GetRuleSets())
}

// TestForceActivateAsksForTheReceiversNameAndTheReason guards the forced
// activation of a version: the receiver's name is typed first, the reason is
// needed, and the request carries force and the reason; the plain activation of
// the same version is refused on its form with the server's reason, which names
// the way out.
func TestForceActivateAsksForTheReceiversNameAndTheReason(t *testing.T) {
	r := newRig(t, 140, 40, routeSetup)
	makeRuleSets(t, r)
	if _, err := r.m.c.client.Routes.CreateRuleSet(t.Context(), &v1.CreateRuleSetRequest{Tenant: "t000", Receiver: "scanner1",
		RuleSet: &v1.RuleSet{ArchiveRules: []*v1.ArchiveRule{{Name: "lab-p", Storage: "main", Profile: &v1.ProfileVersionRef{Name: "research", Version: 1}}}}}); err != nil {
		t.Fatal(err)
	}
	openRuleSets(r)
	// Version 3 is the newest, under the cursor. Activating leads to the dry run
	// first, whose result offers the activation; the server refuses it.
	r.fake.SetRouteAnswers(nil, &v1.DryRunRoutesResponse{Version: 3, Same: 1}, nil)
	r.key("g")
	r.expect("Try rule set 3 of scanner1")
	if r.calls("ActivateRuleSet") != 0 {
		t.Fatal("activate asked the server to run the version before it was tried")
	}
	r.key("enter")
	r.expect("Dry run of scanner1@3", "run it on the receiver")
	r.key("r")
	r.expect("Run rule set 3 on scanner1", "Tried on the latest")
	r.typeText("scanner1")
	r.key("enter")
	r.expect("Run rule set 3 on scanner1", "was not tried over the receiver's last receptions")
	r.key("esc")

	r.key("f")
	r.expect("Force rule set 3 on scanner1", "Type the name", "Reason", "audit log")
	_, before := r.fake.RouteChanges()
	r.key("enter", "enter")
	r.expect("not done: type scanner1 exactly")
	r.key("up", "ctrl+u")
	r.typeText("scanner1")
	r.key("enter", "enter")
	r.expect("say why the activation is forced")
	if _, got := r.fake.RouteChanges(); len(got) != len(before) {
		t.Fatalf("a forced activation was sent with no reason")
	}
	r.typeText("the site accepts it")
	r.key("enter")
	_, got := r.fake.RouteChanges()
	q := got[len(got)-1]
	if len(got) != len(before)+1 || q.GetVersion() != 3 || !q.GetForce() || q.GetForceReason() != "the site accepts it" {
		t.Fatalf("the forced activation asked: %v", got)
	}
	r.expect("receiver scanner1 runs rule set version 3", "Rule sets of scanner1")

	// Retiring: running none is an activation of version 0, with no force.
	r.key("z")
	r.typeText("scanner1")
	r.key("enter")
	_, got = r.fake.RouteChanges()
	if q := got[len(got)-1]; q.GetVersion() != 0 || q.GetForce() {
		t.Fatalf("running none asked: %v", q)
	}
	r.expect("receiver scanner1 runs no rule set")
}

// TestRuleSetChangeKeysFollowTheRoleAndTheMask guards who is offered the keys
// that change a receiver's rules: an admin on the tenant, and no masked key,
// which the server refuses; a reader and an operator are offered none.
func TestRuleSetChangeKeysFollowTheRoleAndTheMask(t *testing.T) {
	open := func(role v1.Role, masked bool) *rig {
		setup, grant := routeSetup, keyGrant{tenant: "t000", role: role}
		if masked {
			setup, grant = maskedKeySetup(routeSetup), keyGrant{role: role}
		}
		r := newKeyRig(t, 140, 40, []keyGrant{grant}, setup)
		makeRuleSets(t, r)
		r.key("enter", "enter", "r", "enter", "v")
		r.expect("Rule sets of scanner1")
		helpOf(r, "Rule sets of scanner1")
		return r
	}
	r := open(v1.Role_ROLE_OPERATOR, false)
	r.refuse("new from file", "new version from this one", "force activate", "activate", "run none")
	r = open(v1.Role_ROLE_ADMIN, false)
	r.expect("new from file", "new version from this one", "force activate", "activate", "run none")
	r = open(v1.Role_ROLE_ADMIN, true)
	r.expect("hits")
	r.refuse("new from file", "new version from this one", "force activate", "run none")
}

// TestRuleSetFormClearsTheFilesCommentWithTwoQuotes guards the comment field of
// the version form: empty leaves the file's own comment, as the command does
// without --comment, and two quotes send an empty comment that replaces it, as
// --comment "" does.
func TestRuleSetFormClearsTheFilesCommentWithTwoQuotes(t *testing.T) {
	r := newRig(t, 120, 30, routeSetup)
	makeRuleSets(t, r)
	openRuleSets(r)
	creates, _ := r.fake.RouteChanges()
	base := len(creates)

	r.key("n")
	r.typeText(ruleSetFile(t, profiledRuleSet))
	r.key("enter", "enter")
	creates, _ = r.fake.RouteChanges()
	if len(creates) != base+1 || creates[base].GetRuleSet().GetComment() != "from the file" {
		t.Fatalf("an empty comment field changed the file's comment: %v", creates)
	}
	r.expect("is made, not running")
	r.key("esc")

	r.key("n")
	r.typeText(ruleSetFile(t, profiledRuleSet))
	r.key("enter")
	r.typeText(`""`)
	r.key("enter")
	creates, _ = r.fake.RouteChanges()
	if len(creates) != base+2 || creates[base+1].GetRuleSet().GetComment() != "" || len(creates[base+1].GetRuleSet().GetArchiveRules()) != 1 {
		t.Fatalf("two quotes did not clear the file's comment: %v", creates)
	}
}
