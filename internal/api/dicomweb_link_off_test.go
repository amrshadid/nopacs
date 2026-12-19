// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
)

// refusedLike asks rest in both forms of the link made and fails unless each
// answer is the one a forged link of a tenant that is not there gets, byte
// for byte, with one refused entry in the installation's log that says
// reason.
func (f *linkFixture) refusedLike(t *testing.T, made *v1.CreateStudyLinkResponse, rest, reason string) {
	t.Helper()
	tok := secret.StudyLinkPrefix + strings.Repeat("A", secret.LinkTokenLength)
	forged := formsOf(&v1.CreateStudyLinkResponse{Token: tok, LinkPath: api.StudyLinkPath("nothere", tok), TenantPath: "/tenants/nothere/dicom-web"})
	for i, fm := range formsOf(made) {
		want, got := f.ask(t, forged[i], rest), f.ask(t, fm, rest)
		if want.status != http.StatusUnauthorized || got.status != want.status || !bytes.Equal(got.body, want.body) {
			t.Errorf("%s: %d %q, want what a forged one gets: %d %q", fm.name, got.status, clipBody(got.body), want.status, clipBody(want.body))
		}
		en := entriesOf(f.f.masterLog(), got.header.Get(api.RequestIDHeader))
		if len(en) != 1 || en[0].Outcome != master.OutcomeRefused || !strings.Contains(en[0].Reason, reason) {
			t.Errorf("%s: the installation's entries are %+v, want one refused with %q", fm.name, en, reason)
		}
	}
}

// opened fails unless both forms of the link made answer rest.
func (f *linkFixture) opened(t *testing.T, made *v1.CreateStudyLinkResponse, rest string) {
	t.Helper()
	for _, fm := range formsOf(made) {
		if a := f.ask(t, fm, rest); a.status != http.StatusOK {
			t.Errorf("%s: %d %q, want the study", fm.name, a.status, clipBody(a.body))
		}
	}
}

// TestStudyLinksAreOffUntilTurnedOn guards study-link.enabled: no link is made
// in a tenant where no one turned links on, and the refusal names the
// setting; turning them off stops the links that are open, in both forms, at
// the next request and before the first byte of one being planned; turning
// them on again opens them, since none was revoked; and a masked key,
// whatever its grants, changes nothing of it.
func TestStudyLinksAreOffUntilTurnedOn(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	made, scope := f.made(t, nil), tenantScope("lab1")
	off := func(value string) { f.f.setSetting(scope, "study-link.enabled", value) }
	f.opened(t, made, "studies")
	off("false")
	f.refusedLike(t, made, "studies", "study-link.enabled")
	if o := f.link(f.f.lab1Reader, nil); o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "study-link.enabled") {
		t.Errorf("a link made while they are off: %v", o.err)
	}
	masked, _ := f.f.maskedKey(f.f.onTenant("lab1", master.RoleAdmin))
	for _, o := range []outcome{
		call(f.f.as(masked).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: "study-link.enabled", Scope: scope, Value: "true"}}),
		call(f.f.as(masked).settings.UnsetSetting, &v1.UnsetSettingRequest{Name: "study-link.enabled", Scope: scope}),
	} {
		if o.code() != connect.CodePermissionDenied {
			t.Errorf("a masked admin changes study-link.enabled: %v", o.err)
		}
	}
	mustCall[*v1.SetSettingResponse](t, "an admin of the tenant turns them on",
		call(f.f.as(f.f.lab1Admin).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: "study-link.enabled", Scope: scope, Value: "true"}}))
	f.opened(t, made, "studies")

	api.SetBeforeLinkCheck(f.s.h, func() { off("false") })
	for _, fm := range formsOf(made) {
		a := f.ask(t, fm, "studies")
		en := entriesOf(f.f.masterLog(), a.header.Get(api.RequestIDHeader))
		if a.status != http.StatusUnauthorized || len(a.body) != 0 || len(en) != 1 || !strings.Contains(en[0].Reason, "turned off") {
			t.Errorf("%s, turned off while it was planned: %d %q, entries %+v", fm.name, a.status, clipBody(a.body), en)
		}
		off("true")
	}
	api.SetBeforeLinkCheck(f.s.h, nil)
	// Without a value of its own the tenant has the default, which is off.
	mustCall[*v1.UnsetSettingResponse](t, "unset", call(f.f.as(f.f.lab1Admin).settings.UnsetSetting, &v1.UnsetSettingRequest{Name: "study-link.enabled", Scope: scope}))
	f.refusedLike(t, made, "studies", "study-link.enabled")
}

// TestStudyLinkOfAMovedTenantOpensNothing guards a tenant handed to another
// installation: its keys still read it here until it is taken over, but its
// links, which no one here can revoke any more, open nothing from the next
// request on, and one whose answer is being planned sends nothing.
func TestStudyLinkOfAMovedTenantOpensNothing(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	made := f.made(t, nil)
	f.opened(t, made, "studies")
	hand := func(to master.TenantState) {
		t.Helper()
		if err := f.f.registry.SetHandoff(ctx, "lab1", to, "handed to another installation", f.f.setupEntry(), master.LocalOperator()); err != nil {
			t.Fatal(err)
		}
	}
	api.SetBeforeLinkCheck(f.s.h, func() { hand(master.StateMoved) })
	a := f.ask(t, formsOf(made)[0], "studies")
	if a.status != http.StatusUnauthorized || len(a.body) != 0 {
		t.Errorf("handed over while the answer was planned: %d %q", a.status, clipBody(a.body))
	}
	api.SetBeforeLinkCheck(f.s.h, nil)
	f.refusedLike(t, made, "studies/"+f.a.studyUID+"/metadata", "handed to another installation")
	if o := call(f.f.as(f.f.lab1Reader).studyLinks.RevokeStudyLink, &v1.RevokeStudyLinkRequest{Tenant: "lab1", Id: made.GetLink().GetId()}); o.code() != connect.CodeFailedPrecondition {
		t.Errorf("a link revoked in a moved tenant: %v", o.err)
	}
	if a := f.get(t, "studies"); a.status != http.StatusOK {
		t.Errorf("a key's own read of a moved tenant: %d", a.status)
	}
	// Given back, the tenant serves its links as before.
	hand(master.StateReady)
	f.opened(t, made, "studies")
}

// TestStudyLinkOfATenantThatIsDownIsRefusedAsForged guards what a stranger
// learns of a tenant whose database does not answer: nothing, since the
// answer, the entry in the installation's log and the pace are those of a
// tenant that is not there; only the entry's reason, which no caller is told,
// says the link was not looked up.
func TestStudyLinkOfATenantThatIsDownIsRefusedAsForged(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	f.f.downTenant("lab9")
	tok := secret.StudyLinkPrefix + strings.Repeat("B", secret.LinkTokenLength)
	down := &v1.CreateStudyLinkResponse{Token: tok, LinkPath: api.StudyLinkPath("lab9", tok), TenantPath: "/tenants/lab9/dicom-web"}
	f.refusedLike(t, down, "studies", "could not be looked up")
}

// TestASearchsRefusalHoldsNoCredential guards the text a refused search names:
// a key, a link's token of either kind, whole, encoded or with more around
// it, is left out of the answer and of the audit entry, not cut to its first
// characters, whoever asks; and a name that holds none is still said.
func TestASearchsRefusalHoldsNoCredential(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	made := f.made(t, nil)
	other := strings.Repeat("Zq7_", 11)[:secret.LinkTokenLength]
	secrets := map[string]string{
		"a key": f.f.lab1Admin.key, "the link's own token": made.GetToken(), "another link's token": secret.StudyLinkPrefix + other,
		"a package's token": secret.PackageLinkPrefix + other, "a package's token without a prefix": other,
	}
	callers := map[string]func(rest string) httpAnswer{
		"a key":  func(rest string) httpAnswer { return f.get(t, rest) },
		"a link": func(rest string) httpAnswer { return f.ask(t, formsOf(made)[1], rest) },
	}
	for who, ask := range callers {
		for name, s := range secrets {
			tail := s[len(s)-30:]
			// The text of a secret's middle is what a cut would leave.
			middle := s[len(s)-40 : len(s)-28]
			for _, rest := range []string{"studies?" + s + "=1", "studies?includefield=" + s, "studies?x" + s + "x=1", "studies?includefield=aaaaaaaaaaaaaaaaaaaa" + s,
				"studies?" + strings.ReplaceAll(s, "_", "%255F") + "=1"} {
				a := ask(rest)
				if a.status != http.StatusBadRequest {
					t.Errorf("%s, %s: %d", who, name, a.status)
				}
				said := string(a.body) + fmt.Sprintf("%v", a.header) + fmt.Sprintf("%+v", entriesOf(append(f.f.tenantLog("lab1"), f.f.masterLog()...), a.header.Get(api.RequestIDHeader)))
				if strings.Contains(said, tail) || strings.Contains(said, middle) {
					t.Errorf("%s, %s: the refusal holds part of it: %s", who, name, said)
				}
			}
		}
		a := ask("studies?NotAnAttribute=1")
		if en := fmt.Sprintf("%+v", entriesOf(f.f.tenantLog("lab1"), a.header.Get(api.RequestIDHeader))); !strings.Contains(en, "NotAnAttribute") {
			t.Errorf("%s: a plain name is left out of the entry: %s", who, en)
		}
	}
}
