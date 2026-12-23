// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/testkit"
)

// deidLinkFiles are the public corpus files the links check sends to its
// receiver that de-identifies: one CT, which the basic profile archives.
var deidLinkFiles = []string{"CT_small.dcm"}

// madeLinks is MakeLinks' answer, as Connect's JSON gives it.
type madeLinks struct {
	Links []struct {
		InstanceID string `json:"instanceId"`
		URL        string `json:"url"`
		Length     string `json:"length"`
		SHA256     string `json:"sha256"`
		Direct     bool   `json:"direct"`
	} `json:"links"`
	ExpireTime string `json:"expireTime"`
}

// linkRig is a real server process listening on loopback, with a tenant
// that received the CT study through a receiver that archives as received
// and one that de-identifies, and keys made over its socket.
type linkRig struct {
	t      *testing.T
	listen string
	hc     *http.Client
	tenant string
	// roots is the directory storage's root, empty on S3.
	roots string
}

// TestDownloadLinksThroughServe guards download links as serve wires them,
// in a real server process: links made with a reader's key over the
// network fetch, with no key, by net/http and by curl, bytes whose SHA-256
// is the one the link and the catalog give, saved as an attachment; a link
// fetched with a key beside it, used for another instance, past its end,
// or after its key was revoked, is refused; a masked key makes no link to
// a series archived as received, nor to a de-identified CT that may show a
// face never defaced until the tenant allows it, and then fetches its
// de-identified series; the
// making and each fetch are audited without a token. With an S3 storage
// and download.direct set, a de-identified instance's link redirects to
// the storage with the archive's digest, and an instance archived as
// received is still served through the server.
func TestDownloadLinksThroughServe(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process and sends a study over the network; left out under -short")
	}
	scu := storescu(t)
	t.Run("directory", func(t *testing.T) { checkLinks(t, scu, "") })
	if a, ok := testkit.S3Address(t); ok {
		t.Run("s3-direct", func(t *testing.T) { checkLinks(t, scu, a) })
	}
}

// checkLinks runs the check on a directory storage, or on the S3 server at
// s3Address with download.direct set.
func checkLinks(t *testing.T, scu, s3Address string) {
	dataDir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dataDir); err != nil {
		t.Fatal(err)
	}
	listen := "127.0.0.1:" + strconv.Itoa(freePort(t))
	child := startChildEnv(t, []string{childRealEnv + "=1"}, "serve", "--data-dir", dataDir, "--listen", listen)
	waitServing(t, dataDir, child)
	hc := socketClient(dataDir)
	defer hc.CloseIdleConnections()
	r := &linkRig{t: t, listen: listen, hc: hc, tenant: "links1"}

	roots := filepath.Join(filepath.Dir(dataDir), "roots")
	if err := os.MkdirAll(roots, 0o700); err != nil {
		t.Fatal(err)
	}
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"storage.directory-roots","scope":{"installation":{}},"value":`+quoted("fast="+roots)+`}}`)
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+r.tenant+`","databaseType":"DATABASE_TYPE_SQLITE"}`)
	plainPort, deidPort := freePort(t), freePort(t)
	lo, hi := min(plainPort, deidPort), max(plainPort, deidPort)
	r.setting("receiver.ports", strconv.Itoa(lo)+","+strconv.Itoa(hi))
	r.setting("receiver.allow-as-received", "true")
	if s3Address == "" {
		r.roots = roots
		post(t, hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+r.tenant+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	} else {
		r.addS3(s3Address)
		r.setting("download.direct", "true")
	}
	post(t, hc, "/nopacs.v1.ProfileService/CreateProfileVersion", `{"tenant":"`+r.tenant+`","name":"research","document":{"bases":["annex-e/basic:2026d"]}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+r.tenant+`","receiver":{"name":"plain","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","asReceived":{},"dimse":{"port":`+strconv.Itoa(plainPort)+`,"aeTitle":"ARCHIVE","allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]}}}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+r.tenant+`","receiver":{"name":"deid","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","profile":{"name":"research","version":1},"dimse":{"port":`+strconv.Itoa(deidPort)+`,"aeTitle":"ARCHIVE","allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]}}}}`)
	waitWithin(t, "the receivers to be up", 10*time.Second, func() bool {
		return bytes.Count(post(t, hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+r.tenant+`"}`), []byte(`"RECEIVER_STATE_UP"`)) == 2
	})
	send := func(port int, files []string) {
		args := []string{"-aet", "STORESCU", "-aec", "ARCHIVE", "127.0.0.1", strconv.Itoa(port)}
		for _, f := range files {
			args = append(args, filepath.Join("..", "receive", "testdata", f))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if out, err := exec.CommandContext(ctx, scu, args...).CombinedOutput(); err != nil { //nolint:gosec // G204: a test's own tool and files.
			t.Fatalf("storescu: %v\n%s", err, out)
		}
	}
	// Two instances of one CT series as received; a CT the profile
	// de-identifies whole, alone in its series.
	send(plainPort, ctStudy[:2])
	send(deidPort, deidLinkFiles)
	waitArchived(t, hc, r.tenant, 2+len(deidLinkFiles), child)

	reader := r.key(`{"holder":"link maker"}`)
	masked := r.key(`{"holder":"masked link maker","masked":true}`)
	plain, deid := r.seriesOf("plain"), r.seriesOf("deid")

	// A reader's links fetch the archived bytes with no key.
	links := r.makeLinks(reader, plain, "", http.StatusOK)
	if len(links.Links) != 2 {
		t.Fatalf("a series of two instances made %d links", len(links.Links))
	}
	exp, err := time.Parse(time.RFC3339, links.ExpireTime)
	if err != nil || exp.Before(time.Now().Add(14*time.Minute)) || exp.After(time.Now().Add(15*time.Minute+time.Second)) {
		t.Errorf("links end at %s, want fifteen minutes from now", links.ExpireTime)
	}
	for _, l := range links.Links {
		if !strings.Contains(l.URL, "?link=") || strings.Contains(l.URL, reader[1]) || l.Direct {
			t.Errorf("link %s: want a token, never the key's secret, and no redirect for an instance archived as received", l.URL)
		}
		status, h, body := r.fetch(l.URL, nil, true)
		sum := sha256.Sum256(body)
		if status != http.StatusOK || hex.EncodeToString(sum[:]) != l.SHA256 || strconv.Itoa(len(body)) != l.Length ||
			h.Get("ETag") != `"`+l.SHA256+`"` || h.Get("Content-Disposition") != `attachment; filename="`+l.InstanceID+`.dcm"` {
			t.Errorf("fetch of %s: %d, %d bytes with SHA-256 %x, headers %v; want 200 and %s", l.InstanceID, status, len(body), sum, h, l.SHA256)
		}
		if want := r.archived(plain, l.InstanceID); s3Address == "" && !bytes.Equal(body, want) {
			t.Errorf("the fetch of %s is not the file on the storage (%d bytes, the file %d)", l.InstanceID, len(body), len(want))
		}
		r.curlMatches(l.URL, l.SHA256)
		// No cache keeps a link's answer, whole, a range or not modified.
		for _, c := range []struct {
			h      http.Header
			status int
		}{
			{nil, http.StatusOK},
			{http.Header{"Range": {"bytes=0-9"}}, http.StatusPartialContent},
			{http.Header{"If-None-Match": {`"` + l.SHA256 + `"`}}, http.StatusNotModified},
		} {
			if status, h, _ := r.fetch(l.URL, c.h, true); status != c.status || h.Get("Cache-Control") != "private, no-store" {
				t.Errorf("a link's %d answer: %d, Cache-Control %q", c.status, status, h.Get("Cache-Control"))
			}
		}
	}

	// Refused: a key beside the link, another instance, past its end.
	first, second := links.Links[0], links.Links[1]
	if status, _, _ := r.fetch(first.URL, http.Header{"Authorization": {"Bearer " + reader[1]}}, true); status != http.StatusUnauthorized {
		t.Errorf("a link with a key beside it: %d, want 401", status)
	}
	_, tok, _ := strings.Cut(first.URL, "?")
	other, _, _ := strings.Cut(second.URL, "?")
	if status, _, _ := r.fetch(other+"?"+tok, nil, true); status != http.StatusForbidden {
		t.Errorf("a link used for another instance: %d, want 403", status)
	}
	// A route that takes no link reads no token: the request carries no key.
	if status, _, _ := r.fetch("/tenants/"+r.tenant+"/export?"+tok, nil, true); status != http.StatusUnauthorized {
		t.Errorf("a link's token on the export route: %d, want 401", status)
	}
	short := r.makeLinksFor(reader, plain, first.InstanceID, `"lifetime":"1s",`, http.StatusOK)
	time.Sleep(2 * time.Second)
	if status, _, _ := r.fetch(short.Links[0].URL, nil, true); status != http.StatusUnauthorized {
		t.Errorf("a link past its end: %d, want 401", status)
	}
	r.makeLinksFor(reader, plain, "", `"lifetime":"1200s",`, http.StatusBadRequest)

	// A masked key: no link to a series archived as received, nor to the
	// de-identified CT while the tenant does not allow masked keys images
	// that may show a face never defaced (it names no body part); then its
	// de-identified series' links fetch.
	r.makeLinks(masked, plain, "", http.StatusForbidden)
	r.makeLinks(masked, plain, first.InstanceID, http.StatusForbidden)
	r.makeLinks(masked, deid, "", http.StatusForbidden)
	r.setting("deface.masked-pictures", "true")
	mlinks := r.makeLinks(masked, deid, "", http.StatusOK)
	if len(mlinks.Links) != len(deidLinkFiles) {
		t.Fatalf("the de-identified series made %d links, want %d", len(mlinks.Links), len(deidLinkFiles))
	}
	for _, l := range mlinks.Links {
		if l.Direct != (s3Address != "") {
			t.Errorf("link of a de-identified instance: direct %v, want %v", l.Direct, s3Address != "")
		}
		if s3Address != "" {
			r.checkRedirect(l.URL, l.SHA256)
		}
		status, _, body := r.fetch(l.URL, nil, true)
		sum := sha256.Sum256(body)
		if status != http.StatusOK || hex.EncodeToString(sum[:]) != l.SHA256 {
			t.Errorf("a masked key's link of a de-identified instance: %d, SHA-256 %x, want 200 and %s", status, sum, l.SHA256)
		}
	}
	// A link made while the tenant allowed it is judged at its fetch: with
	// the setting off again it fetches nothing, and is not redirected.
	r.setting("deface.masked-pictures", "false")
	if status, _, body := r.fetch(mlinks.Links[0].URL, nil, false); status != http.StatusForbidden || !strings.Contains(string(body), "can show the face") {
		t.Errorf("a masked key's link once its images are refused: %d %q, want 403 naming the face", status, body)
	}
	r.setting("deface.masked-pictures", "true")

	// The key revoked: its links fetch nothing.
	post(t, hc, "/nopacs.v1.AccessService/RevokeKey", `{"id":"`+masked[0]+`"}`)
	if status, _, _ := r.fetch(mlinks.Links[0].URL, nil, true); status != http.StatusUnauthorized {
		t.Errorf("a revoked key's link: %d, want 401", status)
	}
	r.checkAudit(reader[0], links.Links[0].URL)
}

// setting sets a setting of the rig's tenant over the socket.
func (r *linkRig) setting(name, value string) {
	post(r.t, r.hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"`+name+`","scope":{"tenant":"`+r.tenant+`"},"value":`+quoted(value)+`}}`)
}

// addS3 adds the storage "main" on the S3 server at address, under a
// prefix of this run's own.
func (r *linkRig) addS3(address string) {
	t := r.t
	u, err := url.Parse(address)
	if err != nil || u.User == nil || len(u.Path) < 2 {
		t.Fatalf("%s is not an http URL with a key, a secret and a bucket", testkit.S3Env)
	}
	secret, _ := u.User.Password()
	region := u.Query().Get("region")
	if region == "" {
		region = "us-east-1"
	}
	endpoint := u.Scheme + "://" + u.Host
	entry := endpoint + " private-address"
	if u.Scheme == "http" {
		entry = endpoint + " plain-http private-address"
	}
	post(t, r.hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"storage.s3-endpoints","scope":{"installation":{}},"value":`+quoted(entry)+`}}`)
	prefix := fmt.Sprintf("links-%d/", time.Now().UnixNano())
	post(t, r.hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+r.tenant+`","storage":{"name":"main","s3":{"endpoint":`+quoted(endpoint)+
		`,"region":`+quoted(region)+`,"bucket":`+quoted(u.Path[1:])+`,"prefix":`+quoted(prefix)+`,"pathStyle":true,"accessKeyId":`+
		quoted(u.User.Username())+`,"secretAccessKey":`+quoted(secret)+`}}}`)
}

// key makes a key from the CreateKey body given, grants it reader on the
// tenant, and returns its id and its whole secret.
func (r *linkRig) key(body string) [2]string {
	var k struct {
		Key struct {
			ID string `json:"id"`
		} `json:"key"`
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(post(r.t, r.hc, "/nopacs.v1.AccessService/CreateKey", body), &k); err != nil {
		r.t.Fatal(err)
	}
	post(r.t, r.hc, "/nopacs.v1.AccessService/SetGrant", `{"keyId":"`+k.Key.ID+`","scope":{"tenant":"`+r.tenant+`"},"role":"ROLE_READER"}`)
	return [2]string{k.Key.ID, k.Secret}
}

// seriesOf returns the labels of the one series the receiver named archived.
func (r *linkRig) seriesOf(receiver string) [3]string {
	var list struct {
		Series []struct {
			Patient string `json:"patientLabel"`
			Study   string `json:"studyLabel"`
			Label   string `json:"label"`
		} `json:"series"`
	}
	if err := json.Unmarshal(post(r.t, r.hc, "/nopacs.v1.CatalogService/ListSeries", `{"tenant":"`+r.tenant+`","receiver":"`+receiver+`"}`), &list); err != nil {
		r.t.Fatal(err)
	}
	if len(list.Series) != 1 {
		r.t.Fatalf("the receiver %s archived %d series, want one", receiver, len(list.Series))
	}
	s := list.Series[0]
	return [3]string{s.Patient, s.Study, s.Label}
}

// asKey sends a Connect JSON request over the network with the key and
// returns the status and the body.
func (r *linkRig) asKey(key [2]string, procedure, body string) (int, []byte) {
	req, _ := http.NewRequestWithContext(r.t.Context(), http.MethodPost, "http://"+r.listen+procedure, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key[1])
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, b
}

// makeLinks asks MakeLinks for the series, or one instance of it, and fails
// the test unless the answer has the status given.
func (r *linkRig) makeLinks(key [2]string, series [3]string, instance string, status int) madeLinks {
	return r.makeLinksFor(key, series, instance, "", status)
}

// makeLinksFor is makeLinks with more fields of the request, each ending
// with a comma.
func (r *linkRig) makeLinksFor(key [2]string, series [3]string, instance, more string, status int) madeLinks {
	r.t.Helper()
	body := `{` + more + `"tenant":"` + r.tenant + `","patientLabel":"` + series[0] + `","studyLabel":"` + series[1] + `","seriesLabel":"` + series[2] + `"`
	if instance != "" {
		body += `,"instanceId":"` + instance + `"`
	}
	got, b := r.asKey(key, "/nopacs.v1.DataService/MakeLinks", body+`}`)
	if got != status {
		r.t.Fatalf("MakeLinks: %d %s, want %d", got, b, status)
	}
	var out madeLinks
	if status == http.StatusOK {
		if err := json.Unmarshal(b, &out); err != nil {
			r.t.Fatal(err)
		}
	}
	return out
}

// archived returns the bytes of an instance of the series as its directory
// storage holds them, at the key of the storage's layout, read straight
// from the disk, not through the server; nil when the storage is not a
// directory.
func (r *linkRig) archived(series [3]string, instance string) []byte {
	if r.roots == "" {
		return nil
	}
	p := filepath.Join(r.roots, r.tenant, "main", "data", series[0], series[1], series[2], instance+".dcm")
	b, err := os.ReadFile(p) //nolint:gosec // G304: a path under the test's own storage.
	if err != nil {
		r.t.Fatal(err)
	}
	return b
}

// fetch GETs a link's path with no key unless headers give one; follow
// says whether a redirect is followed.
func (r *linkRig) fetch(path string, headers http.Header, follow bool) (int, http.Header, []byte) {
	r.t.Helper()
	req, _ := http.NewRequestWithContext(r.t.Context(), http.MethodGet, "http://"+r.listen+path, nil)
	for k, v := range headers {
		req.Header[k] = v
	}
	c := &http.Client{}
	if !follow {
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	res, err := c.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		r.t.Fatal(err)
	}
	return res.StatusCode, res.Header, b
}

// curlMatches fetches the link with curl, which sends no key, into a file,
// and fails unless the file's SHA-256 is want.
func (r *linkRig) curlMatches(path, want string) {
	curl, err := exec.LookPath("curl")
	if err != nil {
		r.t.Log("curl is not installed; the fetch by curl is left out")
		return
	}
	out := filepath.Join(r.t.TempDir(), "fetched.dcm")
	ctx, cancel := context.WithTimeout(r.t.Context(), time.Minute)
	defer cancel()
	if msg, err := exec.CommandContext(ctx, curl, "-sS", "-f", "-L", "-o", out, "http://"+r.listen+path).CombinedOutput(); err != nil { //nolint:gosec // G204: a test's own tool and server.
		r.t.Fatalf("curl: %v\n%s", err, msg)
	}
	b, err := os.ReadFile(out) //nolint:gosec // G304: the test's own temporary file.
	if err != nil {
		r.t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != want {
		r.t.Errorf("curl fetched %d bytes with SHA-256 %x, want %s", len(b), sum, want)
	}
}

// checkRedirect fetches a link without following its redirect, and fails
// unless it is a 307 to the storage carrying the archive's digest.
func (r *linkRig) checkRedirect(path, sha string) {
	status, h, _ := r.fetch(path, nil, false)
	raw, _ := hex.DecodeString(sha)
	if status != http.StatusTemporaryRedirect || !strings.Contains(h.Get("Location"), "X-Amz-Signature=") ||
		h.Get("Repr-Digest") != "sha-256=:"+base64.StdEncoding.EncodeToString(raw)+":" || h.Get("ETag") != `"`+sha+`"` {
		r.t.Errorf("a direct link: %d, headers %v; want 307 to a presigned URL with the digest", status, h)
	}
}

// checkAudit guards the audit of links: the making and the fetches are
// entries of the key that made them, the fetches marked link=present, and
// no entry holds a token.
func (r *linkRig) checkAudit(keyID, someLink string) {
	_, tok, _ := strings.Cut(someLink, "?link=")
	raw := post(r.t, r.hc, "/nopacs.v1.AuditService/ListAuditEntries", `{"scope":{"tenant":"`+r.tenant+`"},"pageSize":1000}`)
	if bytes.Contains(raw, []byte(tok)) {
		r.t.Error("an audit entry holds a link's token")
	}
	var entries struct {
		Entries []struct {
			Method  string            `json:"method"`
			KeyID   string            `json:"keyId"`
			Outcome string            `json:"outcome"`
			Details map[string]string `json:"details"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		r.t.Fatal(err)
	}
	made, fetched := 0, 0
	for _, e := range entries.Entries {
		switch {
		case e.Method == "/nopacs.v1.DataService/MakeLinks" && e.KeyID == keyID && e.Outcome == "AUDIT_OUTCOME_DONE":
			made++
		case strings.HasPrefix(e.Method, "GET /tenants/") && e.KeyID == keyID && e.Details["link"] == "present" && e.Outcome == "AUDIT_OUTCOME_DONE":
			fetched++
		}
	}
	if made == 0 || fetched < 2 {
		r.t.Errorf("audit: %d makings and %d fetches of the key's links, want some of each", made, fetched)
	}
}
