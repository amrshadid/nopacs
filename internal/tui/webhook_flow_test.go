// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// createWebhookProc and updateWebhookProc are the procedures of the calls
// that make and change a webhook.
const (
	createWebhookProc = "/nopacs.v1.WebhookService/CreateWebhook"
	updateWebhookProc = "/nopacs.v1.WebhookService/UpdateWebhook"
)

// TestEventGroupsCoverEveryTypeOnce guards the groups the event types are
// chosen by: each tenant type is in exactly one tenant group, each type of
// the installation's feed in exactly one feed group, together they are every
// type the contract has, no group or preset names more than the 16 a webhook
// takes, and every type has its line of meaning.
func TestEventGroupsCoverEveryTypeOnce(t *testing.T) {
	seen := map[v1.EventType]bool{}
	for _, inst := range []bool{false, true} {
		in := map[v1.EventType]int{}
		for _, g := range eventGroupsFor(inst) {
			if len(g.types) == 0 || len(g.types) > maxWebhookTypes {
				t.Errorf("group %q holds %d types", g.name, len(g.types))
			}
			for _, ty := range g.types {
				in[ty]++
				seen[ty] = true
			}
		}
		for ty, n := range in {
			if n != 1 {
				t.Errorf("type %s is in %d groups (installation feed %v), want one", ty, n, inst)
			}
		}
		for _, p := range eventPresetsFor(inst) {
			if len(p.types) == 0 || len(p.types) > maxWebhookTypes {
				t.Errorf("preset %q holds %d types", p.name, len(p.types))
			}
			for _, ty := range p.types {
				if in[ty] == 0 {
					t.Errorf("preset %q names %s, which no group of its kind holds", p.name, ty)
				}
			}
		}
	}
	for n, name := range output.EventTypes() {
		ty := v1.EventType(n)
		if ty == v1.EventType_EVENT_TYPE_UNSPECIFIED {
			continue
		}
		if !seen[ty] {
			t.Errorf("type %s is in no group", name)
		}
		if eventMeaning[ty] == "" {
			t.Errorf("type %s has no line of what it reports", name)
		}
	}
}

// TestWebhookTypeMarkingStopsAtTheLimit guards the count against 16 on the
// event types screen: marking the seventeenth type is refused with the count
// said and nothing marked, a group that would pass the limit is refused, and
// every type is a named choice that clears the marks.
func TestWebhookTypeMarkingStopsAtTheLimit(t *testing.T) {
	r := newRig(t, 120, 40, addPeers)
	r.key("1", "enter", "W", "a")
	r.focus(lblHookTypes)
	r.key("enter")
	var words []string
	for _, g := range eventGroupsFor(false) {
		for _, ty := range g.types {
			words = append(words, eventWord(ty))
		}
	}
	slices.Sort(words)
	words = slices.Compact(words)
	for _, w := range words[:maxWebhookTypes] {
		r.moveToType(w)
		r.key("space")
	}
	r.expect("16 of 16 types marked")
	r.moveToType(words[maxWebhookTypes])
	r.key("space")
	r.expect("not marked: a webhook names at most 16 types", "16 of 16 types marked")
	if s := r.m.top().(eventTypesScreen); s.count() != maxWebhookTypes {
		t.Errorf("%d types marked after the refused one", s.count())
	}
	r.key("home")
	for i, row := range r.m.top().(eventTypesScreen).rows {
		if row.kind == rowEvery {
			for range i {
				r.key("down")
			}
			break
		}
	}
	r.key("space")
	r.expect("every type is delivered")
	if s := r.m.top().(eventTypesScreen); s.count() != 0 {
		t.Errorf("every type left %d types marked", s.count())
	}
}

// TestWebhookIsTestedBeforeItIsSaved guards the order of an add: the first
// request is a test delivery with validate_only that saves nothing, the
// answer shows its status and time, the steps offer Add only when it passed,
// a failing endpoint offers Add anyway after asking, and only Add makes the
// real request, with the flow's idempotency key, whose secret is shown once
// before the webhook.
func TestWebhookIsTestedBeforeItIsSaved(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		r.key("1", "enter", "W", "a")
		flat := strings.Join(strings.Fields(r.screen()), " ")
		for _, want := range []string{"signed with a secret made for the test alone, so an endpoint that checks the signature refuses it", "The real secret signs the first real delivery"} {
			if !strings.Contains(flat, want) {
				t.Errorf("the form does not say %q:\n%s", want, r.screen())
			}
		}
		r.put(lblHookName, "platform")
		r.put(lblHookURL, "https://platform.example/in")
		r.markTypes("study-settled")
		r.submit()
		r.expect("test delivery", "the endpoint took it", "nothing is saved yet", "> Add")
		req, _ := r.fake.LastRequest(createWebhookProc).(*v1.CreateWebhookRequest)
		if r.calls("CreateWebhook") != 1 || !req.GetValidateOnly() {
			t.Fatalf("after the test: %d CreateWebhook, validate_only %v", r.calls("CreateWebhook"), req.GetValidateOnly())
		}
		if got, err := r.m.c.client.Webhooks.ListWebhooks(t.Context(), &v1.ListWebhooksRequest{Tenant: "lab1"}); err != nil || len(got.GetWebhooks()) != 0 {
			t.Fatalf("a webhook was saved by the test: %v, %v", got, err)
		}
		r.key("enter")
		req, _ = r.fake.LastRequest(createWebhookProc).(*v1.CreateWebhookRequest)
		if r.calls("CreateWebhook") != 2 || req.GetValidateOnly() || len(req.GetIdempotencyKey()) != 16 {
			t.Fatalf("after Add: %d CreateWebhook, last %v", r.calls("CreateWebhook"), req)
		}
		r.expect("New webhook secret", "whsec_")
	})
}

// TestWebhookFailedTestOffersNoPlainAdd guards a test delivery that failed:
// the steps name what the endpoint answered, offer no plain Add, and Add
// anyway asks first and saves nothing until yes is chosen.
func TestWebhookFailedTestOffersNoPlainAdd(t *testing.T) {
	r := newRig(t, 120, 40, addPeers)
	r.key("1", "enter", "W", "a")
	r.put(lblHookName, "platform")
	r.put(lblHookURL, "https://refuses.example/in")
	r.submit()
	r.expect("test delivery", "the endpoint did not take it", "Add anyway", "Change the values")
	r.refuse("> Add\n")
	if r.calls("CreateWebhook") != 1 {
		t.Fatalf("%d CreateWebhook calls after a failed test", r.calls("CreateWebhook"))
	}
	r.key("down", "enter")
	r.expect("Add the webhook anyway?")
	if r.calls("CreateWebhook") != 1 {
		t.Fatal("Add anyway saved before it asked")
	}
}

// TestWebhookChangeIsTestedThenSavedWithTheEtag guards a change: the test
// delivery comes first with validate_only and saves nothing, then Save the
// change sends only what changed with the etag the webhook was read with.
func TestWebhookChangeIsTestedThenSavedWithTheEtag(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPeers(f)
		f.AddWebhook("lab1", "hook", "https://h.example/in")
	})
	r.key("1", "enter", "W", "e")
	r.expect("Change webhook hook")
	// The change's test is signed with the webhook's own secret, so the
	// screen says an endpoint that checks signatures accepts it (the add's
	// test, signed with a throwaway secret, says it refuses).
	flat := strings.Join(strings.Fields(r.screen()), " ")
	if !strings.Contains(flat, "signed with this webhook's own secret, so an endpoint that checks the signature accepts it") || strings.Contains(flat, "made for the test alone") {
		t.Errorf("the change's form does not say what signs its test:\n%s", r.screen())
	}
	r.markTypes("study-settled")
	r.submit()
	r.expect("test delivery", "Save the change")
	req, _ := r.fake.LastRequest(updateWebhookProc).(*v1.UpdateWebhookRequest)
	if r.calls("UpdateWebhook") != 1 || !req.GetValidateOnly() {
		t.Fatalf("after the test: %d UpdateWebhook, validate_only %v", r.calls("UpdateWebhook"), req.GetValidateOnly())
	}
	r.key("enter")
	req, _ = r.fake.LastRequest(updateWebhookProc).(*v1.UpdateWebhookRequest)
	if r.calls("UpdateWebhook") != 2 || req.GetValidateOnly() || req.GetEtag() == "" || strings.Join(req.GetUpdateMask().GetPaths(), ",") != "event_types" {
		t.Fatalf("after Save: %d UpdateWebhook, last %v", r.calls("UpdateWebhook"), req)
	}
}

// TestWebhookChangeSaysThatItChangedSinceItWasOpened guards the etag of a
// webhook's change: another admin's change between the test delivery and the
// save is refused, the screen says the webhook changed since it was opened and
// offers to read it again, never to save it anyway.
func TestWebhookChangeSaysThatItChangedSinceItWasOpened(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPeers(f)
		f.AddWebhook("lab1", "hook", "https://h.example/in")
	})
	r.key("1", "enter", "W", "e")
	r.expect("Change webhook hook")
	r.markTypes("study-settled")
	r.submit()
	r.expect("test delivery", "Save the change")
	if _, err := r.m.c.client.Webhooks.UpdateWebhook(t.Context(), &v1.UpdateWebhookRequest{Tenant: "lab1",
		Webhook: &v1.Webhook{Name: "hook", Url: "https://h.example/other"}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"url"}}}); err != nil {
		t.Fatal(err)
	}
	r.key("enter")
	r.expect("changed since you opened it", "Read it again")
	r.refuse("Save the change", "Save anyway")
	r.key("enter")
	r.expect("Change webhook hook")
}

// TestWebhookURLNeverReachesTheCommandOrANote guards a URL that may hold a
// token: the command shown for the form, the steps and the saved webhook
// writes it as URL, and the note after the save does not hold it; the field
// where it is typed and the webhook's own screen do show it to the one who
// typed it.
func TestWebhookURLNeverReachesTheCommandOrANote(t *testing.T) {
	const token = "tok-9f3a7c"
	r := newRig(t, 140, 40, addPeers)
	r.key("1", "enter", "W", "a")
	r.put(lblHookName, "platform")
	r.put(lblHookURL, "https://platform.example/in?token="+token)
	r.testAndAdd()
	r.expect("New webhook secret")
	r.key("enter", "y")
	r.expect("Webhook platform")
	for i, f := range r.frames {
		for _, line := range strings.Split(f, "\n") {
			if strings.Contains(line, token) && (strings.HasPrefix(strings.TrimSpace(line), "$ ") || strings.Contains(line, "undo:") || strings.Contains(line, "saved")) {
				t.Errorf("frame %d shows the URL's token outside a field: %q", i, line)
			}
		}
	}
	if strings.Contains(r.m.note, token) {
		t.Errorf("the note holds the token: %q", r.m.note)
	}
}

// TestWebhookSecretIsOnItsScreenOnly guards the signing secret of a webhook:
// it is drawn on the screen made to show it and in no frame of any other,
// the quit keys ask there, and once it is left no state of the program holds
// it.
func TestWebhookSecretIsOnItsScreenOnly(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		r.key("1", "enter", "W", "a")
		r.put(lblHookName, "platform")
		r.put(lblHookURL, "https://platform.example/in")
		r.testAndAdd()
		s, ok := r.m.top().(secretScreen)
		if !ok {
			t.Fatalf("the top screen is %T, want the secret's", r.m.top())
		}
		value := s.secret.reveal()
		if !strings.HasPrefix(value, "whsec_") {
			t.Fatalf("the secret read %q", value)
		}
		r.expect(value, "This is the only time the secret is shown")
		r.key("q")
		if r.quit {
			t.Fatal("q quit the program at once from the secret's screen")
		}
		r.key("n")
		r.key("enter", "y")
		r.expect("Webhook platform")
		r.refuse(value)
		for i, f := range r.frames {
			if strings.Contains(f, value) && r.tops[i] != "tui.secretScreen" {
				t.Errorf("frame %d, of %s, shows the secret", i, r.tops[i])
			}
		}
		if stateHolds(r.m, value) {
			t.Error("the program's state holds the secret after its screen was left")
		}
	})
}
