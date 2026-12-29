// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/servecmd"
	"github.com/amrshadid/nopacs/internal/server"
)

// otherStudyUID is the Study Instance UID of MR_small.dcm, the study no link
// of these tests opens.
const otherStudyUID = "1.3.6.1.4.1.5962.1.2.4.20040826185059.5457"

// studyLinkSite is a real server process whose tenant holds two studies,
// stored over the network: the CT study a link opens, and another.
type studyLinkSite struct {
	*stowSite
}

// madeStudyLink is CreateStudyLink's answer, as Connect's JSON gives it.
type madeStudyLink struct {
	Link struct {
		ID       string `json:"id"`
		Study    string `json:"study"`
		StudyUID string `json:"studyUid"`
	} `json:"link"`
	Token      string `json:"token"`
	LinkPath   string `json:"linkPath"`
	TenantPath string `json:"tenantPath"`
}

// newStudyLinkSite starts the server and archives the two studies.
func newStudyLinkSite(t *testing.T) *studyLinkSite {
	t.Helper()
	s := &studyLinkSite{newSTOWSite(t, 1<<20)}
	parts := []stowPart{{file: "MR_small.dcm"}}
	for _, f := range ctStudy {
		parts = append(parts, stowPart{file: f})
	}
	if status, body := s.store(s.key, "studies", parts...); status != http.StatusOK {
		t.Fatalf("storing the two studies: %d %s", status, body)
	}
	if n := s.waitArchived(); n != len(parts) {
		t.Fatalf("%d instances archived, want %d", n, len(parts))
	}
	s.switchLinks("true")
	return s
}

// switchLinks sets study-link.enabled on the site's tenant, which is off
// until a person turns it on.
func (s *studyLinkSite) switchLinks(value string) {
	s.t.Helper()
	post(s.t, s.hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"study-link.enabled","scope":{"tenant":"`+s.tenant+`"},"value":"`+value+`"}}`)
}

// neverBlock raises the failed calls an address may make, for a test that
// makes hundreds of them from one.
func (s *studyLinkSite) neverBlock() {
	s.t.Helper()
	post(s.t, s.hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"access.failure-limit","scope":{"installation":{}},"value":"10000"}}`)
}

// asKey calls an API method over the network with the site's key and returns
// the status and the body.
func (s *studyLinkSite) asKey(procedure, body string) (int, []byte) {
	s.t.Helper()
	a := s.send(http.MethodPost, procedure, body, http.Header{"Authorization": {"Bearer " + s.key}, "Content-Type": {"application/json"}})
	return a.status, a.body
}

// link makes a link to the CT study with the site's key; more are further
// fields of the request, each ending with a comma.
func (s *studyLinkSite) link(more string) madeStudyLink {
	s.t.Helper()
	status, b := s.asKey("/nopacs.v1.StudyLinkService/CreateStudyLink", `{`+more+`"tenant":"`+s.tenant+`","studyUid":"`+ctStudyUID+`"}`)
	var made madeStudyLink
	if err := json.Unmarshal(b, &made); status != http.StatusOK || err != nil || !api.StudyLinkShaped(made.Token) {
		s.t.Fatalf("CreateStudyLink: %d %s", status, b)
	}
	return made
}

// siteAnswer is what one request to the site was answered.
type siteAnswer struct {
	status int
	header http.Header
	body   []byte
}

// send makes one request over the network and reads its answer whole.
func (s *studyLinkSite) send(method, path, body string, headers http.Header) siteAnswer {
	s.t.Helper()
	req, err := http.NewRequestWithContext(s.t.Context(), method, "http://"+s.listen+path, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	for k, v := range headers {
		req.Header[k] = v
	}
	c := &http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		s.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		s.t.Fatalf("%s %s: %v", method, path, err)
	}
	return siteAnswer{res.StatusCode, res.Header, b}
}

// bearer is the header a link's holder sends, or a key's.
func bearer(token string) http.Header { return http.Header{"Authorization": {"Bearer " + token}} }

// told is everything an answer tells but what differs between any two: its
// request id and its date.
func (a siteAnswer) told() string {
	h := a.header.Clone()
	id := h.Get(server.RequestIDHeader)
	h.Del(server.RequestIDHeader)
	h.Del("Date")
	text := fmt.Sprintf("%d %v %s", a.status, h, a.body)
	if id != "" {
		text = strings.ReplaceAll(text, id, "<id>")
	}
	return text
}

// unauthenticated reports whether the answer is the refusal of a bad key: 401,
// or for a method that streams the error that is the stream's only message.
func (a siteAnswer) unauthenticated() bool {
	return a.status == http.StatusUnauthorized ||
		a.status == http.StatusOK && strings.HasPrefix(a.header.Get("Content-Type"), "application/connect+") &&
			len(a.body) > 5 && a.body[0] == 2 && bytes.HasPrefix(a.body[5:], []byte(`{"error":{"code":"unauthenticated"`))
}

// routeWildcard is a wildcard of a route's pattern.
var routeWildcard = regexp.MustCompile(`\{[a-z]+(\.\.\.)?\}`)

// TestStudyLinkOpensNothingButDICOMwebReads guards what a study link's token is
// good for, on a real server: every route the server registers and every
// method of the API, read from the server and the contract so one added
// later is walked too, refuses the token as a bearer token but the reads of
// its tenant's DICOMweb and URI service; every one refuses it as a download link's
// parameter, and the root whose path holds it takes no store. The site's key
// in its place shows the walk reaches what it calls.
func TestStudyLinkOpensNothingButDICOMwebReads(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process and stores two studies over the network; left out under -short")
	}
	empty := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", empty); err != nil {
		t.Fatal(err)
	}
	routes, err := servecmd.ServedRoutes(t.Context(), empty)
	if err != nil {
		t.Fatal(err)
	}
	s := newStudyLinkSite(t)
	made := s.link("")
	s.neverBlock()

	inputs := map[string]protoreflect.MethodDescriptor{}
	protoregistry.GlobalFiles.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		for i := range fd.Services().Len() {
			sd := fd.Services().Get(i)
			for j := range sd.Methods().Len() {
				inputs["/"+string(sd.FullName())+"/"+string(sd.Methods().Get(j).Name())] = sd.Methods().Get(j)
			}
		}
		return true
	})
	if len(routes) < 100 {
		t.Fatalf("the server registers %d routes", len(routes))
	}
	values := map[string]string{"tenant": s.tenant, "token": made.Token, "patient": "p", "study": "s", "series": "t", "instance": "1.2.3", "part": "1", "rest": "studies"}
	open, refused := []string{}, 0
	for _, route := range routes {
		method, path, plain := strings.Cut(route, " ")
		if !plain {
			method, path = http.MethodPost, route
		}
		if path == server.HealthCheckProcedure || path == server.HealthWatchProcedure {
			// The health service answers whoever asks, with or without a key.
			continue
		}
		path = routeWildcard.ReplaceAllStringFunc(path, func(w string) string { return values[strings.Trim(w, "{}.")] })
		body, headers := "", bearer(made.Token)
		if md, rpc := inputs[path]; rpc {
			body = "{}"
			if f := md.Input().Fields().ByName("tenant"); f != nil && f.Kind() == protoreflect.StringKind {
				body = `{"tenant":"` + s.tenant + `"}`
			}
			headers.Set("Content-Type", "application/json")
			if md.IsStreamingServer() {
				headers.Set("Content-Type", "application/connect+json")
			}
		}
		if strings.HasSuffix(path, "/") {
			path += "probe"
		}
		a := s.send(method, path, body, headers)
		switch {
		case a.unauthenticated():
			refused++
		case a.status == http.StatusOK || route == api.WADOURIPattern && a.status == http.StatusBadRequest:
			// The URI service takes the token and then refuses a request
			// that names no instance.
			open = append(open, route)
		default:
			t.Errorf("%s with a link's token: %d %q, want 401", route, a.status, a.body)
		}
		// As a download link's parameter the token opens nothing, not even
		// what it opens in its place.
		if route == api.StudyLinkPattern || route == api.StudyLinkWADOURIPattern {
			continue
		}
		headers.Del("Authorization")
		if a := s.send(method, path+"?link="+made.Token, body, headers); !a.unauthenticated() {
			t.Errorf("%s with a link's token as a parameter: %d %q, want 401", route, a.status, a.body)
		}
	}
	// The one whose path holds the token refuses a header beside it.
	slices.Sort(open)
	if want := []string{api.DICOMwebPattern, api.WADOURIPattern}; !slices.Equal(open, want) || refused < 200 {
		t.Errorf("a link's token opens %v and is refused by %d routes, want only %q open", open, refused, want)
	}
	if a := s.send(http.MethodGet, made.LinkPath+"/studies", "", nil); a.status != http.StatusOK || !bytes.Contains(a.body, []byte(ctStudyUID)) {
		t.Errorf("the link's own root: %d %s", a.status, a.body)
	}

	// A store, in both forms, with a part a key stores.
	file := testdata(t, "CT_small.dcm")
	var part bytes.Buffer
	fmt.Fprintf(&part, "--b\r\nContent-Type: application/dicom\r\n\r\n%s\r\n--b--\r\n", file)
	store := http.Header{"Content-Type": {`multipart/related; type="application/dicom"; boundary=b`}}
	for _, under := range []string{"/studies", "/studies/" + ctStudyUID} {
		h := store.Clone()
		h.Set("Authorization", "Bearer "+made.Token)
		if a := s.send(http.MethodPost, made.TenantPath+under, part.String(), h); a.status != http.StatusUnauthorized {
			t.Errorf("a store with the token in a header: %d %s", a.status, a.body)
		}
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
			if a := s.send(method, made.LinkPath+under, part.String(), store); a.status < 400 || a.status >= 500 {
				t.Errorf("%s under the link's own root: %d %s", method, a.status, a.body)
			}
		}
	}
	if status, b := s.asKey("/nopacs.v1.CatalogService/ListStudies", `{"tenant":"`+s.tenant+`"}`); status != http.StatusOK || bytes.Count(b, []byte(`"studyInstanceUid"`)) != 2 || !bytes.Contains(b, []byte(`"instanceCount":"7"`)) {
		t.Errorf("the tenant's studies after the refused stores: %d %s", status, b)
	}
}

// TestStudyLinkOnTheWire guards a study link's answers as a real server sends
// them: a forged and a revoked one, in both forms and on any path, are told
// one and the same thing; a page of another origin is
// answered, and its preflight, only when the origin is listed; no URL holding
// a token is cached or sent to another site; and the token is in none of the
// places a server writes: its log, the audit logs, the metrics, the event
// feed, an error.
func TestStudyLinkOnTheWire(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process and stores two studies over the network; left out under -short")
	}
	s := newStudyLinkSite(t)
	s.neverBlock()
	const origin = "https://viewer.example.org"
	live, revoked := s.link(""), s.link("")
	if status, b := s.asKey("/nopacs.v1.StudyLinkService/RevokeStudyLink", `{"tenant":"`+s.tenant+`","id":"`+revoked.Link.ID+`"}`); status != http.StatusOK {
		t.Fatalf("revoke: %d %s", status, b)
	}

	// Origins: closed until listed, then both forms.
	ask := func(made madeStudyLink, i int, method, rest string, h http.Header) siteAnswer {
		if h == nil {
			h = http.Header{}
		}
		if i == 1 {
			return s.send(method, made.LinkPath+rest, "", h)
		}
		if method != http.MethodOptions {
			h.Set("Authorization", "Bearer "+made.Token)
		}
		return s.send(method, made.TenantPath+rest, "", h)
	}
	preflight := func() http.Header {
		return http.Header{"Origin": {origin}, "Access-Control-Request-Method": {"GET"}, "Access-Control-Request-Headers": {"authorization"}}
	}
	for i := range 2 {
		if a := ask(live, i, http.MethodGet, "/studies", http.Header{"Origin": {origin}}); a.header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("form %d: an origin not listed is allowed: %v", i, a.header)
		}
		if a := ask(live, i, http.MethodOptions, "/studies", preflight()); a.header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("form %d: a preflight of an origin not listed: %d %v", i, a.status, a.header)
		}
	}
	post(t, s.hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"api.cors-origins","scope":{"installation":{}},"value":`+quoted(origin)+`}}`)
	for i := range 2 {
		waitWithin(t, "the origin to be allowed", 30*time.Second, func() bool {
			return ask(live, i, http.MethodGet, "/studies", http.Header{"Origin": {origin}}).header.Get("Access-Control-Allow-Origin") == origin
		})
		a := ask(live, i, http.MethodOptions, "/studies/"+ctStudyUID+"/metadata", preflight())
		if a.status != http.StatusNoContent && a.status != http.StatusOK || a.header.Get("Access-Control-Allow-Origin") != origin ||
			!strings.Contains(strings.ToLower(a.header.Get("Access-Control-Allow-Headers")), "authorization") {
			t.Errorf("form %d: a preflight of a listed origin: %d %v", i, a.status, a.header)
		}
		if a := ask(live, i, http.MethodGet, "/studies", http.Header{"Origin": {origin}}); a.header.Get("Cache-Control") != "private, no-store" || a.header.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("form %d: an answer may be cached or its URL told: %v", i, a.header)
		}
	}

	// One study, and the other as one not held.
	for i := range 2 {
		list := ask(live, i, http.MethodGet, "/studies", nil)
		if list.status != http.StatusOK || !bytes.Contains(list.body, []byte(ctStudyUID)) || bytes.Contains(list.body, []byte(otherStudyUID)) {
			t.Errorf("form %d: the list is %d %s", i, list.status, list.body)
		}
		for _, rest := range []string{"/studies/%s", "/studies/%s/metadata", "/studies/%s/series", "/studies/%s/instances", "/studies?StudyInstanceUID=%s", "/instances?StudyInstanceUID=%s"} {
			there, not := ask(live, i, http.MethodGet, fmt.Sprintf(rest, otherStudyUID), nil), ask(live, i, http.MethodGet, fmt.Sprintf(rest, "2.25.7"), nil)
			if there.told() != not.told() {
				t.Errorf("form %d: %s of another study is told apart:\n%s\n%s", i, rest, there.told(), not.told())
			}
		}
	}

	// Paths the server answers itself, a token in each.
	odd := []string{
		live.LinkPath, live.LinkPath + "/", live.LinkPath + "/studies/", live.LinkPath + "//studies", live.LinkPath + "/../x", live.LinkPath + "/%2e%2e/x", live.LinkPath + "/studies?link=" + live.Token,
		"/study-links/" + s.tenant + "/" + live.Token, "/study-links/nothere/" + live.Token + "/dicom-web/studies", "/study-links/" + s.tenant + "/" + live.Token + "x/dicom-web/studies",
		"/study-links/" + s.tenant + "/" + live.Token + "/other/studies", "/nothing/" + live.Token, "/packages/" + s.tenant + "/" + live.Token + "/1",
		live.LinkPath + "/studies?" + live.Token + "=1", live.LinkPath + "/studies?StudyInstanceUID=" + live.Token, live.LinkPath + "/studies/" + live.Token,
	}
	for _, path := range odd {
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodOptions} {
			a := s.send(method, path, "", nil)
			if a.status >= 500 {
				t.Errorf("%s of an odd path: %d %s", method, a.status, a.body)
			}
			if strings.Contains(a.told(), live.Token) && a.status != http.StatusOK {
				t.Errorf("%s of an odd path: an error holds the token: %s", method, a.told())
			}
		}
	}

	// Forged and revoked: one answer (an expired one is held to it where a
	// test moves the clock).
	tok := "nopacslink_" + strings.Repeat("A", 43)
	forged := madeStudyLink{Token: tok, LinkPath: "/study-links/" + s.tenant + "/" + tok + "/dicom-web", TenantPath: live.TenantPath}
	for i := range 2 {
		for _, rest := range []string{"/studies", "/studies/" + ctStudyUID, "/studies/" + otherStudyUID + "/metadata"} {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				want := ask(forged, i, method, rest, nil)
				if want.status != http.StatusUnauthorized {
					t.Fatalf("form %d: a forged link: %d", i, want.status)
				}
				if got := ask(revoked, i, method, rest, nil); got.told() != want.told() {
					t.Errorf("form %d, %s %s: a revoked link is told apart from a forged one:\n%s\n%s", i, method, rest, got.told(), want.told())
				}
			}
		}
	}

	// Every place a request is told in, searched for the tokens.
	feed := strings.Join(s.events("studyLinkMade", "studyLinkRevoked"), "\n")
	for _, want := range []string{"studyLinkMade", "studyLinkRevoked"} {
		if !strings.Contains(feed, want) {
			t.Errorf("the feed has no %s", want)
		}
	}
	places := map[string]string{"the event feed": feed, "the metrics": string(s.metrics())}
	// A read and a refusal are written to an audit log in batches, after the
	// answer: each log is read until it names the link's requests.
	for name, at := range map[string]struct{ scope, want string }{"the installation's audit": {`{"installation":{}}`, revoked.Link.ID}, "the tenant's audit": {`{"tenant":"` + s.tenant + `"}`, live.Link.ID}} {
		waitWithin(t, name+" to name the link's requests", 30*time.Second, func() bool {
			places[name] = string(post(t, s.hc, "/nopacs.v1.AuditService/ListAuditEntries", `{"scope":`+at.scope+`,"pageSize":1000}`))
			return strings.Contains(places[name], at.want)
		})
	}
	if places["the log"] = s.child.logText(); !strings.Contains(places["the log"], api.StudyLinkPattern) {
		t.Error("the log does not name the links' requests; the search of it proved nothing")
	}
	for name, text := range places {
		if len(text) < 100 {
			t.Errorf("%s says %q: the search of it proved nothing", name, text)
		}
		for _, made := range []madeStudyLink{live, revoked, forged} {
			if i := strings.Index(text, strings.TrimPrefix(made.Token, "nopacslink_")); i >= 0 {
				t.Errorf("%s holds a link's token: %s", name, text[max(0, i-400):min(len(text), i+200)])
			}
		}
	}
}

// metrics reads the server's metrics as the local operator.
func (s *studyLinkSite) metrics() []byte {
	s.t.Helper()
	req, _ := http.NewRequestWithContext(s.t.Context(), http.MethodGet, "http://local/metrics", nil)
	res, err := s.hc.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	return b
}

// TestStudyLinkFromABlockedAddress guards a viewer behind an address others
// share: once refused tokens block the address, a good link still opens its
// study in both forms, as a good key does, while a forged one is refused
// still and what is no token is refused by the block itself.
func TestStudyLinkFromABlockedAddress(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process and stores two studies over the network; left out under -short")
	}
	s := newStudyLinkSite(t)
	made := s.link("")
	blocked := func() bool {
		return strings.Contains(string(post(t, s.hc, "/nopacs.v1.AuditService/ListAuditEntries", `{"scope":{"installation":{}},"pageSize":1000}`)), access.RuleReason(access.RuleAddressBlocked))
	}
	// An address is blocked at twice access.failure-limit, 10 by default.
	n := 0
	for ; n < 40 && !blocked(); n++ {
		tok := fmt.Sprintf("nopacslink_%043d", n)
		path := "/study-links/" + s.tenant + "/" + tok + "/dicom-web/studies"
		if n%2 == 0 {
			if a := s.send(http.MethodGet, path, "", nil); a.status != http.StatusUnauthorized {
				t.Fatalf("a forged link in the path: %d", a.status)
			}
		} else if a := s.send(http.MethodGet, made.TenantPath+"/studies", "", bearer(tok)); a.status != http.StatusUnauthorized {
			t.Fatalf("a forged link in a header: %d", a.status)
		}
	}
	if !blocked() {
		t.Fatalf("%d forged links did not block the address", n)
	}
	for i, a := range []siteAnswer{s.send(http.MethodGet, made.TenantPath+"/studies", "", bearer(made.Token)), s.send(http.MethodGet, made.LinkPath+"/studies", "", nil)} {
		if a.status != http.StatusOK || !bytes.Contains(a.body, []byte(ctStudyUID)) {
			t.Errorf("form %d: a good link from a blocked address: %d %s", i, a.status, a.body)
		}
	}
	if a := s.send(http.MethodGet, "/study-links/"+s.tenant+"/nopacslink_"+strings.Repeat("B", 43)+"/dicom-web/studies", "", nil); a.status != http.StatusUnauthorized {
		t.Errorf("a forged link from a blocked address: %d", a.status)
	}
}
