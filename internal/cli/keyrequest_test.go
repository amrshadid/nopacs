// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/cli"
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// requestCode is the code the test server answers every asker with.
const requestCode = "BCDF-GHJK"

// requestRig is a server that has key requests on for tenant lab1, the
// administrator's environment (a key that works), and the environment of a
// person who holds no key, with a contexts file of its own beside which the key
// of a request is kept.
type requestRig struct {
	*rig
	asker   map[string]string
	ctxFile string
	server  string
}

// newRequestRig serves the fake over TLS with tenant lab1 listed for requests.
func newRequestRig(t *testing.T) *requestRig {
	t.Helper()
	n := newNetworkRig(t)
	n.must("tenant", "create", "lab1")
	n.fake.AllowKeyRequests("lab1")
	env, file := ctxEnv(t)
	env[client.EnvCAFile] = n.env[client.EnvCAFile]
	return &requestRig{rig: n, asker: env, ctxFile: file, server: n.env[client.EnvServer]}
}

// runAs runs the command line with an environment, a standard input, whether
// the input and output are a terminal, and a context a test may cancel. The
// wait between two asks of the server is a millisecond.
func runAs(ctx context.Context, env map[string]string, stdin string, terminal bool, args ...string) result {
	var stdout, stderr bytes.Buffer
	e := cli.Env{
		Stdout: &stdout, Stderr: &stderr, Stdin: strings.NewReader(stdin),
		Getenv:   func(k string) string { return env[k] },
		Now:      func() time.Time { return fixedNow },
		Location: zone, WatchPause: time.Millisecond, KeyPollPause: time.Millisecond,
	}
	if terminal {
		e.Terminal = func(io.Reader, io.Writer) bool { return true }
	}
	code := cli.Run(ctx, args, e)
	return result{stdout: stdout.String(), stderr: stderr.String(), code: code}
}

// ask runs a command as the person who holds no key.
func (r *requestRig) ask(args ...string) result {
	r.t.Helper()
	return runAs(context.Background(), r.asker, "", false, args...)
}

// request makes the request of a reader on lab1 with the given extra flags.
func (r *requestRig) requestArgs(extra ...string) []string {
	return append([]string{"key", "request", "--server", r.server, "--tenant", "lab1", "--role", "reader", "--holder", "Alice Example", "--why", "reading study 17"}, extra...)
}

// requestID is the id of the only request the server holds.
func (r *requestRig) requestID() string {
	r.t.Helper()
	reqs := r.fake.KeyRequests()
	if len(reqs) != 1 {
		r.t.Fatalf("the server holds %d requests, want 1", len(reqs))
	}
	return reqs[0].GetId()
}

// keyFile is the file the request's key is kept in, for the context the
// request named by the server's host.
func (r *requestRig) keyFile(name string) string {
	return filepath.Join(filepath.Dir(r.ctxFile), name+".key")
}

// waitForRequest waits until the server holds n requests.
func (r *requestRig) waitForRequest(n int) {
	r.t.Helper()
	for range 5000 {
		if len(r.fake.KeyRequests()) >= n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	r.t.Fatalf("the server never held %d requests", n)
}

// waitForCalls waits until the server has answered n calls.
func (r *requestRig) waitForCalls(n int) {
	r.t.Helper()
	for range 5000 {
		if r.fake.Requests() >= n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	r.t.Fatalf("the server never answered %d calls", n)
}

// TestKeyRequestWholeFlow guards the journey of a person with no key: the
// request is made and its code shown, the key is kept in a file only the person
// can read and the server is sent only its fingerprint, the waiting context is
// refused by every command but the one that follows the request, the list shows
// the asker's words as claims without the code, the approval (the code typed
// in any case, with or without its dash) makes a key that works for the asker,
// and a second approval is refused.
func TestKeyRequestWholeFlow(t *testing.T) {
	r := newRequestRig(t)
	res := r.ask(r.requestArgs("--no-wait", "--context", "prod")...)
	if res.code != 0 {
		t.Fatalf("key request: %+v", res)
	}
	id := r.requestID()
	for _, want := range []string{"Request:", id, "Code", requestCode, "Tenant", "lab1, role reader", "Alice Example", "prod (waiting for approval)", "Tell the code " + requestCode} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("the request's answer lacks %q:\n%s", want, res.stdout)
		}
	}

	// The key is in a file only the person reads, and the server was sent only
	// the SHA-256 of its secret.
	path := r.keyFile("prod")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("the key file's mode is %v, want 0600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	key := strings.TrimSpace(string(raw))
	if !regexp.MustCompile(`^nopacs_` + id + `_[1-9A-HJ-NP-Za-km-z]{44}$`).MatchString(key) {
		t.Fatalf("the key file holds %q, not nopacs_<id>_<44 characters>", key)
	}
	secretPart := key[len("nopacs_"+id+"_"):]
	sent := r.fake.LastRequest(nopacsv1connect.AccessServiceRequestKeyProcedure).(*v1.RequestKeyRequest)
	if want := sha256.Sum256([]byte(secretPart)); !bytes.Equal(sent.GetHash(), want[:]) {
		t.Errorf("the hash sent is not the SHA-256 of the key's secret")
	}
	if strings.Contains(sent.String(), secretPart) || strings.Contains(res.stdout+res.stderr, secretPart) {
		t.Errorf("the secret reached the server's request or the output")
	}

	// The context waits: it is marked, and no command but the follow-up sends its key.
	if show := r.ask("context", "show", "prod"); !strings.Contains(show.stdout, "Pending") || !strings.Contains(show.stdout, "nopacs key request status") {
		t.Errorf("context show of a waiting context: %s", show.stdout)
	}
	before := r.fake.Requests()
	refused := r.ask("whoami")
	if refused.code != 5 || !strings.Contains(refused.stderr, "waiting for an administrator") || !strings.Contains(refused.stderr, "nopacs key request status --context prod") {
		t.Errorf("a command with a waiting context: %+v", refused)
	}
	if n := r.fake.Requests() - before; n != 0 {
		t.Errorf("a waiting context's key was sent %d times by another command", n)
	}
	status := r.ask("key", "request", "status")
	if status.code != 0 || !strings.Contains(status.stdout, "pending") || !strings.Contains(status.stdout, requestCode) {
		t.Errorf("status of a pending request: %+v", status)
	}
	if hdr := r.fake.AuthorizationHeaders(); hdr[len(hdr)-1] != "Bearer "+key {
		t.Errorf("the status was asked with %q, not the request's own key", hdr[len(hdr)-1])
	}

	// The administrator's list shows the asker's words as claims, never the code.
	list := r.run("key", "requests")
	for _, want := range []string{id, "lab1", "reader", "HOLDER (CLAIMED)", "Alice Example", "WHY (CLAIMED)", "reading study 17", "pending"} {
		if !strings.Contains(list.stdout, want) {
			t.Errorf("key requests lacks %q:\n%s", want, list.stdout)
		}
	}
	if strings.Contains(list.stdout+list.stderr, requestCode) {
		t.Errorf("the code is in the list: %s", list.stdout)
	}

	// Approving shows the request and its claims first, then makes the key.
	approve := r.run("key", "approve", id, "--code", "bcdfghjk", "--expires", "30d")
	if approve.code != 0 {
		t.Fatalf("approve: %+v", approve)
	}
	for _, want := range []string{"the asker's claim", "Alice Example", "Approved: key " + id, "Expires:   2026-12-17 15:00:00 +03:00"} {
		if !strings.Contains(approve.stdout, want) {
			t.Errorf("approve's answer lacks %q:\n%s", want, approve.stdout)
		}
	}
	if !strings.Contains(approve.stderr, "warning: this key will see original patient values") {
		t.Errorf("no warning for an unmasked key: %q", approve.stderr)
	}
	if strings.Contains(approve.stdout+approve.stderr, secretPart) || strings.Contains(approve.stdout+approve.stderr, requestCode) {
		t.Errorf("approve shows the secret or the code")
	}

	// The asker finishes the request, and the context works.
	done := r.ask("key", "request", "status")
	if done.code != 0 || !strings.Contains(done.stdout, "Approved: your key works now, as reader on tenant lab1") || !strings.Contains(done.stdout, "key "+id) {
		t.Errorf("status after approval: %+v", done)
	}
	who := r.ask("whoami")
	if who.code != 0 || !strings.Contains(who.stdout, "key "+id) || !strings.Contains(who.stdout, "tenant lab1") || !strings.Contains(who.stdout, "reader") {
		t.Errorf("whoami with the approved key: %+v", who)
	}
	if show := r.ask("context", "show", "prod"); strings.Contains(show.stdout, "Pending") {
		t.Errorf("the context still waits: %s", show.stdout)
	}
	if again := r.ask("key", "request", "status"); again.code != 4 || !strings.Contains(again.stderr, "no context is waiting") {
		t.Errorf("status with nothing waiting: %+v", again)
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("the key file after approval: %v %v", info, err)
	}

	// A second approval is refused by the server: the request is decided.
	second := r.run("key", "approve", id, "--code", requestCode)
	if second.code != 5 || !strings.Contains(second.stderr, "approved, not pending") {
		t.Errorf("a second approve: %+v", second)
	}
}

// TestKeyRequestWaitsForApproval guards the waiting: without --no-wait the
// command keeps asking until the administrator approves, then says the key works
// and who it is.
func TestKeyRequestWaitsForApproval(t *testing.T) {
	r := newRequestRig(t)
	var res result
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		res = runAs(context.Background(), r.asker, "", false, r.requestArgs()...)
	}()
	r.waitForRequest(1)
	r.must("key", "approve", r.requestID(), "--code", requestCode, "--role", "reader")
	wg.Wait()
	if res.code != 0 || !strings.Contains(res.stdout, "Approved: your key works now, as reader on tenant lab1") || !strings.Contains(res.stdout, "SCOPE") {
		t.Errorf("a waited request: %+v", res)
	}
	if !strings.Contains(res.stderr, "waiting for an administrator to decide") {
		t.Errorf("the wait was not announced: %q", res.stderr)
	}
	if who := r.ask("whoami"); who.code != 0 || !strings.Contains(who.stdout, "reader") {
		t.Errorf("whoami: %+v", who)
	}
}

// TestKeyRequestRefusedRemovesTheKey guards a refusal: the asker is shown the
// administrator's reason, exits 3, and the key file and the context are gone, so
// nothing is left that looks like a key.
func TestKeyRequestRefusedRemovesTheKey(t *testing.T) {
	r := newRequestRig(t)
	var res result
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		res = runAs(context.Background(), r.asker, "", false, r.requestArgs("--context", "prod")...)
	}()
	r.waitForRequest(1)
	r.must("key", "refuse", r.requestID(), "--reason", "ask your lab manager for lab2")
	wg.Wait()
	if res.code != 3 || !strings.Contains(res.stderr, "the request was refused: ask your lab manager for lab2") || !strings.Contains(res.stderr, "were removed") {
		t.Errorf("a refused request: %+v", res)
	}
	if _, err := os.Stat(r.keyFile("prod")); !os.IsNotExist(err) {
		t.Errorf("the key file is still there: %v", err)
	}
	if list := r.ask("context", "list"); strings.Contains(list.stdout, "prod") {
		t.Errorf("the context is still there: %s", list.stdout)
	}
}

// TestKeyRequestExpiredRemovesTheKey guards expiry: a request nobody decided is
// reported expired (exit 5), and the key file and the context are removed.
func TestKeyRequestExpiredRemovesTheKey(t *testing.T) {
	r := newRequestRig(t)
	var res result
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		res = runAs(context.Background(), r.asker, "", false, r.requestArgs("--context", "prod")...)
	}()
	r.waitForRequest(1)
	r.fake.ExpireKeyRequests()
	wg.Wait()
	if res.code != 5 || !strings.Contains(res.stderr, "expired") || !strings.Contains(res.stderr, "were removed") {
		t.Errorf("an expired request: %+v", res)
	}
	if _, err := os.Stat(r.keyFile("prod")); !os.IsNotExist(err) {
		t.Errorf("the key file is still there: %v", err)
	}
}

// TestKeyRequestInterruptLeavesItPending guards Ctrl-C: the wait ends with the
// signal's status and says how to ask later, and the request, the key file and
// the waiting context all stay, so the request can still be followed.
func TestKeyRequestInterruptLeavesItPending(t *testing.T) {
	r := newRequestRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	var res result
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		res = runAs(ctx, r.asker, "", false, r.requestArgs("--context", "prod")...)
	}()
	r.waitForRequest(1)
	r.waitForCalls(3) // the tenant, the request, and the first ask where it stands
	cancel()
	wg.Wait()
	if res.code != 130 || !strings.Contains(res.stderr, "stopped waiting; the request is still pending") || !strings.Contains(res.stderr, "nopacs key request status --context prod") {
		t.Errorf("an interrupted wait: %+v", res)
	}
	if _, err := os.Stat(r.keyFile("prod")); err != nil {
		t.Errorf("the key file went with the interrupt: %v", err)
	}
	if show := r.ask("context", "show", "prod"); !strings.Contains(show.stdout, "Pending") {
		t.Errorf("the context does not wait any more: %s", show.stdout)
	}
	// Followed later, the request is still pending, and approving it still works.
	r.must("key", "approve", r.requestID(), "--code", requestCode)
	if done := r.ask("key", "request", "status"); done.code != 0 || !strings.Contains(done.stdout, "Approved") {
		t.Errorf("status after the interrupt: %+v", done)
	}
}

// TestKeyRequestSlowDownIsHonored guards the server's "slow_down": the wait goes
// on after it instead of failing, and finishes when the request is approved.
func TestKeyRequestSlowDownIsHonored(t *testing.T) {
	r := newRequestRig(t)
	r.fake.FailOnceAfter(nopacsv1connect.AccessServiceKeyRequestStatusProcedure, 1, connect.CodeResourceExhausted, "slow_down: ask again in 5 seconds")
	var res result
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		res = runAs(context.Background(), r.asker, "", false, r.requestArgs()...)
	}()
	r.waitForRequest(1)
	// Let the wait ask three times: once answered, once told to slow down, once more.
	r.waitForCalls(5)
	r.must("key", "approve", r.requestID(), "--code", requestCode)
	wg.Wait()
	if res.code != 0 || !strings.Contains(res.stdout, "Approved") {
		t.Errorf("a wait that was told to slow down: %+v", res)
	}
}

// TestKeyRequestRefusesBeforeSending guards what is refused before a request is
// made: an admin role, a missing server, an existing key file or context
// without --replace (the file is left as it was), an over-long holder; none
// reaches the server, and no key file is written.
func TestKeyRequestRefusesBeforeSending(t *testing.T) {
	r := newRequestRig(t)
	sent := r.fake.Requests()
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"admin":     {r.requestArgs("--role", "admin"), "an admin is made by an admin"},
		"role":      {r.requestArgs("--role", "boss"), "is not a role"},
		"holder":    {r.requestArgs("--holder", strings.Repeat("h", 257)), "at most 256 bytes"},
		"why":       {r.requestArgs("--why", strings.Repeat("w", 501)), "at most 500 bytes"},
		"no server": {[]string{"key", "request", "--tenant", "lab1", "--role", "reader", "--holder", "x"}, "needs the server to ask"},
	} {
		res := r.ask(c.args...)
		if res.code != 2 || !strings.Contains(res.stderr, c.want) {
			t.Errorf("%s: %+v, want exit 2 with %q", name, res, c.want)
		}
	}
	if n := r.fake.Requests() - sent; n != 0 {
		t.Errorf("%d requests reached the server", n)
	}

	if res := r.ask(r.requestArgs("--no-wait", "--context", "prod")...); res.code != 0 {
		t.Fatalf("the first request: %+v", res)
	}
	keyBefore, err := os.ReadFile(r.keyFile("prod"))
	if err != nil {
		t.Fatal(err)
	}
	sent = r.fake.Requests()
	// A key file that is there, with the context gone, is refused too.
	again := r.ask(r.requestArgs("--no-wait", "--context", "prod")...)
	if again.code != 5 || !strings.Contains(again.stderr, "exists") {
		t.Errorf("a context of that name: %+v", again)
	}
	other := r.ask(r.requestArgs("--no-wait", "--context", "fresh")...)
	if other.code != 0 {
		t.Fatalf("another context: %+v", other)
	}
	if err := os.WriteFile(r.keyFile("lonely"), []byte("whatever\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lonely := r.ask(r.requestArgs("--no-wait", "--context", "lonely")...)
	if lonely.code != 8 || !strings.Contains(lonely.stderr, "--replace") {
		t.Errorf("an existing key file: %+v", lonely)
	}
	if got, _ := os.ReadFile(r.keyFile("lonely")); string(got) != "whatever\n" {
		t.Errorf("the existing key file was changed: %q", got)
	}
	if n := r.fake.Requests() - sent; n != 1 {
		t.Errorf("%d requests reached the server, want only the one for context fresh", n)
	}
	keyAfter, _ := os.ReadFile(r.keyFile("prod"))
	if !bytes.Equal(keyBefore, keyAfter) {
		t.Errorf("the first request's key file was changed")
	}
	// --replace does replace both, with a new key.
	replaced := r.ask(r.requestArgs("--no-wait", "--context", "prod", "--replace")...)
	if replaced.code != 0 {
		t.Fatalf("--replace: %+v", replaced)
	}
	if keyNew, _ := os.ReadFile(r.keyFile("prod")); bytes.Equal(keyNew, keyBefore) {
		t.Errorf("--replace kept the old key")
	}
}

// TestKeyRequestOffLooksLikeAnyRefusal guards a server that has requests off
// for the tenant: the one uniform refusal (exit 3), and no key file or context
// is left behind.
func TestKeyRequestOffLooksLikeAnyRefusal(t *testing.T) {
	r := newRequestRig(t)
	r.fake.AllowKeyRequests()
	res := r.ask(r.requestArgs("--context", "prod")...)
	if res.code != 3 || !strings.Contains(res.stderr, "the key is missing, unknown, expired or revoked") {
		t.Errorf("requests off: %+v", res)
	}
	if _, err := os.Stat(r.keyFile("prod")); !os.IsNotExist(err) {
		t.Errorf("a key file was written for a request that was refused: %v", err)
	}
	if list := r.ask("context", "list"); strings.Contains(list.stdout, "prod") {
		t.Errorf("a context was saved: %s", list.stdout)
	}
}

// TestKeyApproveRules guards the approver's side: the code must be given (on a
// terminal it is asked for), a wrong one is refused and counted, a role above
// the one asked and an unknown id are refused, a lower role is given, and
// nothing the asker wrote reaches the terminal with a control character.
func TestKeyApproveRules(t *testing.T) {
	r := newRequestRig(t)
	if res := r.ask(r.requestArgs("--no-wait", "--holder", "\x1b[31mRed Alice", "--why", "line one\nline two")...); res.code != 0 {
		t.Fatalf("request: %+v", res)
	}
	id := r.requestID()

	list := r.run("key", "requests", "--state", "all")
	if strings.ContainsRune(list.stdout, 0x1b) || strings.Contains(list.stdout, "line one\n") {
		t.Errorf("the list carries the asker's control characters: %q", list.stdout)
	}
	if res := r.run("key", "approve", id); res.code != 2 || !strings.Contains(res.stderr, "--code is required") {
		t.Errorf("approve with no code and no terminal: %+v", res)
	}
	if res := r.run("key", "approve", id, "--json"); res.code != 2 || !strings.Contains(res.stderr, "--code is required") {
		t.Errorf("approve --json with no code: %+v", res)
	}
	wrong := r.run("key", "approve", id, "--code", "ZZZZ-ZZZZ")
	if wrong.code != 5 || strings.ContainsRune(wrong.stdout, 0x1b) || !strings.Contains(wrong.stdout, "the asker's claim") {
		t.Errorf("a wrong code: %+v", wrong)
	}
	if got := r.fake.KeyRequests()[0].GetWrongCodes(); got != 1 {
		t.Errorf("the wrong code was counted %d times, want 1", got)
	}
	if res := r.run("key", "approve", id, "--code", requestCode, "--role", "writer"); res.code != 2 {
		t.Errorf("a role above the one asked: %+v", res)
	}
	if res := r.run("key", "approve", "qzzzzzzzzzzz", "--code", requestCode); res.code != 4 || !strings.Contains(res.stderr, "no key request has the id") {
		t.Errorf("an unknown id: %+v", res)
	}
	if res := r.run("key", "approve", "nopacs_"+id+"_"+strings.Repeat("S", 44), "--code", requestCode); res.code != 2 {
		t.Errorf("a whole key as the id: %+v", res)
	}

	// On a terminal the code is asked for, and an unmasked key is warned about.
	out := runAs(context.Background(), r.env, requestCode+"\n", true, "key", "approve", id, "--masked", "--holder", "Alice")
	if out.code != 0 || !strings.Contains(out.stderr, "Code the asker told you: ") || strings.Contains(out.stderr, "warning: this key will see") {
		t.Errorf("approve with the code on a prompt and --masked: %+v", out)
	}
	if !strings.Contains(out.stdout, "Alice") || !strings.Contains(out.stdout, "Masked:") {
		t.Errorf("the approved key: %s", out.stdout)
	}
}

// TestKeyRefuseRules guards "key refuse": one request or --all-pending, a reason
// always, --all-pending asking for confirmation, --tenant only with it, and the
// count of what was refused.
func TestKeyRefuseRules(t *testing.T) {
	r := newRequestRig(t)
	for range 3 {
		if res := r.ask(r.requestArgs("--no-wait", "--replace", "--context", "p")...); res.code != 0 {
			t.Fatalf("request: %+v", res)
		}
	}
	sent := r.fake.Requests()
	for name, args := range map[string][]string{
		"neither":         {"key", "refuse", "--reason", "no"},
		"both":            {"key", "refuse", "q11111111111", "--all-pending", "--reason", "no"},
		"tenant alone":    {"key", "refuse", "q11111111111", "--tenant", "lab1", "--reason", "no"},
		"empty reason":    {"key", "refuse", "q11111111111", "--reason", " "},
		"long reason":     {"key", "refuse", "q11111111111", "--reason", strings.Repeat("r", 501)},
		"no confirmation": {"key", "refuse", "--all-pending", "--reason", "closed"},
		"yes with one":    {"key", "refuse", "q11111111111", "--reason", "no", "--yes"},
	} {
		if res := r.run(args...); res.code != 2 {
			t.Errorf("%s: %+v, want exit 2", name, res)
		}
	}
	if n := r.fake.Requests() - sent; n != 0 {
		t.Errorf("%d refused usages reached the server", n)
	}
	dry := r.run("key", "refuse", "--all-pending", "--tenant", "lab1", "--reason", "closed", "--dry-run")
	if dry.code != 0 || !strings.Contains(dry.stdout, "dry run: this would refuse every pending key request for tenant lab1") {
		t.Errorf("--dry-run: %+v", dry)
	}
	if n := len(r.fake.KeyRequests()); n != 3 {
		t.Fatalf("%d requests", n)
	}
	one := r.must("key", "refuse", "q11111111111", "--reason", "wrong tenant")
	if !strings.Contains(one.stdout, "Refused key request q11111111111.") {
		t.Errorf("refuse one: %s", one.stdout)
	}
	if res := r.run("key", "refuse", "q11111111111", "--reason", "again"); res.code != 5 {
		t.Errorf("a request refused twice: %+v", res)
	}
	all := r.must("key", "refuse", "--all-pending", "--reason", "requests are closed", "--yes")
	if !strings.Contains(all.stdout, "Refused 2 pending key requests.") {
		t.Errorf("refuse all: %s", all.stdout)
	}
	if empty := r.run("key", "requests"); empty.stdout != "no key requests are pending\n" {
		t.Errorf("the list after: %q", empty.stdout)
	}
	// The asker of a refused request is shown the reason.
	if res := r.ask("key", "request", "status", "--context", "p"); res.code != 3 || !strings.Contains(res.stderr, "requests are closed") {
		t.Errorf("status of a refused request: %+v", res)
	}
}

// TestPendingContextIsNotChecked guards "context list --check": a context that
// waits for approval is shown as such, with no call to the server, because its
// key is unknown there and would count as a failed call of this computer.
func TestPendingContextIsNotChecked(t *testing.T) {
	r := newRequestRig(t)
	if res := r.ask(r.requestArgs("--no-wait", "--context", "prod")...); res.code != 0 {
		t.Fatalf("request: %+v", res)
	}
	before := len(r.fake.AuthorizationHeaders())
	res := r.ask("context", "list", "--check")
	if res.code != 1 || !strings.Contains(res.stdout, "waiting for approval") {
		t.Errorf("context list --check: %+v", res)
	}
	if got := r.fake.AuthorizationHeaders(); len(got) != before {
		t.Errorf("--check sent %d calls for a waiting context", len(got)-before)
	}
	doc := r.ask("context", "list", "--check", "--json")
	if !strings.Contains(doc.stdout, `"state": "pending"`) || !strings.Contains(doc.stdout, `"pending": true`) {
		t.Errorf("--json: %s", doc.stdout)
	}
}

// TestKeyRequestJSON guards --json: a request made with --no-wait is one
// document with the id, the code and the context, and the code goes to standard
// error as well so a person who waits can read it.
func TestKeyRequestJSON(t *testing.T) {
	r := newRequestRig(t)
	res := r.ask(r.requestArgs("--no-wait", "--json", "--context", "prod")...)
	if res.code != 0 || !strings.HasPrefix(res.stdout, "{\n  \"schemaVersion\": 2") {
		t.Fatalf("key request --json: %+v", res)
	}
	for _, want := range []string{`"state": "pending"`, `"code": "` + requestCode + `"`, `"context": "prod"`, `"id": "` + r.requestID() + `"`} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("the document lacks %s:\n%s", want, res.stdout)
		}
	}
	if !strings.Contains(res.stderr, requestCode) {
		t.Errorf("the code is not on standard error: %q", res.stderr)
	}
}
