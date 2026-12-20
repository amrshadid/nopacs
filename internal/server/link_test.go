// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/access"
)

// linkServer is a server with two pattern routes: the download, which takes
// links, and another under the same tenant, which does not.
func linkServer(t *testing.T) *Server {
	t.Helper()
	s := &Server{mux: newRouteMux(), plain: map[string]string{}, procs: map[string]http.Handler{}, patternHeads: map[string]bool{}}
	need := func(*http.Request) (access.Requirement, access.Request) {
		return access.Requirement{}, access.Request{}
	}
	none := func(context.Context, http.ResponseWriter, *http.Request) error { return nil }
	for _, r := range []PatternRoute{
		{Pattern: "GET /tenants/{tenant}/instances/{patient}/{study}/{series}/{instance}", Need: need, Handler: none, Links: true},
		{Pattern: "GET /tenants/{tenant}/export", Need: need, Handler: none},
	} {
		if err := s.handlePattern(r); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// TestCredentialOfReadsALinkOneWay guards how the front step reads a
// download link: only on a route that takes links, only from a parameter
// whose key is "link" as sent, once, and never beside an Authorization
// header; a key that decodes to "link" is a malformed key, so no form of
// the query names a link the handler would read otherwise.
func TestCredentialOfReadsALinkOneWay(t *testing.T) {
	s := linkServer(t)
	const dl = "/tenants/lab/instances/s/e/c/1.2.3"
	for _, c := range []struct {
		name, target, auth, want string
	}{
		{"link", dl + "?link=TOKEN", "", "access.Credential(link)"},
		{"link beside a window", dl + "?offset=0&length=4&link=TOKEN", "", "access.Credential(link)"},
		{"no query", dl, "", "access.Credential(none)"},
		{"another key that holds link", dl + "?xlink=TOKEN", "", "access.Credential(none)"},
		{"a key", dl, "Bearer nopacs_a_b", "access.Credential(key)"},
		{"link and a key", dl + "?link=TOKEN", "Bearer nopacs_a_b", "access.Credential(key)"},
		{"link twice", dl + "?link=A&link=B", "", "access.Credential(key)"},
		{"an encoded key", dl + "?%6Cink=TOKEN", "", "access.Credential(key)"},
		{"an encoded key beside the link", dl + "?link=A&%6cink=B", "", "access.Credential(key)"},
		{"a route that takes no link", "/tenants/lab/export?link=TOKEN", "", "access.Credential(none)"},
	} {
		r := httptest.NewRequest(http.MethodGet, c.target, nil)
		if c.auth != "" {
			r.Header.Set("Authorization", c.auth)
		}
		got := s.credentialOf(r, localPeer{}, false).String()
		if got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	// The malformed cases carry the fixed malformed key, never the token.
	r := httptest.NewRequest(http.MethodGet, dl+"?link=SECRETTOKEN&link=B", nil)
	if got := s.credentialOf(r, localPeer{}, false); strings.Contains(got.String(), "SECRET") {
		t.Errorf("a malformed link prints %s", got)
	}
}

// TestLoggedPathNeverHoldsAPackageToken guards the path a log line of the
// envelope (a preflight, a panic, an answer given before the request path)
// names for a route whose path carries a secret: its first segment alone,
// never the token, the tenant or the part.
func TestLoggedPathNeverHoldsAPackageToken(t *testing.T) {
	s := &Server{mux: newRouteMux(), plain: map[string]string{}, procs: map[string]http.Handler{}, patternHeads: map[string]bool{}}
	need := func(*http.Request) (access.Requirement, access.Request) {
		return access.Requirement{}, access.Request{}
	}
	err := s.handlePattern(PatternRoute{Pattern: "GET /packages/{tenant}/{token}/{part}", Need: need,
		Handler: func(context.Context, http.ResponseWriter, *http.Request) error { return nil },
		Token: func(context.Context, *http.Request) (access.Credential, bool, error) {
			return access.Credential{}, false, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/packages/lab/SECRETTOKENSECRETTOKEN/1", nil)
	if got := s.loggedPath(r); got != "/packages/..." || strings.Contains(got, "SECRET") {
		t.Errorf("the logged path is %q", got)
	}
	// A route that takes a token may not also take a link in the query.
	if err := s.handlePattern(PatternRoute{Pattern: "GET /other/{tenant}/{token}", Need: need, Links: true,
		Handler: func(context.Context, http.ResponseWriter, *http.Request) error { return nil },
		Token: func(context.Context, *http.Request) (access.Credential, bool, error) {
			return access.Credential{}, false, nil
		}}); err == nil {
		t.Error("a route with both a token and links was taken")
	}
}

// TestAMistypedRootLeavesNoTokenInALog guards a credential in a path no route
// serves, as a viewer sends it when the root it was given is mistyped: the
// path has the shape of a method's name, and neither the audit entry's
// method nor the log's path may keep it.
func TestAMistypedRootLeavesNoTokenInALog(t *testing.T) {
	s := linkServer(t)
	for _, secret := range []string{"nopacslink_SECRETabc", "nopacs_id_SECRETabc", "NOPACSLINK_SECRETabc", "nopacspkg_SECRETabc", "%6eopacslink_SECRETabc", "%256eopacslink_SECRETabc",
		"%25256eopacspkg_SECRETabc", strings.Repeat("SECRET-", 7)[:43]} {
		for _, path := range []string{"/nothing/" + secret, "/a.b/" + secret, "/" + secret + "/studies", "/package/lab/" + secret, "/a/b/" + secret + "/dicom-web/studies"} {
			r := httptest.NewRequest(http.MethodGet, path, nil)
			name, metric := s.nameOf(r)
			if name != unnamedMethod || metric != unknownMetric {
				t.Errorf("%s is named %q and counted as %q", path, name, metric)
			}
			if got := s.loggedPath(r); got != "/..." {
				t.Errorf("%s is logged as %q", path, got)
			}
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/nopacs.v1.NoSuchService/Method", nil)
	if name, _ := s.nameOf(r); name != "/nopacs.v1.NoSuchService/Method" {
		t.Errorf("a method nothing serves is named %q", name)
	}
}
