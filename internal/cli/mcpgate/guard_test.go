// SPDX-License-Identifier: Apache-2.0

package mcpgate_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/mcpgate"
)

// shapedKey is a made-up value with a key's shape that the stub archive
// does not know, numbered so each is another.
func shapedKey(i int) string {
	const base58 = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
	return "nopacs_kCCCCCCCC" + string(base58[i%58]) + string(base58[i/58%58]) + "C_" + strings.Repeat("Z", 44)
}

// TestJunkBearersNeverReachTheArchive guards the archive's count of
// refusals per address, which would block the gateway's one address for
// every key: a value with no key's shape is refused without asking the
// archive, and a value the archive refused is not asked about again within
// a minute.
func TestJunkBearersNeverReachTheArchive(t *testing.T) {
	r := newRig(t, nil)
	for i := range 25 {
		res, _ := r.mcpPost(fmt.Sprintf("nopacs_bogus%d_xxxxxxxxxxxxxxxxxxxxxxxx", i), echoCall, nil)
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("junk bearer %d: %d", i, res.StatusCode)
		}
	}
	if n := r.arch.callCount(); n != 0 {
		t.Errorf("25 values with no key's shape asked the archive %d times", n)
	}
	for range 10 {
		if res, _ := r.mcpPost(unknownKey, echoCall, nil); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("an unknown key: %d", res.StatusCode)
		}
	}
	if n := r.arch.callCount(); n != 1 {
		t.Errorf("one unknown key sent 10 times asked the archive %d times, not once", n)
	}
	r.now.add(time.Minute + time.Second)
	if res, _ := r.mcpPost(unknownKey, echoCall, nil); res.StatusCode != http.StatusUnauthorized || r.arch.callCount() != 2 {
		t.Errorf("an unknown key a minute later: %d, %d calls", res.StatusCode, r.arch.callCount())
	}
}

// TestRefusalBudget guards the budget of refused lookups: one address
// spends at most its share (two of the four a minute for unknown keys) and
// is then answered 429 with Retry-After without the archive being asked;
// many addresses together spend at most the pool of unknown keys; a key the archive accepted
// before, and a token of this gateway, keep working while the budget is
// spent; a key not yet known waits, on the approval page too; and the
// budget comes back after a minute.
func TestRefusalBudget(t *testing.T) {
	r := newRig(t, nil)
	if res, _ := r.mcpPost(maskedKey, echoCall, nil); res.StatusCode != http.StatusOK {
		t.Fatalf("a masked key: %d", res.StatusCode)
	}
	id, c := r.codeFor(otherKey)
	_, tok := r.exchange(id, c, verifier)
	at, rt := tok["access_token"].(string), tok["refresh_token"].(string)
	base := r.arch.callCount()

	for i := range 2 {
		if res, _ := r.mcpPost(shapedKey(i), echoCall, nil); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unknown key %d: %d", i, res.StatusCode)
		}
	}
	res, body := r.mcpPost(shapedKey(2), echoCall, nil)
	if res.StatusCode != http.StatusTooManyRequests || res.Header.Get("Retry-After") == "" || !strings.Contains(body, "try again") {
		t.Errorf("a third unknown key from one address: %d %q %s", res.StatusCode, res.Header.Get("Retry-After"), body)
	}
	if n := r.arch.callCount() - base; n != 2 {
		t.Errorf("one address asked the archive %d times, not its share of 2", n)
	}

	// Other addresses spend the rest of the budget, then nobody may.
	for i := range 2 {
		if _, err := r.g.Lookup(shapedKey(10+i), fmt.Sprintf("192.0.2.%d", i+1)); !errors.Is(err, mcpgate.ErrKeyRefused) {
			t.Fatalf("unknown key from address %d: %v", i, err)
		}
	}
	if after, err := r.g.Lookup(shapedKey(20), "192.0.2.99"); after < 1 || err == nil || errors.Is(err, mcpgate.ErrKeyRefused) {
		t.Errorf("an unknown key past the whole budget: %d %v", after, err)
	}
	if n := r.arch.callCount() - base; n != 4 {
		t.Errorf("the archive was asked %d times, not the pool of 4", n)
	}

	// What is known keeps working.
	r.now.add(20 * time.Second)
	if res, _ := r.mcpPost(maskedKey, echoCall, nil); res.StatusCode != http.StatusOK {
		t.Errorf("a known key while the budget is spent: %d", res.StatusCode)
	}
	if res, _ := r.mcpPost(at, echoCall, nil); res.StatusCode != http.StatusOK {
		t.Errorf("a token while the budget is spent: %d", res.StatusCode)
	}
	if res, m := r.refresh(id, rt); res.StatusCode != http.StatusOK {
		t.Errorf("a refresh while the budget is spent: %d %v", res.StatusCode, m)
	}

	// A good key not yet known waits, on the page too.
	fresh := shapedKey(30)
	r.arch.accept(fresh)
	_, reg := r.register(callback)
	params := authParams(reg["client_id"].(string))
	cookie, csrf, _ := r.openPage(params)
	res, body = r.approveWith(params, cookie, csrf, fresh)
	if res.StatusCode != http.StatusTooManyRequests || res.Header.Get("Retry-After") == "" || !strings.Contains(body, "Try again in") {
		t.Errorf("a new key on the page while the budget is spent: %d %q", res.StatusCode, res.Header.Get("Retry-After"))
	}

	r.now.add(time.Minute)
	if res, _ := r.approveWith(params, cookie, csrf, fresh); res.StatusCode != http.StatusSeeOther {
		t.Errorf("a new key after the budget came back: %d", res.StatusCode)
	}
}

// TestRefreshesHoldOneEntry guards the table of approvals: a key's refresh
// tokens, rotated a thousand times, hold one entry, so one key cannot fill
// the table and refuse everyone else's refresh.
func TestRefreshesHoldOneEntry(t *testing.T) {
	r := newRig(t, nil)
	id, c := r.codeFor(maskedKey)
	_, tok := r.exchange(id, c, verifier)
	vid, vc := r.codeFor(otherKey)
	_, vtok := r.exchange(vid, vc, verifier)
	rt := tok["refresh_token"].(string)
	for i := range 1000 {
		res, m := r.refresh(id, rt)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("refresh %d: %d %v", i, res.StatusCode, m)
		}
		rt = m["refresh_token"].(string)
	}
	if n := r.g.FamilyCount(); n != 2 {
		t.Errorf("two approvals refreshed a thousand times hold %d entries", n)
	}
	if res, m := r.refresh(vid, vtok["refresh_token"].(string)); res.StatusCode != http.StatusOK {
		t.Errorf("another person's refresh: %d %v", res.StatusCode, m)
	}
}

// TestApprovalsPerKey guards the bound on one key's approvals: past 32 a
// new one drops the key's oldest, whose tokens are refused, and another
// key still signs in.
func TestApprovalsPerKey(t *testing.T) {
	r := newRig(t, nil)
	var firstID, firstRT string
	for i := range mcpgate.MaxFamiliesPerKey + 3 {
		id, c := r.codeFor(maskedKey)
		res, tok := r.exchange(id, c, verifier)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("approval %d: %d %v", i, res.StatusCode, tok)
		}
		if i == 0 {
			firstID, firstRT = id, tok["refresh_token"].(string)
		}
		r.now.add(time.Second)
	}
	if n := r.g.FamilyCount(); n != mcpgate.MaxFamiliesPerKey {
		t.Errorf("one key holds %d approvals, not %d", n, mcpgate.MaxFamiliesPerKey)
	}
	if res, m := r.refresh(firstID, firstRT); res.StatusCode != http.StatusBadRequest || m["error"] != "invalid_grant" {
		t.Errorf("the dropped oldest approval's refresh: %d %v", res.StatusCode, m)
	}
	id, c := r.codeFor(otherKey)
	if res, _ := r.exchange(id, c, verifier); res.StatusCode != http.StatusOK {
		t.Errorf("another key's approval: %d", res.StatusCode)
	}
}

// memStore is a Store in memory, which can be made to fail.
type memStore struct {
	mu   sync.Mutex
	doc  []byte
	fail bool
}

// Load answers the document saved.
func (s *memStore) Load() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.doc, nil
}

// Save keeps a document, or fails.
func (s *memStore) Save(doc []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return errors.New("the disk is full")
	}
	s.doc = append([]byte(nil), doc...)
	return nil
}

// TestRestartKeepsApprovals guards the saved table of approvals: after a
// restart a rotated-out refresh token is still refused (and revokes its
// approval), a revoked approval stays revoked, and the current refresh
// token works; with the table lost or not opening, every refresh token of
// before is refused rather than accepted.
func TestRestartKeepsApprovals(t *testing.T) {
	store := &memStore{}
	r := newRig(t, func(c *mcpgate.Config) { c.Store = store })
	id, c := r.codeFor(maskedKey)
	_, tok := r.exchange(id, c, verifier)
	old := tok["refresh_token"].(string)
	_, tok = r.refresh(id, old)
	cur := tok["refresh_token"].(string)
	rid, rc := r.codeFor(otherKey)
	_, rtok := r.exchange(rid, rc, verifier)
	rOld := rtok["refresh_token"].(string)
	_, rtok = r.refresh(rid, rOld)
	rCur := rtok["refresh_token"].(string)
	if res, _ := r.refresh(rid, rOld); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("a reuse before the restart: %d", res.StatusCode)
	}

	again := r.restart(func(c *mcpgate.Config) { c.Store = store })
	if res, m := again.refresh(rid, rCur); res.StatusCode != http.StatusBadRequest || m["error"] != "invalid_grant" {
		t.Errorf("a revoked approval after a restart: %d %v", res.StatusCode, m)
	}
	if res, m := again.refresh(id, cur); res.StatusCode != http.StatusOK {
		t.Errorf("the current refresh token after a restart: %d %v", res.StatusCode, m)
	}
	if res, m := again.refresh(id, old); res.StatusCode != http.StatusBadRequest || m["error"] != "invalid_grant" {
		t.Errorf("a rotated-out refresh token after a restart: %d %v", res.StatusCode, m)
	}

	for name, s := range map[string]*memStore{"lost": {}, "not opening": {doc: []byte("not a sealed table")}} {
		lost := r.restart(func(c *mcpgate.Config) { c.Store = s })
		if res, m := lost.refresh(id, cur); res.StatusCode != http.StatusBadRequest || m["error"] != "invalid_grant" {
			t.Errorf("a refresh token with the table %s: %d %v", name, res.StatusCode, m)
		}
	}
}

// TestUnsavedChangesAreRefused guards against a change kept only in
// memory: when the table cannot be saved, a refresh and a code exchange
// are answered 503, and the refresh token presented stays the current one.
func TestUnsavedChangesAreRefused(t *testing.T) {
	store := &memStore{}
	r := newRig(t, func(c *mcpgate.Config) { c.Store = store })
	id, c := r.codeFor(maskedKey)
	_, tok := r.exchange(id, c, verifier)
	rt := tok["refresh_token"].(string)
	store.mu.Lock()
	store.fail = true
	store.mu.Unlock()
	if res, m := r.refresh(id, rt); res.StatusCode != http.StatusServiceUnavailable || m["error"] != "temporarily_unavailable" {
		t.Errorf("a refresh that cannot be saved: %d %v", res.StatusCode, m)
	}
	id2, c2 := r.codeFor(otherKey)
	if res, m := r.exchange(id2, c2, verifier); res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("an exchange that cannot be saved: %d %v", res.StatusCode, m)
	}
	store.mu.Lock()
	store.fail = false
	store.mu.Unlock()
	if res, m := r.refresh(id, rt); res.StatusCode != http.StatusOK {
		t.Errorf("the refresh token after the failed save: %d %v", res.StatusCode, m)
	}
}

// TestFullTableFailsClosed guards the whole bound on approvals: when the
// table is full a new approval is refused, on the page and at the
// exchange, and a refresh token presented twice still revokes its
// approval, since a revocation never needs room.
func TestFullTableFailsClosed(t *testing.T) {
	r := newRig(t, nil)
	id, c := r.codeFor(maskedKey)
	_, tok := r.exchange(id, c, verifier)
	old := tok["refresh_token"].(string)
	_, tok = r.refresh(id, old)
	cur := tok["refresh_token"].(string)
	pid, pc := r.codeFor(otherKey)
	if err := r.g.FillFamilies(mcpgate.MaxFamilies - r.g.FamilyCount()); err != nil {
		t.Fatal(err)
	}
	if res, m := r.exchange(pid, pc, verifier); res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("an exchange with the table full: %d %v", res.StatusCode, m)
	}
	_, reg := r.register(callback)
	params := authParams(reg["client_id"].(string))
	cookie, csrf, _ := r.openPage(params)
	if res, _ := r.approveWith(params, cookie, csrf, otherKey); res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("an approval with the table full: %d", res.StatusCode)
	}
	if res, _ := r.refresh(id, old); res.StatusCode != http.StatusBadRequest {
		t.Errorf("a reuse with the table full: %d", res.StatusCode)
	}
	if res, m := r.refresh(id, cur); res.StatusCode != http.StatusBadRequest || m["error"] != "invalid_grant" {
		t.Errorf("the approval a reuse revoked, with the table full: %d %v", res.StatusCode, m)
	}
}

// TestCodesPerKey guards the bound on one key's codes waiting to be
// exchanged: past 8 its next approval is refused, and another key's still
// gets a code.
func TestCodesPerKey(t *testing.T) {
	r := newRig(t, nil)
	for range mcpgate.MaxCodesPerKey {
		r.codeFor(maskedKey)
	}
	_, reg := r.register(callback)
	params := authParams(reg["client_id"].(string))
	cookie, csrf, _ := r.openPage(params)
	if res, _ := r.approveWith(params, cookie, csrf, maskedKey); res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("a ninth code of one key: %d", res.StatusCode)
	}
	if res, _ := r.approveWith(params, cookie, csrf, otherKey); res.StatusCode != http.StatusSeeOther {
		t.Errorf("another key's code: %d", res.StatusCode)
	}
}

// TestKeyShare guards one key's share of /mcp: 16 of its requests may wait
// or run, 4 of them at once, and a seventeenth is refused while another
// key's request is taken.
func TestKeyShare(t *testing.T) {
	r := newRig(t, nil)
	for i := range mcpgate.DefaultMaxQueuedPerKey {
		if !r.g.EnterShare("kAAAAAAAAAA1") {
			t.Fatalf("request %d of one key refused", i)
		}
	}
	if r.g.EnterShare("kAAAAAAAAAA1") {
		t.Error("a seventeenth request of one key was taken")
	}
	if !r.g.EnterShare("kAAAAAAAAAA4") {
		t.Error("another key's request was refused")
	}
	if n := r.g.RunSlots("kAAAAAAAAAA1"); n != mcpgate.DefaultMaxInFlightPerKey {
		t.Errorf("one key runs %d at once, not %d", n, mcpgate.DefaultMaxInFlightPerKey)
	}
}

// TestPublicURLDefaultPort guards the public URL's form: a default port
// written in it is dropped, so the resource the metadata names and the
// Origin a browser sends match what clients write.
func TestPublicURLDefaultPort(t *testing.T) {
	r := newRig(t, nil)
	g, err := mcpgate.New(mcpgate.Config{PublicURL: "https://MCP.example.org:443", Keys: r.keys, Resolve: r.arch.resolve})
	if err != nil {
		t.Fatal(err)
	}
	if g.Endpoint() != "https://mcp.example.org/mcp" {
		t.Errorf("the endpoint: %s", g.Endpoint())
	}
	h := g.Handler()
	req, _ := http.NewRequest(http.MethodPost, "https://mcp.example.org/mcp", strings.NewReader(echoCall))
	req.Header.Set("Origin", "https://mcp.example.org")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code == http.StatusForbidden {
		t.Error("the gateway's own Origin, without the default port, was refused")
	}
}

// TestRevokedKeysStayWithinBudget guards the archive's count when many
// keys with connected assistants are revoked at once: their tokens and the
// keys themselves reach the archive no more often than the pool of known
// keys allows (4 in a minute); a key the archive has refused for ten
// minutes has every approval dropped, and its tokens are refused here
// afterwards without asking the archive again.
func TestRevokedKeysStayWithinBudget(t *testing.T) {
	r := newRig(t, nil)
	var keys, ats []string
	for i := range 25 {
		k := shapedKey(100 + i)
		r.arch.accept(k)
		id, c := r.codeFor(k)
		_, tok := r.exchange(id, c, verifier)
		keys, ats = append(keys, k), append(ats, tok["access_token"].(string))
	}
	for _, k := range keys {
		r.arch.refuse(k)
	}
	base := r.arch.callCount()
	for round := range 2 {
		for i := range ats {
			r.mcpPost(ats[i], echoCall, nil)
			r.mcpPost(keys[i], echoCall, nil)
		}
		if n := r.arch.callCount() - base; n > 4 {
			t.Fatalf("round %d: 25 revoked keys reached the archive %d times in a minute, past the pool of 4", round, n)
		}
	}
	if n := r.g.FamilyCount(); n != 25 {
		t.Errorf("approvals dropped on a first refusal: %d of 25 left", n)
	}
	// Every minute for eleven minutes the assistants call again; each key
	// refused at its first and again ten minutes later is dropped.
	for range 11 {
		r.now.add(time.Minute)
		for i := range ats {
			r.mcpPost(ats[i], echoCall, nil)
		}
	}
	dropped := 25 - r.g.FamilyCount()
	if dropped < 1 {
		t.Fatalf("no approval of a key refused for ten minutes was dropped")
	}
	r.now.add(2 * time.Minute)
	before := r.arch.callCount()
	refusedHere := 0
	for _, at := range ats {
		if res, _ := r.mcpPost(at, echoCall, nil); res.StatusCode == http.StatusUnauthorized && r.arch.callCount() == before {
			refusedHere++
		}
	}
	if refusedHere < dropped {
		t.Errorf("of %d dropped approvals, %d tokens were refused without asking the archive", dropped, refusedHere)
	}
}

// TestBriefRefusalKeepsSignIns guards against signing everyone out when
// the archive refuses for a while what it accepts again later (a network
// rule set wrong, the gateway's address blocked by another client: the
// archive answers those as it answers a revoked key): refusals for less
// than ten minutes refuse the token meanwhile and drop nothing, and once
// the archive accepts the key the token and the refresh work; a success
// ends the count, so a later refusal starts it again.
func TestBriefRefusalKeepsSignIns(t *testing.T) {
	r := newRig(t, nil)
	id, c := r.codeFor(maskedKey)
	_, tok := r.exchange(id, c, verifier)
	at, rt := tok["access_token"].(string), tok["refresh_token"].(string)
	r.arch.refuse(maskedKey)
	for range 4 {
		if res, _ := r.mcpPost(at, echoCall, nil); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("a token while the archive refuses its key: %d", res.StatusCode)
		}
		r.now.add(2*time.Minute + 20*time.Second)
	}
	if n := r.g.FamilyCount(); n != 1 {
		t.Fatalf("refusals over 7 minutes dropped the approval: %d left", n)
	}
	r.arch.allow(maskedKey)
	r.now.add(time.Minute)
	if res, body := r.mcpPost(at, echoCall, nil); res.StatusCode != http.StatusOK {
		t.Errorf("the token once the archive accepts the key again: %d %s", res.StatusCode, body)
	}
	if res, m := r.refresh(id, rt); res.StatusCode != http.StatusOK {
		t.Errorf("the refresh once the archive accepts the key again: %d %v", res.StatusCode, m)
	}
	// The success ended the count: a refusal now, more than ten minutes
	// after the first one, starts it again and drops nothing.
	r.arch.refuse(maskedKey)
	r.now.add(time.Minute)
	r.mcpPost(at, echoCall, nil)
	if n := r.g.FamilyCount(); n != 1 {
		t.Errorf("a refusal after a success counted from the refusals before it: %d left", n)
	}
}

// TestLongRefusalDropsSignIns guards revocation: refusals of a key that
// span ten minutes, with no success between, drop its approvals, which
// stay dropped when the key is accepted again.
func TestLongRefusalDropsSignIns(t *testing.T) {
	r := newRig(t, nil)
	id, c := r.codeFor(maskedKey)
	_, tok := r.exchange(id, c, verifier)
	at, rt := tok["access_token"].(string), tok["refresh_token"].(string)
	r.arch.refuse(maskedKey)
	for _, step := range []time.Duration{5 * time.Minute, 5*time.Minute + time.Second, 0} {
		r.mcpPost(at, echoCall, nil)
		r.now.add(step)
	}
	if n := r.g.FamilyCount(); n != 0 {
		t.Fatalf("refusals over ten minutes left %d approvals", n)
	}
	r.arch.allow(maskedKey)
	r.now.add(2 * time.Minute)
	if res, _ := r.mcpPost(at, echoCall, nil); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("a dropped approval's token: %d", res.StatusCode)
	}
	if res, m := r.refresh(id, rt); res.StatusCode != http.StatusBadRequest || m["error"] != "invalid_grant" {
		t.Errorf("a dropped approval's refresh: %d %v", res.StatusCode, m)
	}
}

// TestArchiveFailureDropsNothing guards against a failure of the gateway's
// own (a CA file it cannot read, an archive it cannot reach) being taken
// for a refusal: the request is answered 502, the refresh 503, nothing is
// dropped or remembered as refused, and the token works once it is over.
func TestArchiveFailureDropsNothing(t *testing.T) {
	r := newRig(t, nil)
	id, c := r.codeFor(maskedKey)
	_, tok := r.exchange(id, c, verifier)
	at, rt := tok["access_token"].(string), tok["refresh_token"].(string)
	r.arch.breakDown(true)
	for range 3 {
		if res, _ := r.mcpPost(at, echoCall, nil); res.StatusCode != http.StatusBadGateway {
			t.Errorf("a token while the archive cannot be asked: %d", res.StatusCode)
		}
		r.now.add(6 * time.Minute)
	}
	if res, m := r.refresh(id, rt); res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("a refresh while the archive cannot be asked: %d %v", res.StatusCode, m)
	}
	if n := r.g.FamilyCount(); n != 1 {
		t.Errorf("failures over 18 minutes dropped the approval: %d left", n)
	}
	r.arch.breakDown(false)
	if res, _ := r.mcpPost(at, echoCall, nil); res.StatusCode != http.StatusOK {
		t.Errorf("the token once the archive answers: %d", res.StatusCode)
	}
}

// TestIPv6CountsByPrefix guards the address share: the addresses of one
// IPv6 /64 count as one, as the archive counts them, and an IPv4 address
// written as IPv6 counts as itself.
func TestIPv6CountsByPrefix(t *testing.T) {
	a, b := mcpgate.ClientAddress("[2001:db8::1]:4000"), mcpgate.ClientAddress("[2001:db8::ffff:2]:4001")
	if a != b || a != "2001:db8::/64" {
		t.Errorf("two addresses of one /64: %q %q", a, b)
	}
	if c := mcpgate.ClientAddress("[2001:db8:0:1::1]:4000"); c == a {
		t.Errorf("another /64 counts as the first: %q", c)
	}
	if v4, mapped := mcpgate.ClientAddress("192.0.2.7:80"), mcpgate.ClientAddress("[::ffff:192.0.2.7]:80"); v4 != "192.0.2.7" || mapped != v4 {
		t.Errorf("an IPv4 address: %q %q", v4, mapped)
	}
}

// TestRevocationSurvivesAFailedSave guards a revocation whose save fails:
// the approval is refused at once, the save is tried again on a later
// request, and once it works a restart does not bring the approval back.
func TestRevocationSurvivesAFailedSave(t *testing.T) {
	store := &memStore{}
	r := newRig(t, func(c *mcpgate.Config) { c.Store = store })
	id, c := r.codeFor(maskedKey)
	_, tok := r.exchange(id, c, verifier)
	old := tok["refresh_token"].(string)
	_, tok = r.refresh(id, old)
	cur := tok["refresh_token"].(string)
	store.mu.Lock()
	store.fail = true
	store.mu.Unlock()
	if res, _ := r.refresh(id, old); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("a reuse: %d", res.StatusCode)
	}
	if res, _ := r.mcpPost(tok["access_token"].(string), echoCall, nil); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("a token of the revoked approval while the save fails: %d", res.StatusCode)
	}
	store.mu.Lock()
	store.fail = false
	store.mu.Unlock()
	r.now.add(2 * time.Second)
	r.mcpPost("", echoCall, nil)
	r.restart(func(c *mcpgate.Config) { c.Store = store })
	if res, m := r.refresh(id, cur); res.StatusCode != http.StatusBadRequest {
		t.Errorf("the revoked approval after the save was retried and the gateway restarted: %d %v", res.StatusCode, m)
	}
}
