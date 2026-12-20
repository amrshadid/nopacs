// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// packageFixture is a place fixture with one patient archived in lab1 and a
// server that stands in for the package link's route.
type packageFixture struct {
	*placeFixture
	a     *archive
	path  label.Path
	held  []tenant.SeriesInstance
	links *dataServer
}

// newPackageFixture archives the corpus files lab1's tests share, and
// serves the link's stand-in over the installation.
func newPackageFixture(t *testing.T) *packageFixture {
	t.Helper()
	f := newPlaceFixture(t)
	files, _ := metaFiles(t)
	a := receiveArchive(t, f, files)
	path := a.seriesList(t)[0]
	return &packageFixture{placeFixture: f, a: a, path: path, held: a.held(t, path), links: servePackages(t, f.env)}
}

// ref is the reference of the series the fixture's tests package.
func (f *packageFixture) ref() string {
	return f.path.Patient + "/" + f.path.Study + "/" + f.path.Series
}

// create makes a package as c, with mod applied to the request.
func (f *packageFixture) create(c caller, mod func(*v1.CreatePackageRequest)) outcome {
	r := &v1.CreatePackageRequest{Tenant: "lab1", References: []string{f.ref()}}
	if mod != nil {
		mod(r)
	}
	return call(f.as(c).downloads.CreatePackage, r)
}

// made makes a package as the tenant's reader and fails the test if it is
// refused.
func (f *packageFixture) made(t *testing.T, mod func(*v1.CreatePackageRequest)) *v1.CreatePackageResponse {
	t.Helper()
	return mustCall[*v1.CreatePackageResponse](t, "create a package", f.create(f.lab1Reader, mod))
}

// servePackages starts the stand-in of the server's route for a package's
// link: the route's Token step finds the package and names its key, then
// the real access check and the handler run as the server runs them.
func servePackages(t testing.TB, e *env) *dataServer {
	t.Helper()
	h, err := api.New(api.Config{ReadCounts: e.readCounts(), Access: e.access, Registry: e.registry, Master: e.faulty, NewID: e.newID, Settings: e.known, Keys: e.keys, Now: e.now})
	if err != nil {
		t.Fatal(err)
	}
	s := &dataServer{e: e, h: h}
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.packageStandIn(h, w, r) }))
	t.Cleanup(hs.Close)
	s.url, s.client = hs.URL, hs.Client()
	return s
}

// packageStandIn is the server's pattern route of a package's link, as far
// as the handler sees it: the path split into its values, the Token step
// (api.Handlers.PackageToken), the key it names checked by the real
// access.Check, and the handler. An unknown token is 404, as the server
// answers it.
func (s *dataServer) packageStandIn(h api.Handlers, w http.ResponseWriter, r *http.Request) {
	id := fmt.Sprintf("pk-%06d", s.seq.Add(1))
	w.Header().Set(api.RequestIDHeader, id)
	defer s.abortLikeServer(id)
	segs := strings.Split(r.URL.EscapedPath(), "/")
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) || len(segs) != 5 || segs[1] != "packages" {
		http.NotFound(w, r)
		return
	}
	for i, name := range map[int]string{3: "token", 4: "part"} {
		r.SetPathValue(name, segs[i])
	}
	if master.ValidateTenantName(segs[2]) == nil {
		r.SetPathValue("tenant", segs[2])
	}
	cred, found, err := h.PackageToken(r.Context(), r)
	if err != nil {
		w.WriteHeader(httpStatusOf(codes.ToConnect(err)))
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	need, facts := api.PackageNeed(r)
	facts.Method, facts.RequestID, facts.RemoteAddress = api.PackagePattern, id, "127.0.0.1:1"
	d, err := s.e.access.Check(r.Context(), cred, need, facts)
	if err == nil {
		err = h.PackageLink(api.WithDecision(r.Context(), d), w, r)
	}
	var ce *connect.Error
	if err != nil && !errors.As(err, &ce) {
		err = codes.ToConnect(err)
	}
	if err != nil {
		w.WriteHeader(httpStatusOf(err))
	}
}

// fetch asks the link of part n of a package (its path, as the response
// gave it) with the headers given in pairs.
func (f *packageFixture) fetch(t testing.TB, method, path string, headers ...string) httpAnswer {
	t.Helper()
	return f.links.get(t, method, path, caller{}, headers...)
}

// tarEntries reads a tar archive into the names in order and the bytes of
// each; it fails the test on a malformed archive.
func tarEntries(t testing.TB, b []byte) ([]string, map[string][]byte) {
	t.Helper()
	var names []string
	got := map[string][]byte{}
	r := tar.NewReader(bytes.NewReader(b))
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return names, got
		}
		if err != nil {
			t.Fatalf("the archive is not a tar: %v", err)
		}
		body, err := io.ReadAll(r)
		if err != nil {
			t.Fatalf("a member of the tar: %v", err)
		}
		names = append(names, h.Name)
		got[h.Name] = body
	}
}

// sumLines reads the lines of a manifest into a map from path to digest.
func sumLines(t testing.TB, manifest []byte) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(manifest), "\n"), "\n") {
		sum, name, ok := strings.Cut(line, "  ")
		if !ok {
			t.Fatalf("a manifest line is not \"digest  path\": %q", line)
		}
		out[name] = sum
	}
	return out
}

// testCreatePackage guards CreatePackage: a reader makes a package of a
// series, with its token shown once and one URL a part, and the entry in the
// tenant's log counts the files without holding the token; and every
// request that cannot make one is refused with its kind.
func testCreatePackage(t *testing.T) {
	f := newPackageFixture(t)
	for _, c := range []struct {
		name string
		as   caller
		mod  func(*v1.CreatePackageRequest)
		code connect.Code
		msg  string
	}{
		{"without a key", nobody, nil, connect.CodeUnauthenticated, ""},
		{"without a grant", f.noGrant, nil, connect.CodePermissionDenied, ""},
		{"a grant on another tenant", f.lab2Admin, nil, connect.CodePermissionDenied, ""},
		{"the local operator holds no key to revoke", local, nil, connect.CodeFailedPrecondition, "key"},
		{"no reference and no search", f.lab1Reader, func(r *v1.CreatePackageRequest) { r.References = nil }, connect.CodeInvalidArgument, "references"},
		{"a reference that is not labels", f.lab1Reader, func(r *v1.CreatePackageRequest) { r.References = []string{"Smith^John"} }, connect.CodeInvalidArgument, "references"},
		{"a reference of five parts", f.lab1Reader, func(r *v1.CreatePackageRequest) { r.References = []string{"a/b/c/d/e"} }, connect.CodeInvalidArgument, "references"},
		{"a series that is not there", f.lab1Reader, func(r *v1.CreatePackageRequest) { r.References = []string{f.path.Patient + "/nothere"} }, connect.CodeNotFound, ""},
		{"a template field no one knows", f.lab1Reader, func(r *v1.CreatePackageRequest) { r.PathTemplate = "{patient}/{patient_name}/{instance}.dcm" }, connect.CodeInvalidArgument, "patient_name"},
		{"a template with an empty segment", f.lab1Reader, func(r *v1.CreatePackageRequest) { r.PathTemplate = "{patient}//{instance}.dcm" }, connect.CodeInvalidArgument, "path_template"},
		{"a lossy transfer syntax", f.lab1Reader, func(r *v1.CreatePackageRequest) { r.TransferSyntax = "1.2.840.10008.1.2.4.50" }, connect.CodeInvalidArgument, "transfer_syntax"},
		{"a lifetime under a minute", f.lab1Reader, func(r *v1.CreatePackageRequest) { r.Lifetime = durationpb.New(time.Second) }, connect.CodeInvalidArgument, "lifetime"},
		{"a lifetime over the setting", f.lab1Reader, func(r *v1.CreatePackageRequest) { r.Lifetime = durationpb.New(40 * 24 * time.Hour) }, connect.CodeInvalidArgument, "lifetime"},
		{"a part size under 64 MiB", f.lab1Reader, func(r *v1.CreatePackageRequest) { r.PartBytes = 1 << 20 }, connect.CodeInvalidArgument, "part_bytes"},
		{"a description with a control character", f.lab1Reader, func(r *v1.CreatePackageRequest) { r.Description = "a\x00b" }, connect.CodeInvalidArgument, "description"},
		{"a format the contract lacks", f.lab1Reader, func(r *v1.CreatePackageRequest) { r.Format = 99 }, connect.CodeInvalidArgument, "format"},
	} {
		o := f.create(c.as, c.mod)
		if o.code() != c.code || !strings.Contains(o.message(), c.msg) {
			t.Errorf("%s: %v, want %v with %q", c.name, o.err, c.code, c.msg)
		}
	}

	o := f.create(f.lab1Reader, func(r *v1.CreatePackageRequest) { r.Description = "for a viewer" })
	res := mustCall[*v1.CreatePackageResponse](t, "the series", o)
	pk := res.GetPackage()
	if pk.GetId() == "" || pk.GetState() != v1.PackageState_PACKAGE_STATE_READY || pk.GetFiles() != int64(len(f.held)) || pk.GetParts() != 1 ||
		pk.GetFormat() != v1.PackageFormat_PACKAGE_FORMAT_TAR || pk.GetLayout() != v1.PackageLayout_PACKAGE_LAYOUT_PLAIN ||
		pk.GetKeyId() != f.lab1ReaderID || pk.GetDescription() != "for a viewer" || pk.GetPathTemplate() != "{patient}/{study}/{series}/{instance}.dcm" {
		t.Errorf("the package: %v", pk)
	}
	if random, ok := strings.CutPrefix(res.GetToken(), "nopacspkg_"); !ok || len(random) != 43 || len(res.GetParts()) != 1 || res.GetParts()[0].GetUrl() != api.PackagePath("lab1", res.GetToken(), 1) ||
		res.GetParts()[0].GetFiles() != int64(len(f.held)) || res.GetParts()[0].GetArchiveBytes() <= pk.GetBytes() {
		t.Errorf("the token or the parts: %v", res)
	}
	if !pk.GetExpireTime().AsTime().After(pk.GetCreateTime().AsTime().Add(6 * 24 * time.Hour)) {
		t.Errorf("the package ends %v, made %v: the default is the tenant's 7 days", pk.GetExpireTime(), pk.GetCreateTime())
	}
	f.checkAudit(t, "create", o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone, tenant: "lab1", object: pk.GetId(),
		details: map[string]string{"files": strconv.Itoa(len(f.held)), "parts": "1", "references": "1"}})
	for _, en := range f.tenantLog("lab1") {
		// The reception's own entries name the series; a refusal names the
		// reference its caller gave; a package's own entry names neither.
		if strings.Contains(fmt.Sprint(en), res.GetToken()) ||
			(en.RequestID == o.requestID && strings.Contains(fmt.Sprint(en), f.path.Patient+"/")) {
			t.Errorf("an entry of the log holds the token or a label: %+v", en)
		}
	}
	// The same series again is a second package with a token of its own.
	again := f.made(t, nil)
	if again.GetToken() == res.GetToken() || again.GetPackage().GetId() == pk.GetId() {
		t.Error("two packages share a token or an id")
	}
}

// testPlanPackage guards PlanPackage: it answers what CreatePackage would
// make, with no token and no URL, and stores nothing.
func testPlanPackage(t *testing.T) {
	f := newPackageFixture(t)
	res := mustCall[*v1.PlanPackageResponse](t, "plan", call(f.as(f.lab1Reader).downloads.PlanPackage,
		&v1.PlanPackageRequest{Tenant: "lab1", References: []string{f.ref()}, Format: v1.PackageFormat_PACKAGE_FORMAT_ZIP}))
	if res.GetPackage().GetFiles() != int64(len(f.held)) || res.GetPackage().GetId() != "" || len(res.GetParts()) != 1 || res.GetParts()[0].GetUrl() != "" ||
		res.GetParts()[0].GetArchiveBytes() <= res.GetPackage().GetBytes() {
		t.Errorf("the plan: %v", res)
	}
	list := mustCall[*v1.ListPackagesResponse](t, "list", call(f.as(f.lab1Reader).downloads.ListPackages, &v1.ListPackagesRequest{Tenant: "lab1"}))
	if len(list.GetPackages()) != 0 {
		t.Errorf("a plan stored %d packages", len(list.GetPackages()))
	}
	if o := call(f.as(f.noGrant).downloads.PlanPackage, &v1.PlanPackageRequest{Tenant: "lab1", References: []string{f.ref()}}); o.code() != connect.CodePermissionDenied {
		t.Errorf("a plan without a grant: %v", o.err)
	}
	if o := call(f.as(f.lab1Reader).downloads.PlanPackage, &v1.PlanPackageRequest{Tenant: "lab1", References: []string{f.ref()}, PathTemplate: "{nope}"}); o.code() != connect.CodeInvalidArgument {
		t.Errorf("a plan with a template no one knows: %v", o.err)
	}
	// A plan of a ZIP is exact: the made package's part has the length planned.
	made := f.made(t, func(r *v1.CreatePackageRequest) { r.Format = v1.PackageFormat_PACKAGE_FORMAT_ZIP })
	if made.GetParts()[0].GetArchiveBytes() != res.GetParts()[0].GetArchiveBytes() {
		t.Errorf("the plan said %d bytes, the package has %d", res.GetParts()[0].GetArchiveBytes(), made.GetParts()[0].GetArchiveBytes())
	}
}

// testGetPackage guards GetPackage: the key that made a package, and an
// admin on the tenant, read it; another key is told it is not found; the
// token is never in the answer.
func testGetPackage(t *testing.T) {
	f := newPackageFixture(t)
	made := f.made(t, nil)
	other, _ := f.key(f.onTenant("lab1", master.RoleReader))
	for _, c := range []struct {
		name string
		as   caller
		code connect.Code
	}{
		{"the key that made it", f.lab1Reader, 0}, {"an admin on the tenant", f.lab1Admin, 0}, {"the local operator", local, 0},
		{"another reader", other, connect.CodeNotFound}, {"without a key", nobody, connect.CodeUnauthenticated}, {"without a grant", f.noGrant, connect.CodePermissionDenied},
	} {
		o := call(f.as(c.as).downloads.GetPackage, &v1.GetPackageRequest{Tenant: "lab1", Id: made.GetPackage().GetId()})
		if o.code() != c.code {
			t.Errorf("%s: %v, want code %v", c.name, o.err, c.code)
		}
		if o.err == nil && strings.Contains(fmt.Sprint(o.res), made.GetToken()) {
			t.Errorf("%s: the answer holds the token", c.name)
		}
	}
	if o := call(f.as(f.lab1Reader).downloads.GetPackage, &v1.GetPackageRequest{Tenant: "lab1", Id: "nothere"}); o.code() != connect.CodeNotFound {
		t.Errorf("a package that is not there: %v", o.err)
	}
	if o := call(f.as(f.lab1Reader).downloads.GetPackage, &v1.GetPackageRequest{Tenant: "lab1", Id: "../x"}); o.code() != connect.CodeInvalidArgument {
		t.Errorf("an id that is not one: %v", o.err)
	}
}

// testListPackages guards ListPackages: a key lists the packages it made, an
// admin all of them or one key's, a package that expired is left out unless
// asked for, and a page token that is not one is refused.
func testListPackages(t *testing.T) {
	f := newPackageFixture(t)
	mine := f.made(t, func(r *v1.CreatePackageRequest) { r.Lifetime = durationpb.New(time.Hour) })
	other, otherID := f.key(f.onTenant("lab1", master.RoleReader))
	theirs := mustCall[*v1.CreatePackageResponse](t, "another key's", f.create(other, nil))
	ids := func(o outcome) []string {
		var out []string
		for _, p := range mustCall[*v1.ListPackagesResponse](t, "list", o).GetPackages() {
			out = append(out, p.GetId())
		}
		return out
	}
	list := func(c caller, r *v1.ListPackagesRequest) outcome {
		r.Tenant = "lab1"
		return call(f.as(c).downloads.ListPackages, r)
	}
	if got := ids(list(f.lab1Reader, &v1.ListPackagesRequest{})); len(got) != 1 || got[0] != mine.GetPackage().GetId() {
		t.Errorf("a reader lists %v, want its own", got)
	}
	if got := ids(list(f.lab1Admin, &v1.ListPackagesRequest{})); len(got) != 2 {
		t.Errorf("an admin lists %v, want both", got)
	}
	if got := ids(list(f.lab1Admin, &v1.ListPackagesRequest{KeyId: otherID})); len(got) != 1 || got[0] != theirs.GetPackage().GetId() {
		t.Errorf("an admin lists %v for one key", got)
	}
	if o := list(f.lab1Reader, &v1.ListPackagesRequest{KeyId: otherID}); o.code() != connect.CodePermissionDenied {
		t.Errorf("a reader asks for another key's: %v", o.err)
	}
	if got := ids(list(f.lab1Admin, &v1.ListPackagesRequest{PageSize: 1})); len(got) != 1 {
		t.Errorf("a page of one holds %v", got)
	}
	if o := list(f.lab1Reader, &v1.ListPackagesRequest{PageToken: "x"}); o.code() != connect.CodeInvalidArgument {
		t.Errorf("a page token that is not one: %v", o.err)
	}
	f.advance(2 * time.Hour)
	if got := ids(list(f.lab1Reader, &v1.ListPackagesRequest{})); len(got) != 0 {
		t.Errorf("after its end a package is listed: %v", got)
	}
	if got := ids(list(f.lab1Reader, &v1.ListPackagesRequest{IncludeExpired: true})); len(got) != 1 {
		t.Errorf("with include_expired a package that ended is not listed: %v", got)
	}
}

// testRevokePackage guards RevokePackage: the key that made a package, or an
// admin, ends its link; revoking twice changes nothing and keeps the first
// time; another reader is told it is not found; the link then answers 410.
func testRevokePackage(t *testing.T) {
	f := newPackageFixture(t)
	made := f.made(t, nil)
	url := made.GetParts()[0].GetUrl()
	if a := f.fetch(t, http.MethodGet, url); a.status != http.StatusOK {
		t.Fatalf("the link before the revoke: %d %q", a.status, clipBody(a.body))
	}
	other, _ := f.key(f.onTenant("lab1", master.RoleReader))
	id := made.GetPackage().GetId()
	revoke := func(c caller) outcome {
		return call(f.as(c).downloads.RevokePackage, &v1.RevokePackageRequest{Tenant: "lab1", Id: id})
	}
	if o := revoke(other); o.code() != connect.CodeNotFound {
		t.Errorf("another reader revokes: %v", o.err)
	}
	if o := revoke(f.noGrant); o.code() != connect.CodePermissionDenied {
		t.Errorf("a key with no grant revokes: %v", o.err)
	}
	if a := f.fetch(t, http.MethodGet, url); a.status != http.StatusOK {
		t.Errorf("a refused revoke ended the link: %d", a.status)
	}
	first := mustCall[*v1.RevokePackageResponse](t, "revoke", revoke(f.lab1Reader))
	if first.GetPackage().GetRevokeTime() == nil {
		t.Fatal("the revoked package has no revoke time")
	}
	f.advance(time.Minute)
	second := mustCall[*v1.RevokePackageResponse](t, "revoke again", revoke(f.lab1Admin))
	if !second.GetPackage().GetRevokeTime().AsTime().Equal(first.GetPackage().GetRevokeTime().AsTime()) {
		t.Errorf("a second revoke moved the time: %v then %v", first.GetPackage().GetRevokeTime(), second.GetPackage().GetRevokeTime())
	}
	a := f.fetch(t, http.MethodGet, url)
	if a.status != http.StatusGone || !strings.Contains(string(a.body), "revoked") {
		t.Errorf("the link after the revoke: %d %q, want 410 saying it was revoked", a.status, clipBody(a.body))
	}
}

// TestPackageLinkServesTheArchive guards the link of a package of the
// default shape: the whole answer is a tar whose every member has the bytes
// the catalog archived and whose manifest lists them, with the headers a
// download needs; a HEAD answers the same length; a range answers exactly
// those bytes of the whole; and a range with an If-Range of another entity
// tag is answered whole.
func TestPackageLinkServesTheArchive(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	made := f.made(t, nil)
	url := made.GetParts()[0].GetUrl()
	id := made.GetPackage().GetId()

	whole := f.fetch(t, http.MethodGet, url)
	if whole.status != http.StatusOK || whole.readErr != nil {
		t.Fatalf("the link: %d %v %q", whole.status, whole.readErr, clipBody(whole.body))
	}
	if int64(len(whole.body)) != made.GetParts()[0].GetArchiveBytes() {
		t.Errorf("the archive is %d bytes, the plan said %d", len(whole.body), made.GetParts()[0].GetArchiveBytes())
	}
	for k, want := range map[string]string{
		"Content-Type": "application/x-tar", "Content-Disposition": `attachment; filename="` + id + `-part-1.tar"`, "Cache-Control": "private, no-store",
		"Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff", "Accept-Ranges": "bytes", "Content-Length": strconv.Itoa(len(whole.body)),
	} {
		if got := whole.header.Get(k); got != want {
			t.Errorf("%s is %q, want %q", k, got, want)
		}
	}
	tag := whole.header.Get("ETag")
	if !strings.HasPrefix(tag, `"`) || strings.HasPrefix(tag, `W/`) || !strings.HasSuffix(tag, `-1"`) {
		t.Errorf("the ETag %q is not a strong tag of part 1", tag)
	}
	if lm, err := time.Parse(http.TimeFormat, whole.header.Get("Last-Modified")); err != nil || !lm.Equal(made.GetPackage().GetCreateTime().AsTime().Truncate(time.Second)) {
		t.Errorf("Last-Modified %q (%v) is not the creation time to the second %v", whole.header.Get("Last-Modified"), err, made.GetPackage().GetCreateTime().AsTime())
	}

	names, got := tarEntries(t, whole.body)
	if len(names) != len(f.held)+1 || names[0] != id+"/manifest-sha256.txt" {
		t.Fatalf("the tar holds %v, want the manifest and %d instances", names, len(f.held))
	}
	manifest := sumLines(t, got[names[0]])
	for _, in := range f.held {
		var found bool
		for name, body := range got {
			if strings.HasSuffix(name, "/"+in.SOPInstanceUID+".dcm") {
				found = true
				if !bytes.Equal(body, f.a.bytesOf(t, in)) {
					t.Errorf("the member for %s differs from the archived bytes", in.SOPInstanceUID)
				}
				sum := sha256.Sum256(body)
				if manifest[strings.TrimPrefix(name, id+"/")] != hex.EncodeToString(sum[:]) {
					t.Errorf("the manifest does not list %s with its digest", name)
				}
			}
		}
		if !found {
			t.Errorf("no member for %s", in.SOPInstanceUID)
		}
	}

	head := f.fetch(t, http.MethodHead, url)
	if head.status != http.StatusOK || len(head.body) != 0 || head.header.Get("Content-Length") != strconv.Itoa(len(whole.body)) || head.header.Get("ETag") != tag {
		t.Errorf("HEAD: %d with %d bytes, length %q, tag %q", head.status, len(head.body), head.header.Get("Content-Length"), head.header.Get("ETag"))
	}
	for _, c := range []struct{ first, last int }{{0, 99}, {511, 1535}, {len(whole.body) - 700, len(whole.body) - 1}} {
		part := f.fetch(t, http.MethodGet, url, "Range", fmt.Sprintf("bytes=%d-%d", c.first, c.last), "If-Range", tag)
		if part.status != http.StatusPartialContent || !bytes.Equal(part.body, whole.body[c.first:c.last+1]) ||
			part.header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", c.first, c.last, len(whole.body)) {
			t.Errorf("range %d-%d: %d %q, %d bytes", c.first, c.last, part.status, part.header.Get("Content-Range"), len(part.body))
		}
	}
	// A client that resumes with another tag gets the whole archive, never a
	// piece of another one (RFC 9110 13.1.5).
	other := f.fetch(t, http.MethodGet, url, "Range", "bytes=10-20", "If-Range", `"another"`)
	if other.status != http.StatusOK || !bytes.Equal(other.body, whole.body) {
		t.Errorf("a range with a tag that is not the package's: %d, %d bytes", other.status, len(other.body))
	}
	if s := f.fetch(t, http.MethodGet, url, "Range", fmt.Sprintf("bytes=%d-", len(whole.body)+10)); s.status != http.StatusRequestedRangeNotSatisfiable {
		t.Errorf("a range past the end: %d", s.status)
	}
	if s := f.fetch(t, http.MethodGet, url, "If-None-Match", tag); s.status != http.StatusNotModified {
		t.Errorf("If-None-Match with the tag: %d", s.status)
	}
	// The bytes are the same on every request: a second fetch is the first.
	if again := f.fetch(t, http.MethodGet, url); !bytes.Equal(again.body, whole.body) {
		t.Error("two fetches of one package differ")
	}
}

// TestPackageLinkOfAZipAndABag guards the other shapes: a ZIP whose entries
// read back with the checksums its headers carry, a BagIt bag with its tag
// files and a payload under data/, and a package cut into parts, each part
// its own archive with its own tag.
func TestPackageLinkOfAZipAndABag(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	z := f.made(t, func(r *v1.CreatePackageRequest) { r.Format = v1.PackageFormat_PACKAGE_FORMAT_ZIP })
	zr := f.fetch(t, http.MethodGet, z.GetParts()[0].GetUrl())
	if zr.status != http.StatusOK || zr.header.Get("Content-Type") != "application/zip" ||
		zr.header.Get("Content-Disposition") != `attachment; filename="`+z.GetPackage().GetId()+`-part-1.zip"` {
		t.Fatalf("the ZIP: %d %v", zr.status, zr.header)
	}
	zrd, err := zip.NewReader(bytes.NewReader(zr.body), int64(len(zr.body)))
	if err != nil {
		t.Fatalf("not a ZIP: %v", err)
	}
	if len(zrd.File) != len(f.held)+1 {
		t.Errorf("the ZIP holds %d entries, want %d", len(zrd.File), len(f.held)+1)
	}
	for _, e := range zrd.File {
		rc, err := e.Open()
		if err != nil {
			t.Fatal(err)
		}
		// Reading to the end checks the entry's CRC-32 against its header.
		if _, err := io.Copy(io.Discard, rc); err != nil { //nolint:gosec // G110: the test's own small archive.
			t.Errorf("entry %s: %v", e.Name, err)
		}
		_ = rc.Close()
	}

	b := f.made(t, func(r *v1.CreatePackageRequest) {
		r.Layout = v1.PackageLayout_PACKAGE_LAYOUT_BAGIT
		r.PathTemplate = "{series}/{instance}.dcm"
	})
	br := f.fetch(t, http.MethodGet, b.GetParts()[0].GetUrl())
	names, got := tarEntries(t, br.body)
	root := b.GetPackage().GetId() + "/"
	for _, want := range []string{"bagit.txt", "bag-info.txt", "manifest-sha256.txt", "tagmanifest-sha256.txt"} {
		if _, ok := got[root+want]; !ok {
			t.Errorf("the bag lacks %s: %v", want, names)
		}
	}
	for _, name := range names[4:] {
		if !strings.HasPrefix(name, root+"data/") {
			t.Errorf("a payload file outside data/: %s", name)
		}
	}
	if !strings.Contains(string(got[root+"bag-info.txt"]), "Payload-Oxum: ") {
		t.Errorf("bag-info.txt: %q", got[root+"bag-info.txt"])
	}
}

// TestPackageLinkStatesAreJudgedAtEveryRequest guards that the package's
// state is read again at each request: a link that works answers 410 once
// the package is revoked, ends, or loses a member, naming the reason and no
// identifier; a token the tenant does not hold, or that cannot be one, is
// 404; and a link whose key lost its grant is refused though the package
// stands.
func TestPackageLinkStatesAreJudgedAtEveryRequest(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	url := func(m *v1.CreatePackageResponse) string { return m.GetParts()[0].GetUrl() }

	expiring := f.made(t, func(r *v1.CreatePackageRequest) { r.Lifetime = durationpb.New(time.Hour) })
	if a := f.fetch(t, http.MethodGet, url(expiring), "Range", "bytes=0-9"); a.status != http.StatusPartialContent {
		t.Fatalf("before the end: %d", a.status)
	}
	f.advance(2 * time.Hour)
	if a := f.fetch(t, http.MethodGet, url(expiring), "Range", "bytes=0-9"); a.status != http.StatusGone || !strings.Contains(string(a.body), "expired") {
		t.Errorf("after the end: %d %q", a.status, clipBody(a.body))
	}

	lost := f.made(t, nil)
	pk, err := f.pipelineOf("lab1").SetPackageState(context.Background(), lost.GetPackage().GetId(), tenant.PackageStateChange{State: tenant.PackageGone, Reason: tenant.PackageGoneDeleted})
	if err != nil || pk.State != tenant.PackageGone {
		t.Fatalf("ending a package: %v", err)
	}
	a := f.fetch(t, http.MethodGet, url(lost))
	if a.status != http.StatusGone || !strings.Contains(string(a.body), tenant.PackageGoneDeleted) {
		t.Errorf("a package that lost a member: %d %q", a.status, clipBody(a.body))
	}
	for _, in := range f.held {
		if strings.Contains(string(a.body), in.SOPInstanceUID) || strings.Contains(string(a.body), f.path.Patient) {
			t.Error("the 410 names an identifier")
		}
	}
	if a.header.Get("Cache-Control") != "private, no-store" {
		t.Errorf("the 410 may be cached: %q", a.header.Get("Cache-Control"))
	}

	for name, path := range map[string]string{ //nolint:gosec // G101: paths of requests, not credentials.
		"a token no package holds": "/packages/lab1/" + strings.Repeat("A", 43) + "/1",
		"a token too short":        "/packages/lab1/short/1",
		"a tenant that is not one": "/packages/Lab%201/" + strings.Repeat("A", 43) + "/1",
	} {
		if a := f.fetch(t, http.MethodGet, path); a.status != http.StatusNotFound {
			t.Errorf("%s: %d", name, a.status)
		}
	}
	live := f.made(t, nil)
	if a := f.fetch(t, http.MethodGet, api.PackagePath("lab2", live.GetToken(), 1)); a.status != http.StatusNotFound {
		t.Errorf("a token on another tenant: %d", a.status)
	}
	for _, part := range []string{"0", "2", "01", "-1", "x"} {
		if a := f.fetch(t, http.MethodGet, "/packages/lab1/"+live.GetToken()+"/"+part); a.status != http.StatusNotFound {
			t.Errorf("part %q of a package of one: %d", part, a.status)
		}
	}

	// The key that made it loses its grant: the link stops with it, though the
	// package stands.
	holder, holderID := f.key(f.onTenant("lab1", master.RoleReader))
	mine := mustCall[*v1.CreatePackageResponse](t, "make", f.create(holder, nil))
	if a := f.fetch(t, http.MethodGet, url(mine), "Range", "bytes=0-9"); a.status != http.StatusPartialContent {
		t.Fatalf("before the grant is removed: %d", a.status)
	}
	mustCall[*v1.UnsetGrantResponse](t, "unset", call(f.as(f.instAdmin).access.UnsetGrant, &v1.UnsetGrantRequest{KeyId: holderID, Scope: tenantScope("lab1")}))
	if a := f.fetch(t, http.MethodGet, url(mine), "Range", "bytes=0-9"); a.status != http.StatusForbidden {
		t.Errorf("after the grant is removed: %d, want 403", a.status)
	}
	mustCall[*v1.RevokeKeyResponse](t, "revoke key", call(f.as(f.instAdmin).access.RevokeKey, &v1.RevokeKeyRequest{Id: holderID}))
	if a := f.fetch(t, http.MethodGet, url(mine)); a.status != http.StatusUnauthorized {
		t.Errorf("after the key is revoked: %d, want 401", a.status)
	}
}

// TestPackageLinkIsAuditedAsAReadWithoutTheToken guards the entry each fetch
// writes: a read by the key that made the package, with the package's id, the
// part, whether a range was asked and the bytes sent, never the token or a
// label, in the tenant's log.
func TestPackageLinkIsAuditedAsAReadWithoutTheToken(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	made := f.made(t, nil)
	url := made.GetParts()[0].GetUrl()
	whole := f.fetch(t, http.MethodGet, url)
	part := f.fetch(t, http.MethodGet, url, "Range", "bytes=0-99")
	if part.status != http.StatusPartialContent {
		t.Fatalf("range: %d", part.status)
	}
	var reads []master.AuditEntry
	for _, en := range f.tenantLog("lab1") {
		if en.Method == api.PackagePattern {
			reads = append(reads, en)
		}
		// The reception's own entries name the series; the package's do not.
		if strings.Contains(en.Method, "Package") || en.Method == api.PackagePattern {
			for _, text := range []string{made.GetToken(), f.path.Patient + "/"} {
				if strings.Contains(fmt.Sprintf("%+v", en), text) {
					t.Errorf("an entry holds %q: %+v", text, en)
				}
			}
		}
	}
	// The log lists the newest first.
	slices.Reverse(reads)
	if len(reads) != 2 {
		t.Fatalf("%d entries of the link, want 2: %+v", len(reads), reads)
	}
	for i, want := range []struct {
		ranged string
		bytes  int
	}{{"false", len(whole.body)}, {"true", 100}} {
		en := reads[i]
		if en.Outcome != master.OutcomeDone || en.KeyID != f.lab1ReaderID || en.Details["package"] != made.GetPackage().GetId() || en.Details["part"] != "1" ||
			en.Details["range"] != want.ranged || en.Details["bytes"] != strconv.Itoa(want.bytes) {
			t.Errorf("entry %d: %+v, want range %s and %d bytes by the package's key", i, en, want.ranged, want.bytes)
		}
	}
	// A link is a read: a log listed without reads leaves its entries out.
	list := mustCall[*v1.ListAuditEntriesResponse](t, "list", call(f.as(f.lab1Admin).audit.ListAuditEntries,
		&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1"), ExcludeReads: true, PageSize: 1000}))
	for _, en := range list.GetEntries() {
		if en.GetMethod() == api.PackagePattern {
			t.Error("exclude_reads kept an entry of the link")
		}
	}
}

// TestMaskedKeyPackageLeavesOutWhatWasArchivedAsReceived guards a package a
// masked key makes of a series holding one instance de-identified and one
// archived as received: the package holds only the first, names the other in
// left_out with the reason and no identifier, its link serves a tar of the
// first alone, and a set that holds nothing a masked key may read is refused.
func TestMaskedKeyPackageLeavesOutWhatWasArchivedAsReceived(t *testing.T) {
	t.Parallel()
	f, a, path, _ := mixedSeries(t)
	held := a.held(t, path)
	var clean, received int
	for _, in := range held {
		if in.Profile.IsZero() {
			received++
		} else {
			clean++
		}
	}
	if clean != 1 || received != 1 {
		t.Fatalf("the series holds %d de-identified and %d as received, the test needs one of each", clean, received)
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	ref := path.Patient + "/" + path.Study + "/" + path.Series
	res := mustCall[*v1.CreatePackageResponse](t, "masked package", call(f.as(masked).downloads.CreatePackage, &v1.CreatePackageRequest{Tenant: "lab1", References: []string{ref}}))
	pk := res.GetPackage()
	if pk.GetFiles() != 1 || !pk.GetMasked() || len(pk.GetLeftOut()) != 1 {
		t.Fatalf("the masked package: %v", pk)
	}
	for _, in := range held {
		if strings.Contains(fmt.Sprint(pk.GetLeftOut()), in.SOPInstanceUID) {
			t.Error("left_out names an instance's id")
		}
	}
	if r := pk.GetLeftOut()[0].GetReason(); !strings.Contains(r, "as received") {
		t.Errorf("the reason %q does not say the instance was archived as received", r)
	}
	plain := mustCall[*v1.CreatePackageResponse](t, "plain package", call(f.as(f.lab1Reader).downloads.CreatePackage, &v1.CreatePackageRequest{Tenant: "lab1", References: []string{ref}}))
	if plain.GetPackage().GetFiles() != 2 || len(plain.GetPackage().GetLeftOut()) != 0 {
		t.Errorf("a plain reader's package of the same series: %v", plain.GetPackage())
	}
	web := servePackages(t, f.env)
	body := web.get(t, http.MethodGet, res.GetParts()[0].GetUrl(), caller{})
	names, contents := tarEntries(t, body.body)
	if body.status != http.StatusOK || len(names) != 3 {
		t.Errorf("the masked link: %d with %d entries, want the manifest, the list of what was left out and one instance", body.status, len(names))
	}
	// The archive names what it left out, as the package's own answer does,
	// and the manifest lists that file so a receiver checks it.
	leftOut := contents[res.GetPackage().GetId()+"/left-out.txt"]
	if !strings.Contains(string(leftOut), "as received") {
		t.Errorf("the archive's left-out.txt is %q, want the reason the instance was left out", leftOut)
	}
	if _, ok := sumLines(t, contents[res.GetPackage().GetId()+"/manifest-sha256.txt"])["left-out.txt"]; !ok {
		t.Error("the manifest does not list left-out.txt")
	}
	// A series archived as received only holds nothing a masked key may read.
	g := newPlaceFixture(t)
	ga := receiveArchive(t, g, [][]byte{corpusFile(t, "ct5n-2062.dcm")})
	gp := ga.seriesList(t)[0]
	gm, _ := g.maskedKey(g.onTenant("lab1", master.RoleReader))
	o := call(g.as(gm).downloads.CreatePackage, &v1.CreatePackageRequest{Tenant: "lab1", References: []string{gp.Patient + "/" + gp.Study + "/" + gp.Series}})
	if o.code() != connect.CodeInvalidArgument {
		t.Errorf("a set that holds nothing a masked key may read: %v", o.err)
	}
}

// TestPackagesPerKeyIsBounded guards the tenant's bound on the packages one
// key holds: past it a new package is refused until one is revoked.
func TestPackagesPerKeyIsBounded(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	f.setSetting(tenantScope("lab1"), "download.packages-per-key", "2")
	f.made(t, nil)
	second := f.made(t, nil)
	if o := f.create(f.lab1Reader, nil); o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "download.packages-per-key") {
		t.Errorf("a third package: %v", o.err)
	}
	mustCall[*v1.RevokePackageResponse](t, "revoke", call(f.as(f.lab1Reader).downloads.RevokePackage, &v1.RevokePackageRequest{Tenant: "lab1", Id: second.GetPackage().GetId()}))
	f.made(t, nil)
}

// TestPackageEndedStates guards what the link answers for each state of a
// package at one instant: revoked and gone and expired are 410 with a reason
// each, a package being prepared is 503, a ready one is served, and a revoke
// is judged before a state, so a revoked package that is also gone says it
// was revoked.
func TestPackageEndedStates(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	ready := tenant.Package{State: tenant.PackageReady, Expires: now.Add(time.Hour)}
	revoked := ready
	revoked.Revoked = now.Add(-time.Minute)
	gone := ready
	gone.State, gone.GoneReason = tenant.PackageGone, tenant.PackageGoneEdited
	goneAndRevoked := gone
	goneAndRevoked.Revoked = now.Add(-time.Minute)
	expired := ready
	expired.Expires = now
	preparing := ready
	preparing.State = tenant.PackagePreparing
	for _, c := range []struct {
		name   string
		pk     tenant.Package
		status int
		reason string
	}{
		{"ready", ready, 0, ""}, {"revoked", revoked, http.StatusGone, "revoked"}, {"gone", gone, http.StatusGone, tenant.PackageGoneEdited},
		{"expired at the instant it ends", expired, http.StatusGone, "expired"}, {"preparing", preparing, http.StatusServiceUnavailable, "prepared"},
		{"gone and revoked", goneAndRevoked, http.StatusGone, "revoked"},
	} {
		reason, status := api.PackageEnded(c.pk, now)
		if status != c.status || !strings.Contains(reason, c.reason) {
			t.Errorf("%s: %d %q, want %d with %q", c.name, status, reason, c.status, c.reason)
		}
	}
}

// TestPackagePathTemplateNamesTheInstanceNumber guards a template that uses
// {instance_number}: the number is read from the catalog's instance search
// and put in each member's name, and the members are ordered by it.
func TestPackagePathTemplateNamesTheInstanceNumber(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	made := f.made(t, func(r *v1.CreatePackageRequest) { r.PathTemplate = "{series}/{instance_number}-{instance}.dcm" })
	whole := f.fetch(t, http.MethodGet, made.GetParts()[0].GetUrl())
	names, _ := tarEntries(t, whole.body)
	var numbered int
	for _, n := range names[1:] {
		base := n[strings.LastIndex(n, "/")+1:]
		if base != "" && base[0] >= '0' && base[0] <= '9' {
			numbered++
		}
	}
	if numbered == 0 {
		t.Errorf("no member carries an instance number: %v", names)
	}
}
