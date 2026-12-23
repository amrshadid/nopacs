// SPDX-License-Identifier: Apache-2.0

package client_test

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"connectrpc.com/grpchealth/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/testkit"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// testKey is a made-up key for the fake; it is not a real credential.
const testKey = "nopacs_testtesttest_" + "abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqr"

// env returns an environment reader over a map.
func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// listTenants is the call the tests make: the simplest one that needs no setup.
func listTenants(c *client.Client) (*v1.ListTenantsResponse, error) {
	return client.Call(context.Background(), c, "tenant list", func(ctx context.Context) (*v1.ListTenantsResponse, error) {
		return c.Tenants.ListTenants(ctx, &v1.ListTenantsRequest{})
	})
}

// TestLocalSocketCall guards the default transport: a call over the unix
// socket with HTTP/2 without TLS reaches the server, sends no key, and an
// error answer carries its kind, the server's message and the request id.
func TestLocalSocketCall(t *testing.T) {
	fake := fakeserver.New()
	fake.AddTenant(&v1.Tenant{Name: "lab1"})
	dir := fake.ServeUnix(t)
	c, err := client.New(client.Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	res, err := listTenants(c)
	if err != nil || len(res.GetTenants()) != 1 {
		t.Fatalf("ListTenants = %v, %v", res, err)
	}
	if h := fake.AuthorizationHeaders(); len(h) != 1 || h[0] != "" {
		t.Errorf("Authorization headers on the socket = %q, want one empty", h)
	}

	_, err = client.Call(context.Background(), c, "tenant show", func(ctx context.Context) (*v1.GetTenantResponse, error) {
		return c.Tenants.GetTenant(ctx, &v1.GetTenantRequest{Name: "nope"})
	})
	var ce *client.CallError
	if !errors.As(err, &ce) {
		t.Fatalf("error %v is not a CallError", err)
	}
	if fault.KindOf(err) != fault.NotFound || ce.RequestID != "req-000002" {
		t.Errorf("kind %v, request id %q", fault.KindOf(err), ce.RequestID)
	}
	if want := "tenant show: no tenant has that name (request id req-000002)"; err.Error() != want {
		t.Errorf("message %q, want %q", err.Error(), want)
	}
}

// TestNetworkSendsTheKeyOverTLS guards the network transport: TLS on loopback
// with a certificate the client trusts, the key from the environment sent as a
// bearer token, and a wrong key answered as unauthenticated with a request id.
func TestNetworkSendsTheKeyOverTLS(t *testing.T) {
	fake := fakeserver.New()
	fake.RequireKey = testKey
	addr := fake.ServeTLS(t)
	ca := caFile(t, fake)
	c, err := client.New(client.Config{Server: addr, CAFile: ca, Getenv: env(map[string]string{client.EnvKey: testKey})})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := listTenants(c); err != nil {
		t.Fatal(err)
	}
	if h := fake.AuthorizationHeaders(); len(h) != 1 || h[0] != "Bearer "+testKey {
		t.Errorf("Authorization headers = %q", h)
	}

	bad, err := client.New(client.Config{Server: addr, CAFile: ca, Getenv: env(map[string]string{client.EnvKey: "wrong"})})
	if err != nil {
		t.Fatal(err)
	}
	defer bad.Close()
	_, err = listTenants(bad)
	if fault.KindOf(err) != fault.Unauthenticated || !strings.Contains(err.Error(), "request id req-") {
		t.Errorf("wrong key: kind %v, error %v", fault.KindOf(err), err)
	}
	if strings.Contains(err.Error(), "wrong") && strings.Contains(err.Error(), "Bearer") {
		t.Errorf("the error shows the key: %v", err)
	}
}

// TestRepeatedReadsHeader guards WithRepeatedReads: a call on a context it
// marked carries Nopacs-Refresh: 1, and a call on any other carries none, so
// only the interactive program's calls ask the server to fold their reads.
func TestRepeatedReadsHeader(t *testing.T) {
	fake := fakeserver.New()
	c, err := client.New(client.Config{DataDir: fake.ServeUnix(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Tenants.ListTenants(client.WithRepeatedReads(context.Background()), &v1.ListTenantsRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := listTenants(c); err != nil {
		t.Fatal(err)
	}
	if h := fake.RefreshHeaders(); len(h) != 2 || h[0] != "1" || h[1] != "" {
		t.Errorf("Nopacs-Refresh headers = %q, want [1 \"\"]", h)
	}
}

// TestUntrustedCertificateIsRefused guards the TLS check: a server whose
// certificate the system does not trust is refused with a line that says so,
// and the key is not sent to it.
func TestUntrustedCertificateIsRefused(t *testing.T) {
	fake := fakeserver.New()
	addr := fake.ServeTLS(t)
	c, err := client.New(client.Config{Server: addr, Getenv: env(map[string]string{client.EnvKey: testKey})})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, err = listTenants(c)
	if err == nil || !strings.Contains(err.Error(), "its certificate is not trusted by this system (signed by an unknown authority)") {
		t.Fatalf("error = %v", err)
	}
	if fake.Requests() != 0 {
		t.Errorf("the server saw %d requests, want none", fake.Requests())
	}
}

// TestLoopbackHTTPWorks guards the one place plain http is allowed: a loopback
// address.
func TestLoopbackHTTPWorks(t *testing.T) {
	fake := fakeserver.New()
	fake.RequireKey = testKey
	addr := fake.ServeHTTP(t)
	c, err := client.New(client.Config{Server: addr, Getenv: env(map[string]string{client.EnvKey: testKey})})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := listTenants(c); err != nil {
		t.Fatal(err)
	}
}

// TestServerAddressRules guards ParseServer: https anywhere, http only for
// loopback, nothing else, and no credentials in the address; and that no
// message quotes the credentials it refused.
func TestServerAddressRules(t *testing.T) {
	ok := []string{"https://example.org", "https://example.org:8443/", "http://localhost:8080", "http://127.0.0.1:1", "http://[::1]:9", "http://127.9.9.9"}
	for _, a := range ok {
		if _, err := client.ParseServer(a); err != nil {
			t.Errorf("ParseServer(%q) = %v, want accepted", a, err)
		}
	}
	bad := map[string]string{
		"http://example.org":                  "http is allowed only for a loopback host",
		"http://10.0.0.5":                     "http is allowed only for a loopback host",
		"http://localhost.example.org":        "http is allowed only for a loopback host",
		"ftp://example.org":                   "must start with https://",
		"example.org:8443":                    "not a URL",
		"example://host":                      "must start with https://",
		"":                                    "not a URL",
		"https://":                            "not a URL",
		"https://user:hunter2@example.org":    "must not hold a user name or password",
		"https://example.org?token=hunter2":   "must not have a query",
		"https://example.org/#hunter2":        "must not have a query or a fragment",
		"http://exa mple.org/hunter2":         "not a URL",
		"https://%zz:hunter2@example.org/bad": "not a URL",
	}
	for a, want := range bad {
		_, err := client.ParseServer(a)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ParseServer(%q) = %v, want an error containing %q", a, err, want)
			continue
		}
		if fault.KindOf(err) != fault.Invalid {
			t.Errorf("ParseServer(%q): kind %v, want invalid", a, fault.KindOf(err))
		}
		if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("ParseServer(%q) quotes the credentials: %v", a, err)
		}
	}
}

// TestReadKey guards where a key comes from and that no message shows it: the
// file wins over the environment, whitespace around the key is dropped, and an
// empty, huge or non-printable key is refused with a message that names the
// source and not the content.
func TestReadKey(t *testing.T) {
	dir := t.TempDir()
	write := func(_, content string) string { return fakeserver.PrivateFile(t, content) }
	if k, err := client.ReadKey("", env(map[string]string{client.EnvKey: " " + testKey + "\n"})); err != nil || k != testKey {
		t.Errorf("from the environment: %q, %v", k, err)
	}
	if k, err := client.ReadKey(write("k", testKey+"\n"), env(map[string]string{client.EnvKey: "other"})); err != nil || k != testKey {
		t.Errorf("from the file: %q, %v", k, err)
	}
	// Windows PowerShell 5.1 saves "> file" as UTF-16LE with a byte order
	// mark, and Notepad may put a UTF-8 mark first: the same key either way.
	utf16le := "\xff\xfe"
	for _, c := range []byte(testKey + "\r\n") {
		utf16le += string([]byte{c, 0})
	}
	for name, content := range map[string]string{"UTF-16LE": utf16le, "UTF-8 mark": "\xef\xbb\xbf" + testKey + "\n"} {
		if k, err := client.ReadKey(write("k", content), env(nil)); err != nil || k != testKey {
			t.Errorf("a key file saved as %s: %q, %v", name, k, err)
		}
	}
	widePath := filepath.Join(dir, "wide")
	if err := os.WriteFile(widePath, []byte(testKey), 0o644); err != nil { //nolint:gosec // G306: the mode is the point of the test.
		t.Fatal(err)
	}
	testkit.WidenFile(t, widePath)
	cases := map[string]struct {
		file string
		env  string
		want string
	}{
		"unset":       {"", "", "no key: set NOPACS_KEY or pass --key-file PATH"},
		"empty file":  {write("empty", "\n"), "", "no key"},
		"missing":     {filepath.Join(dir, "missing"), "", "cannot read the key file"},
		"huge":        {write("huge", strings.Repeat("secretsecret", 200)), "", "larger than a key can be"},
		"others read": {widePath, "", "make it private to"},
		"has space":   {"", "secret value", "holds characters a key does not have"},
		"control":     {"", "secret\x07value", "holds characters a key does not have"},
	}
	for name, c := range cases {
		_, err := client.ReadKey(c.file, env(map[string]string{client.EnvKey: c.env}))
		// The message is what a person is shown; the error's own text also
		// carries the cause, which is for the log.
		if err == nil || !strings.Contains(fault.Message(err), c.want) {
			t.Errorf("%s: error %v, want %q", name, err, c.want)
			continue
		}
		for _, content := range []string{"secretsecret", "secret value", "abcdefghijkl", "\x07"} {
			if strings.Contains(fault.Message(err), content) {
				t.Errorf("%s: the message shows key content %q: %v", name, content, err)
			}
		}
	}
}

// TestNewNeedsOneWayToReach guards the choice of transport: both a data
// directory and a server, or neither, is a usage error.
func TestNewNeedsOneWayToReach(t *testing.T) {
	for name, cfg := range map[string]client.Config{
		"neither": {},
		"both":    {DataDir: "/x", Server: "https://example.org"},
	} {
		_, err := client.New(cfg)
		if fault.KindOf(err) != fault.Invalid {
			t.Errorf("%s: error %v, want invalid", name, err)
		}
	}
	if _, err := client.New(client.Config{Server: "https://example.org", Getenv: env(nil)}); fault.KindOf(err) != fault.Invalid {
		t.Errorf("a server with no key: %v, want invalid", err)
	}
	if _, err := client.New(client.Config{DataDir: "/x", Timeout: -time.Second}); fault.KindOf(err) != fault.Invalid {
		t.Errorf("a negative timeout: %v, want invalid", err)
	}
}

// TestUnreachableSocket guards the message when nothing listens: it names the
// socket and is a failure, not a usage error.
func TestUnreachableSocket(t *testing.T) {
	dir := t.TempDir()
	c, err := client.New(client.Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, err = listTenants(c)
	want := "cannot reach the server at " + client.SocketPath(dir)
	if err == nil || !strings.Contains(err.Error(), want) || fault.KindOf(err) != fault.Unavailable {
		t.Errorf("error %v (kind %v), want %q", err, fault.KindOf(err), want)
	}
	// The line says what to check: whether the server runs on this data
	// directory, and the command that starts it.
	if hint := "is nopacs-server serve running with this data directory? (nopacs-server serve --data-dir " + dir + ")"; err == nil || !strings.Contains(err.Error(), hint) {
		t.Errorf("error %v lacks the hint %q", err, hint)
	}
}

// TestDeadline guards the per-call deadline: a server that does not answer in
// time is reported with the timeout and the flag that changes it.
func TestDeadline(t *testing.T) {
	fake := fakeserver.New()
	fake.Delay = 2 * time.Second
	dir := fake.ServeUnix(t)
	c, err := client.New(client.Config{DataDir: dir, Timeout: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, err = listTenants(c)
	if err == nil || !strings.Contains(err.Error(), "no answer from") || !strings.Contains(err.Error(), "--timeout") {
		t.Errorf("error = %v", err)
	}
}

// TestForcedCodes guards the mapping of every code the contract names, through
// the real transport: the kind each gets, and the request id in the message.
func TestForcedCodes(t *testing.T) {
	cases := map[connect.Code]fault.Kind{
		connect.CodeInvalidArgument:    fault.Invalid,
		connect.CodeUnauthenticated:    fault.Unauthenticated,
		connect.CodePermissionDenied:   fault.Denied,
		connect.CodeNotFound:           fault.NotFound,
		connect.CodeAlreadyExists:      fault.Conflict,
		connect.CodeUnavailable:        fault.Unavailable,
		connect.CodeInternal:           fault.Internal,
		connect.CodeResourceExhausted:  fault.Exhausted,
		connect.CodeFailedPrecondition: fault.Precondition,
		connect.CodeOutOfRange:         fault.OutOfRange,
	}
	for code, kind := range cases {
		fake := fakeserver.New()
		fake.FailWith(nopacsv1connect.TenantServiceListTenantsProcedure, code, "forced")
		dir := fake.ServeUnix(t)
		c, err := client.New(client.Config{DataDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		_, err = listTenants(c)
		c.Close()
		if fault.KindOf(err) != kind || !strings.Contains(err.Error(), "forced (request id req-000001)") {
			t.Errorf("%v: kind %v, error %v; want kind %v with the request id", code, fault.KindOf(err), err, kind)
		}
	}
}

// caFile writes the fake's certificate as a PEM file and returns its path.
func caFile(t *testing.T, fake *fakeserver.Server) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, fake.CertPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestCAFile guards --ca-file at the client: the server's own certificate,
// trusted through the file, works; the system's store (no file) refuses it; a
// file that is not certificates, or a missing one, is a usage error that names
// the file and not its content; a file with another server's certificate is
// refused as an untrusted one, saying which file did not trust it; and the
// file has no effect on the local socket.
func TestCAFile(t *testing.T) {
	fake := fakeserver.New()
	addr := fake.ServeTLS(t)
	keyEnv := env(map[string]string{client.EnvKey: testKey})
	try := func(ca string) error {
		c, err := client.New(client.Config{Server: addr, CAFile: ca, Getenv: keyEnv})
		if err != nil {
			return err
		}
		defer c.Close()
		_, err = listTenants(c)
		return err
	}
	if err := try(caFile(t, fake)); err != nil {
		t.Errorf("trusted through the file: %v", err)
	}
	if err := try(""); err == nil || !strings.Contains(err.Error(), "not trusted by this system") {
		t.Errorf("without the file: %v", err)
	}

	dir := t.TempDir()
	garbage := filepath.Join(dir, "garbage.pem")
	if err := os.WriteFile(garbage, []byte("-----BEGIN CERTIFICATE-----\nnot-a-certificate-SECRETWORD\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	huge := filepath.Join(dir, "huge.pem")
	if err := os.WriteFile(huge, make([]byte, 2<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ path, want string }{
		"no certificate": {garbage, "holds no certificate in PEM form"},
		"missing":        {filepath.Join(dir, "none.pem"), "cannot read the CA file"},
		"huge":           {huge, "is larger than a file of certificates can be"},
	} {
		err := try(c.path)
		if fault.KindOf(err) != fault.Invalid || err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), c.path) || strings.Contains(err.Error(), "SECRETWORD") {
			t.Errorf("%s: %v (kind %v), want invalid naming the file with %q", name, err, fault.KindOf(err), c.want)
		}
	}

	other := fakeserver.New()
	other.ServeTLS(t)
	wrong := caFile(t, other)
	if err := try(wrong); err == nil || !strings.Contains(err.Error(), "not trusted by the CA file "+wrong) {
		t.Errorf("another server's certificate: %v", err)
	}

	// The local socket never reads the file.
	dirLocal := fakeserver.New().ServeUnix(t)
	c, err := client.New(client.Config{DataDir: dirLocal, CAFile: filepath.Join(dir, "none.pem")})
	if err != nil {
		t.Fatalf("a CA file with the local socket: %v", err)
	}
	defer c.Close()
	if _, err := listTenants(c); err != nil {
		t.Errorf("call on the local socket: %v", err)
	}
}

// TestTLSOneOneIsRefused guards the floor of TLS 1.2: a server that offers
// nothing newer than TLS 1.1 is refused, and no request reaches it. The server
// states its minimum version itself, so Go's own default floor for servers
// does not stand in for the client's.
func TestTLSOneOneIsRefused(t *testing.T) {
	old := fakeserver.New()
	addr := old.ServeTLSVersions(t, tls.VersionTLS10, tls.VersionTLS11)
	c, err := client.New(client.Config{Server: addr, CAFile: caFile(t, old), Getenv: env(map[string]string{client.EnvKey: testKey})})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, err = listTenants(c)
	// The reason must be the handshake's: a client that allowed TLS 1.1 would
	// finish the handshake and fail later, on HTTP/2's own rule, with another
	// message, so the text is what tells the two apart.
	if err == nil || fault.KindOf(err) != fault.Unavailable || !strings.Contains(err.Error(), "tls: protocol version not supported") {
		t.Fatalf("a TLS 1.1 server was accepted, or refused for another reason: %v", err)
	}
	if old.Requests() != 0 {
		t.Errorf("%d requests reached a TLS 1.1 server", old.Requests())
	}
	// The same client reaches a server that offers TLS 1.2 only.
	ok := fakeserver.New()
	addr = ok.ServeTLSVersions(t, tls.VersionTLS12, tls.VersionTLS12)
	c2, err := client.New(client.Config{Server: addr, CAFile: caFile(t, ok), Getenv: env(map[string]string{client.EnvKey: testKey})})
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	if _, err := listTenants(c2); err != nil {
		t.Errorf("a TLS 1.2 server was refused: %v", err)
	}
}

// TestHealthSendsNoKey guards the health call of a client that holds a key: it
// reaches the server's health service, reports serving and then not serving,
// and the request carries no Authorization header, so a key goes only where a
// call needs it. It also guards the key-less client: it asks the health
// service and is refused for any other call before it leaves the machine.
func TestHealthSendsNoKey(t *testing.T) {
	fake := fakeserver.New()
	fake.RequireKey = testKey
	addr := fake.ServeHTTP(t)
	c, err := client.New(client.Config{Server: addr, Getenv: env(map[string]string{client.EnvKey: testKey})})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if st, err := c.Health(context.Background(), ""); err != nil || st != grpchealth.StatusServing {
		t.Fatalf("Health = %v, %v; want serving", st, err)
	}
	fake.SetHealth(grpchealth.StatusNotServing)
	if st, err := c.Health(context.Background(), ""); err != nil || st != grpchealth.StatusNotServing {
		t.Fatalf("Health = %v, %v; want not serving", st, err)
	}
	for _, h := range fake.HealthAuthorizationHeaders() {
		if h != "" {
			t.Errorf("the health call carried %q", h)
		}
	}
	if len(fake.HealthAuthorizationHeaders()) != 2 {
		t.Errorf("health calls seen = %d, want 2", len(fake.HealthAuthorizationHeaders()))
	}
	// A client made without a key needs none to be made, and sends none.
	k, err := client.New(client.Config{Server: addr, WithoutKey: true, Getenv: env(nil)})
	if err != nil {
		t.Fatalf("a client without a key: %v", err)
	}
	defer k.Close()
	if _, err := listTenants(k); fault.KindOf(err) != fault.Unauthenticated {
		t.Errorf("a call without a key: %v, want unauthenticated", err)
	}
}

// TestLongDataDirNamesTheCause guards the message for a data directory whose
// socket path no system accepts: it names the path, its length and the
// remedy, not the "invalid argument" a connect would give.
func TestLongDataDirNamesTheCause(t *testing.T) {
	_, err := client.New(client.Config{DataDir: "/" + strings.Repeat("d", 120)})
	if err == nil || !strings.Contains(err.Error(), "a system accepts; use a data directory with a shorter path") {
		t.Fatalf("a long data directory: %v", err)
	}
}

// TestCutStreamIsUnavailable guards how a stream that ended inside a message
// is classed: the connection was cut, which a retry may mend (unavailable,
// exit 9), not an internal error of the protocol (exit 1) that a script gives
// up on. A download once failed so under a loaded machine, though the next
// attempt would have read the file.
func TestCutStreamIsUnavailable(t *testing.T) {
	c, err := client.New(client.Config{DataDir: "/x"})
	if err != nil {
		t.Fatal(err)
	}
	wrapped := connect.Errorf(connect.CodeInternal, "protocol error: incomplete envelope: %s", io.ErrUnexpectedEOF).WithCause(io.ErrUnexpectedEOF)
	got := c.StreamError(context.Background(), "download", wrapped)
	if fault.KindOf(got) != fault.Unavailable || !strings.Contains(got.Error(), "ended before the answer was whole") {
		t.Errorf("a cut stream: kind %v, %v", fault.KindOf(got), got)
	}
}

// TestDownloadHeaderMarksEveryKindOfRead guards WithDownload: a stream call,
// the plain HTTP retrieve of an instance and the DICOMweb retrieve of one on
// a context it marked carry Nopacs-Download with the download's id, and the
// same calls on any other context carry none.
func TestDownloadHeaderMarksEveryKindOfRead(t *testing.T) {
	fake := fakeserver.New()
	fake.AddTenant(&v1.Tenant{Name: "lab1"})
	c, err := client.New(client.Config{DataDir: fake.ServeUnix(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	reads := func(ctx context.Context) {
		t.Helper()
		if _, err := c.Tenants.ListTenants(ctx, &v1.ListTenantsRequest{}); err != nil {
			t.Fatal(err)
		}
		for _, open := range []func() (*http.Response, error){
			func() (*http.Response, error) { return c.OpenInstance(ctx, "lab1", "p", "s", "r", "1.2.3", 0, "") },
			func() (*http.Response, error) {
				return c.OpenWADOInstance(ctx, "lab1", "1.2", "1.3", "1.4", "application/dicom")
			},
		} {
			res, err := open()
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
		}
	}
	reads(client.WithDownload(context.Background(), "dl-test-1"))
	reads(context.Background())
	seen := fake.SeenRequests()
	if len(seen) != 6 {
		t.Fatalf("%d requests seen, want 6", len(seen))
	}
	for i, s := range seen {
		want := ""
		if i < 3 {
			want = "dl-test-1"
		}
		if got := s.Header.Get(client.DownloadHeader); got != want {
			t.Errorf("request %d (%s) carries %q, want %q", i, s.URL, got, want)
		}
	}
}

// TestClientRunHeader guards Config.ClientRun: every call of a client made
// with one carries it as Nopacs-Client-Run, a client made without one sends
// none, and New refuses a run the server would refuse (empty is none; past
// 128 bytes, or not printable ASCII, is invalid) before any call.
func TestClientRunHeader(t *testing.T) {
	fake := fakeserver.New()
	dir := fake.ServeUnix(t)
	for _, run := range []string{"session 7", ""} {
		c, err := client.New(client.Config{DataDir: dir, ClientRun: run})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := listTenants(c); err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	if h := fake.ClientRuns(); len(h) != 2 || h[0] != "session 7" || h[1] != "" {
		t.Errorf("Nopacs-Client-Run headers = %q, want [\"session 7\" \"\"]", h)
	}
	for _, bad := range []string{strings.Repeat("r", 129), "s\u00e9ance", "a\tb"} {
		if _, err := client.New(client.Config{DataDir: dir, ClientRun: bad}); fault.KindOf(err) != fault.Invalid {
			t.Errorf("a client run %q: %v, want it refused as invalid", bad, err)
		}
	}
}
