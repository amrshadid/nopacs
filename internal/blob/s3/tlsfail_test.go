// SPDX-License-Identifier: Apache-2.0

package s3

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// testCA is an authority that issues the certificates of a TLS test server.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

// newTestCA makes an authority valid from an hour ago for a day.
func newTestCA(t *testing.T) *testCA {
	t.Helper()
	return newTestCAValid(t, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour))
}

// newTestCAValid makes an authority valid from notBefore to notAfter.
func newTestCAValid(t *testing.T, notBefore, notAfter time.Time) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test authority"},
		NotBefore: notBefore, NotAfter: notAfter,
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &testCA{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// leaf issues a server certificate for names and ips, valid from notBefore
// to notAfter.
func (ca *testCA) leaf(t *testing.T, names []string, ips []net.IP, notBefore, notAfter time.Time) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "storage"},
		NotBefore: notBefore, NotAfter: notAfter, DNSNames: names, IPAddresses: ips,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// tlsServer starts a server that answers every request with 200 over TLS
// with cert, and returns its URL and a count of the handshakes it began.
func tlsServer(t *testing.T, cert tls.Certificate) (string, *atomic.Int32) {
	t.Helper()
	var hellos atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert},
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			hellos.Add(1)
			return nil, nil
		}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.URL, &hellos
}

// plainServer starts a server that answers in plain HTTP, and returns its
// URL with the scheme https, as an endpoint misconfigured that way reads,
// and a count of the connections made to it.
func plainServer(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	var conns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	return "https" + strings.TrimPrefix(srv.URL, "http"), &conns
}

// untrusted is the reason for a certificate of an authority the process
// does not trust: macOS's verifier words it in an error of no type of its
// own, which reads "not trusted by this system".
func untrusted() string {
	if runtime.GOOS == "darwin" {
		return "the storage's TLS certificate is not trusted by this system"
	}
	return "the storage's TLS certificate is not trusted (signed by an unknown authority)"
}

// openTLS opens a store at endpoint, trusting bundle, and returns Open's
// error.
func openTLS(endpoint string, bundle []byte) error {
	cfg := Config{
		Endpoint: endpoint, Region: "us-east-1", Bucket: fakeBucket, PathStyle: true,
		AccessKeyID: NewSecret(fakeKey), SecretAccessKey: NewSecret(fakeSecret), AllowAddress: allowAll, CABundle: bundle,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := Open(ctx, cfg)
	if err == nil {
		_ = s.Close()
	}
	return err
}

// noSecretIn fails the test when err shows a credential, a query or the
// server's own words.
func noSecretIn(t *testing.T, what string, err error) {
	t.Helper()
	for _, text := range []string{err.Error(), fault.Message(err)} {
		for _, f := range []string{fakeKey, fakeSecret, "?", "x-id=", "X-Amz", "secret-server-words"} {
			if strings.Contains(text, f) {
				t.Errorf("%s: the error shows %q: %q", what, f, text)
			}
		}
	}
}

// TestTLSFailuresSayWhy guards the wording of a failed TLS handshake with
// the storage: an authority the process does not trust, a certificate for
// another name, an expired one, one under an expired authority and a server
// that answers in plain HTTP each give their own reason, Unavailable and of
// the class ErrTLSFailed, with no credential or query in it, tried once,
// where each once read "the storage could not be reached" after three
// attempts. The wrong name lists the certificate's names and the name asked
// for, which is what an operator compares; an expired authority is not
// called the server's certificate, which renewing would not mend.
func TestTLSFailuresSayWhy(t *testing.T) {
	t.Setenv(certFileEnv, "")
	ca := newTestCA(t)
	now := time.Now()
	local := []net.IP{net.IPv4(127, 0, 0, 1)}
	expiredCA := newTestCAValid(t, time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC), time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	for _, c := range []struct {
		name, want string
		cert       tls.Certificate
		trust      bool
		ca         *testCA // the authority trusted; nil is ca
		plain      bool    // a plain HTTP server behind https://
	}{
		{"unknown authority", untrusted(),
			ca.leaf(t, nil, local, now.Add(-time.Hour), now.Add(time.Hour)), false, nil, false},
		{"wrong name", "the storage's TLS certificate is for another name (it names s3.other.test, not 127.0.0.1)",
			ca.leaf(t, []string{"s3.other.test"}, nil, now.Add(-time.Hour), now.Add(time.Hour)), true, nil, false},
		{"expired", "the storage's TLS certificate expired at 2026-01-02T03:04:05Z",
			ca.leaf(t, nil, local, time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC), time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)), true, nil, false},
		{"expired authority", "a certificate of the storage's TLS chain (an authority) expired at 2026-01-02T03:04:05Z",
			expiredCA.leaf(t, nil, local, now.Add(-time.Hour), now.Add(time.Hour)), true, expiredCA, false},
		{"plain http", "the storage did not answer in TLS (the endpoint may be plain http)",
			tls.Certificate{}, true, nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var bundle []byte
			if c.trust {
				bundle = ca.pem
				if c.ca != nil {
					bundle = c.ca.pem
				}
			}
			var url string
			var hellos *atomic.Int32
			if c.plain {
				url, hellos = plainServer(t)
			} else {
				url, hellos = tlsServer(t, c.cert)
			}
			err := openTLS(url, bundle)
			if err == nil {
				t.Fatal("Open succeeded")
			}
			if n := hellos.Load(); n != 1 {
				t.Errorf("%d connections, want 1: a refused handshake is not tried again", n)
			}
			msg := fault.Message(err)
			if !strings.HasSuffix(msg, "failed: "+c.want) {
				t.Errorf("message %q, want it to end with %q", msg, c.want)
			}
			if strings.Contains(err.Error(), "could not be reached") {
				t.Errorf("still reads as unreachable: %q", err.Error())
			}
			if k := fault.KindOf(err); k != fault.Unavailable {
				t.Errorf("kind %v, want Unavailable", k)
			}
			if !errors.Is(err, ErrTLSFailed) {
				t.Errorf("ErrTLSFailed is not in the chain of %v", err)
			}
			noSecretIn(t, c.name, err)
		})
	}
}

// TestUnreadableCertFileNamed guards the case of a private authority given
// through SSL_CERT_FILE that this process cannot read (copied in as another
// user, mode 600): Go's root loader skips it without a word, so the
// handshake only fails as an unknown authority. The message names the file,
// the user it was read as and that it is read once per process, and says
// "holds no PEM certificate" for a readable file that has none. On macOS,
// where Go never reads the file, the message does not name it. Skipped on
// Windows, which has no mode bits, and as root, whom a mode does not stop.
func TestUnreadableCertFileNamed(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a mode of 000 stops no one here")
	}
	ca := newTestCA(t)
	url, _ := tlsServer(t, ca.leaf(t, nil, []net.IP{net.IPv4(127, 0, 0, 1)}, time.Now().Add(-time.Hour), time.Now().Add(time.Hour)))
	dir := t.TempDir()
	unreadable := filepath.Join(dir, "storage-ca.crt")
	if err := os.WriteFile(unreadable, ca.pem, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatal(err)
	}
	t.Setenv(certFileEnv, unreadable)
	hint := "; SSL_CERT_FILE " + unreadable + " cannot be read by user " +
		strconv.Itoa(os.Geteuid()) + ": permission denied (read once per process; restart after changing it)"
	if got := certFileProblem("linux"); got != hint {
		t.Errorf("certFileProblem = %q, want %q", got, hint)
	}
	if got := certFileProblem("darwin"); got != "" {
		t.Errorf("certFileProblem on macOS = %q, want nothing: Go does not read the file there", got)
	}
	want := untrusted()
	if runtime.GOOS != "darwin" {
		want += hint
	}
	err := openTLS(url, nil)
	if msg := fault.Message(err); !strings.HasSuffix(msg, want) {
		t.Errorf("message %q, want it to end with %q", msg, want)
	}
	noSecretIn(t, "unreadable SSL_CERT_FILE", err)

	empty := filepath.Join(dir, "empty.crt")
	if err := os.WriteFile(empty, []byte("not a certificate\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(certFileEnv, empty)
	if got, want := certFileProblem("linux"), "; SSL_CERT_FILE "+empty+" holds no PEM certificate"+certFileRead; got != want {
		t.Errorf("certFileProblem = %q, want %q", got, want)
	}

	readable := filepath.Join(dir, "other-ca.crt")
	if err := os.WriteFile(readable, newTestCA(t).pem, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(certFileEnv, readable)
	if got := certFileProblem("linux"); got != "" {
		t.Errorf("certFileProblem = %q, want nothing for a readable file", got)
	}
	err = openTLS(url, nil)
	if msg := fault.Message(err); !strings.HasSuffix(msg, untrusted()) {
		t.Errorf("message %q, want the unknown authority alone when the file is readable", msg)
	}
}

// TestHostOnlyCutsServerWords guards the names quoted from a certificate,
// which its server chooses: only the characters of a host name, a wildcard
// or an address pass, and at most three names are listed.
func TestHostOnlyCutsServerWords(t *testing.T) {
	if got := hostOnly("evil name\n\x1b[31m.test"); got != "evil?name??[31m.test" {
		t.Errorf("hostOnly = %q", got)
	}
	c := &x509.Certificate{DNSNames: []string{"a.test", "b.test", "*.c.test", "d.test"}, IPAddresses: []net.IP{net.IPv4(10, 0, 0, 1)}}
	if got := certNames(c); got != "a.test, b.test, *.c.test and 2 more" {
		t.Errorf("certNames = %q", got)
	}
}
