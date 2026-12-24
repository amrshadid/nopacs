// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// tlsCA is a CA made in a test, never kept, and the files it issues.
type tlsCA struct {
	key  *ecdsa.PrivateKey
	cert *x509.Certificate
}

// newTLSCA makes a CA.
func newTLSCA(t *testing.T) tlsCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return tlsCA{key: key, cert: cert}
}

// issue writes a certificate the CA signs (for a server at 127.0.0.1, or a
// client) and its key, PEM, at certPath and keyPath, and returns the
// certificate's SHA-256 as a receiver lists it.
func (c tlsCA) issue(t *testing.T, serial int64, server bool, certPath, keyPath string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "test " + strconv.FormatInt(serial, 10)},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	if server {
		tmpl.ExtKeyUsage, tmpl.IPAddresses = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, []net.IP{net.ParseIP("127.0.0.1")}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, c.cert, &key.PublicKey, c.key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	writePEMFile(t, certPath, "CERTIFICATE", der)
	writePEMFile(t, keyPath, "PRIVATE KEY", keyDER)
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// writePEMFile writes one PEM block to path.
func writePEMFile(t *testing.T, path, kind string, der []byte) {
	t.Helper()
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
}

// dcmtkStorescu returns dcmtk's storescu, looked for in NOPACS_DCMTK first
// (pynetdicom installs a storescu of its own that may come first on the
// PATH), or skips the test.
func dcmtkStorescu(t *testing.T) string {
	t.Helper()
	var candidates []string
	if d := os.Getenv("NOPACS_DCMTK"); d != "" {
		candidates = append(candidates, filepath.Join(d, "storescu"))
	}
	if p, err := exec.LookPath("storescu"); err == nil {
		candidates = append(candidates, p)
	}
	for _, p := range candidates {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		out, _ := exec.CommandContext(ctx, p, "--version").CombinedOutput() // #nosec G204 G702 -- a test's own tool.
		cancel()
		if bytes.Contains(out, []byte("dcmtk")) {
			return p
		}
	}
	if os.Getenv("NOPACS_REQUIRE_DCMTK") != "" {
		t.Fatal("dcmtk's storescu is not installed, and NOPACS_REQUIRE_DCMTK is set")
	}
	t.Skip("dcmtk's storescu is not installed; put it on the PATH or set NOPACS_DCMTK")
	return ""
}

// freeTCPPort returns a port of 127.0.0.1 free a moment ago.
func freeTCPPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

// TestRejectionCallerNamedByCertificateOverMutualTLS guards a rejection
// policy that names its caller by the certificate it proves itself with
// (IHE RAD-66, over mutual TLS), end to end with dcmtk's storescu over
// mutual TLS: a note sent with the listed certificate is recorded with that
// certificate's digest, applied, and hides the instance it names; a note
// sent with another certificate the same CA signed, under the same AE
// title from the same address, is recorded ignored as from a caller the
// policy does not list, with its own certificate's digest, and the instance
// it names stays shown.
func TestRejectionCallerNamedByCertificateOverMutualTLS(t *testing.T) {
	scu := dcmtkStorescu(t)
	r := newRig(t, false)
	r.archive(ctFiles...)
	ct := ctRefs(t)

	tlsDir, work := t.TempDir(), t.TempDir()
	ca := newTLSCA(t)
	writePEMFile(t, filepath.Join(tlsDir, "clients.pem"), "CERTIFICATE", ca.cert.Raw)
	writePEMFile(t, filepath.Join(work, "ca.pem"), "CERTIFICATE", ca.cert.Raw)
	ca.issue(t, 2, true, filepath.Join(tlsDir, "server.pem"), filepath.Join(tlsDir, "server.key"))
	listed := ca.issue(t, 3, false, filepath.Join(work, "listed.pem"), filepath.Join(work, "listed.key"))
	other := ca.issue(t, 4, false, filepath.Join(work, "other.pem"), filepath.Join(work, "other.key"))

	port := freeTCPPort(t)
	rcv := tenant.Receiver{Name: "mtls", Type: tenant.ReceiverDIMSE, Enabled: true, Storage: "main",
		QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 30,
		DIMSE: tenant.DIMSEReceiver{Port: port, AETitle: "ARCHIVE", AnyCaller: true,
			TLS: &tenant.ReceiverTLS{CertificateFile: "server.pem", PrivateKeyFile: "server.key", ClientCAFile: "clients.pem"},
			Rejections: &tenant.RejectionPolicy{Callers: []string{"+sha256:" + listed}, Titles: tenant.RejectionTitles(),
				Scope: tenant.ScopeTenant, BeforeStorage: time.Hour}}}
	stored, err := r.p.CreateReceiver(r.ctx, rcv, time.Now(), r.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}
	p := r.pipeline()
	defer func() { _ = p.Stop(context.Background()) }()
	l, err := dimse.New(dimse.Config{Receiver: stored, BindAddress: "127.0.0.1", TLSDir: tlsDir, Sink: p, Tenant: "lab", Drain: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Start(r.ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Stop(context.Background()) }()

	send := func(cert string, n note) tenant.Rejection {
		t.Helper()
		path := filepath.Join(work, n.sop+".dcm")
		if err := os.WriteFile(path, n.b, 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(r.ctx, 2*time.Minute)
		defer cancel()
		out, err := exec.CommandContext(ctx, scu, "+tls", filepath.Join(work, cert+".key"), filepath.Join(work, cert+".pem"), //nolint:gosec // G204: a test's own tool.
			"+cf", filepath.Join(work, "ca.pem"), "-aet", "SCANNER", "-aec", "ARCHIVE", "127.0.0.1", strconv.Itoa(port), path).CombinedOutput()
		if err != nil {
			t.Fatalf("storescu over TLS with the %s certificate: %v\n%s", cert, err, out)
		}
		r.waitEnded()
		list, _, err := r.p.(tenant.Rejections).ListRejections(r.ctx, master.Page{Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range list {
			if x.NoteInstanceUID == n.sop {
				return x
			}
		}
		t.Fatalf("no rejection was recorded for the note sent with the %s certificate", cert)
		return tenant.Rejection{}
	}
	run := r.rejectRun()
	// The policy is asked again when the runner applies a note, as the
	// server asks it, from the rejection's recorded caller.
	run.Allows = func(_ context.Context, x tenant.Rejection) (string, error) {
		return stored.RejectionsOf().Allows(stored.Type, x.Caller, x.Title), nil
	}
	e := r.engineWith(func(c *Config) { c.Now = r.clock.Now })
	series := r.seriesWith(5)

	applied := send("listed", noteOf(t, "113037", ct[0], ct[0]))
	ignored := send("other", noteOf(t, "113037", ct[1], ct[1]))
	if busy := r.passes(e, run, 3); len(busy) > 0 {
		t.Fatalf("rejections %v still wait after three passes", busy)
	}
	got := r.rejection(applied.ID)
	if got.Caller.CertificateSHA256 != listed || got.Caller.CallingAETitle != "SCANNER" || got.State != tenant.RejectionApplied ||
		got.Counts[tenant.RejectionTargetApplied] != 1 {
		t.Errorf("the note sent with the listed certificate is %s (%s) with %v from %+v, want applied with one target, from the certificate %s",
			got.State, got.IgnoredReason, got.Counts, got.Caller, listed)
	}
	got = r.rejection(ignored.ID)
	if got.Caller.CertificateSHA256 != other || got.State != tenant.RejectionIgnored || got.IgnoredReason != tenant.IgnoredCaller ||
		len(got.Corrections) != 0 {
		t.Errorf("the note sent with another certificate is %s (%q) with corrections %v from %+v, want ignored as a caller not listed, from %s",
			got.State, got.IgnoredReason, got.Corrections, got.Caller, other)
	}
	shown := r.shownUIDs(series)
	if shown[ct[0].sop] || !shown[ct[1].sop] {
		t.Errorf("after the notes the series shows %v; want %s hidden by the listed caller's note and %s still shown", shown, ct[0].sop, ct[1].sop)
	}
}
