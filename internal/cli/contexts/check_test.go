// SPDX-License-Identifier: Apache-2.0

package contexts

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// writeKey writes a private key file with a key-shaped content and returns its path.
func writeKey(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(p, []byte("some-key-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestCheckMissingClientCertificateIsKeyRefused guards the state of a context
// whose TLS client certificate file cannot be read: the health call is made
// without any client certificate (the server requires none for it), so the
// server is found serving, and the unreadable certificate is reported as a
// refused key with its reason, not as a server that is down.
func TestCheckMissingClientCertificateIsKeyRefused(t *testing.T) {
	fake := fakeserver.New()
	addr := fake.ServeTLS(t)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, fake.CertPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	var probe client.Config
	dial := func(cfg client.Config) (*client.Client, error) {
		if cfg.WithoutKey {
			probe = cfg
		}
		return client.New(cfg)
	}
	res := Check(context.Background(), dial, client.Config{
		Server: addr, KeyFile: writeKey(t), CAFile: ca,
		ClientCert: "/nonexistent/client.pem", ClientKey: "/nonexistent/client.key",
	}, "test")
	if res.State != StateKeyRefused || !strings.Contains(res.Reason, "client certificate") {
		t.Fatalf("state = %q, reason = %q; want key_refused naming the client certificate", res.State, res.Reason)
	}
	if probe.ClientCert != "" || probe.ClientKey != "" {
		t.Errorf("the health probe was given a client certificate: %+v", probe)
	}
}

// TestCheckHasOneDeadline guards the time of a check: the configuration's
// timeout starts before the first client is made and bounds the calls
// together, so a slow client and a server that does not answer end the check
// at the timeout, not at the timeout plus the time the client took.
func TestCheckHasOneDeadline(t *testing.T) {
	fake := fakeserver.New()
	fake.Delay = 5 * time.Second
	addr := fake.ServeHTTP(t)
	dial := func(cfg client.Config) (*client.Client, error) {
		time.Sleep(1500 * time.Millisecond)
		return client.New(cfg)
	}
	start := time.Now()
	res := Check(context.Background(), dial, client.Config{Server: addr, KeyFile: writeKey(t), Timeout: time.Second}, "test")
	// Making the client outlasts the timeout: with one deadline the health
	// call starts already late and the check ends near 1.5s; a deadline
	// started after the client was made ends near 2.5s. The bound sits
	// between, with room for a loaded runner (a 200ms margin was once too
	// small).
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the check took %v with a timeout of 1s", took)
	}
	if res.State != StateDown || !strings.Contains(res.Reason, "no answer") {
		t.Errorf("state = %q, reason = %q; want down with no answer", res.State, res.Reason)
	}
}

// TestCheckWordsAServerWithoutTheHealthService guards the reasons of a health
// call that got an answer which is not the health service's: a 404 (no such
// service) and a 401 (a proxy asking for a key) are said plainly and are down,
// never up.
func TestCheckWordsAServerWithoutTheHealthService(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   string
	}{
		{"no health service", http.StatusNotFound, "the server has no health service"},
		{"refused", http.StatusUnauthorized, "the server refused the health call"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()
			res := Check(context.Background(), client.New, client.Config{Server: srv.URL, KeyFile: writeKey(t)}, "test")
			if res.State != StateDown || !strings.Contains(res.Reason, tc.want) {
				t.Errorf("state = %q, reason = %q; want down containing %q", res.State, res.Reason, tc.want)
			}
		})
	}
}
