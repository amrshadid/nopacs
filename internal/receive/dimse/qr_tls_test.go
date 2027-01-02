// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// clientChain makes a CA and a client certificate it signs, both made in
// the test and never kept, and returns them with the client's SHA-256.
func clientChain(t *testing.T) (ca, leaf *x509.Certificate, sum string) {
	t.Helper()
	make := func(tmpl, parent *x509.Certificate, pub, signer any) *x509.Certificate {
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, signer)
		if err != nil {
			t.Fatal(err)
		}
		c, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	now := time.Now()
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"}, NotBefore: now.Add(-time.Hour),
		NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	ca = make(caTmpl, caTmpl, &caKey.PublicKey, caKey)
	leafTmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "viewer"}, NotBefore: now.Add(-time.Hour),
		NotAfter: now.Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	leaf = make(leafTmpl, ca, &leafKey.PublicKey, caKey)
	s := sha256.Sum256(leaf.Raw)
	return ca, leaf, hex.EncodeToString(s[:])
}

// TestQueryRetrieveCallerByCertificate guards the admission of a caller
// named by client certificate: admitted, and given the Query/Retrieve
// classes, only with a verified chain whose leaf is the one named, from
// any address; a caller without it, or with another, is rejected, and the
// rejection is audited as a refused Query/Retrieve attempt; the
// certificate a connection was admitted with is what its requests carry,
// over TLS, until it closes.
func TestQueryRetrieveCallerByCertificate(t *testing.T) {
	ca, leaf, sum := clientChain(t)
	_, other, _ := clientChain(t)
	var entries []master.AuditEntry
	cfg := &qr.Config{Tenant: "lab", Store: func() (tenant.Pipeline, error) { return nil, nil },
		Stores:   func(tenant.Pipeline) *checkedread.Stores { return nil },
		Settings: func(tenant.Pipeline) qr.Settings { return nil },
		NewID:    func() string { return "id1" },
		Audit:    func(_ tenant.Pipeline, e master.AuditEntry) { entries = append(entries, e) }}
	q := &tenant.QueryRetrieve{Find: true, StudyRoot: true, Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", CertificateSHA256: sum}})}
	r := tenant.Receiver{Name: "scanner", Type: tenant.ReceiverDIMSE, Storage: "main",
		DIMSE: tenant.DIMSEReceiver{Port: 11112, AETitle: "ARCHIVE", Callers: []tenant.CallerRule{{CallingAETitle: "STORESCU"}}, QueryRetrieve: q,
			TLS: &tenant.ReceiverTLS{CertificateFile: "cert.pem", PrivateKeyFile: "key.pem", ClientCAFile: "clients.pem"}},
		QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes}
	l, err := dimse.New(dimse.Config{Receiver: r, Sink: nopSink{}, QR: cfg, Tenant: "lab"})
	if err != nil {
		t.Fatal(err)
	}
	with := func(chain ...*x509.Certificate) *network.AssociationRequest {
		req := request("VIEWER")
		req.RemoteAddr = &net.TCPAddr{IP: net.ParseIP("198.51.100.9"), Port: 4000}
		if len(chain) > 0 {
			req.VerifiedChains = [][]*x509.Certificate{chain}
		}
		return req
	}
	if rej := dimse.Admit(l, with(leaf, ca)); rej != nil {
		t.Errorf("the caller with its certificate is rejected: %+v", rej)
	}
	if got := dimse.Narrow(l, with(leaf, ca)); !slices.Contains(got, network.StudyRootQueryRetrieveFind) {
		t.Errorf("the caller with its certificate negotiates %v", got)
	}
	for what, req := range map[string]*network.AssociationRequest{"no certificate": with(), "another certificate": with(other, ca)} {
		if rej := dimse.Admit(l, req); rej == nil {
			t.Errorf("a caller with %s is admitted", what)
		}
	}
	if len(entries) != 2 || entries[0].Method != "dimse.Associate" || entries[0].Outcome != master.OutcomeRefused {
		t.Errorf("audited %+v, want the two refused associations", entries)
	}
	remote := &net.TCPAddr{IP: net.ParseIP("198.51.100.9"), Port: 4001}
	dimse.Track(l, remote, netip.MustParseAddr("198.51.100.9"), sum)
	if c := dimse.CallerOn(l, &network.AssociationInfo{CallingAE: "VIEWER", RemoteAddr: remote}); c.CertificateSHA256 != sum {
		t.Errorf("a request on the connection carries %+v", c)
	}
	dimse.Untrack(l, remote.String())
	if c := dimse.CallerOn(l, &network.AssociationInfo{CallingAE: "VIEWER", RemoteAddr: remote}); c.CertificateSHA256 != "" {
		t.Errorf("a request after the connection closed carries %+v", c)
	}
}

// TestClientCAFileVerifiesCallers guards the receiver's client CA file:
// with it the server asks each caller for a certificate and verifies one
// presented against it, requiring none, so a modality without one still
// stores; one that is not PEM leaves the receiver down with its phrase.
func TestClientCAFileVerifiesCallers(t *testing.T) {
	dir := t.TempDir()
	writePair(t, dir, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), false)
	ca, _, _ := clientChain(t)
	if err := os.WriteFile(filepath.Join(dir, "clients.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	files := tlsRow().DIMSE.TLS
	files.ClientCAFile = "clients.pem"
	c, err := dimse.LoadTLS(dir, *files, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if c.ClientAuth != tls.VerifyClientCertIfGiven || c.ClientCAs == nil {
		t.Errorf("client auth %v with CAs %v, want verified when given", c.ClientAuth, c.ClientCAs != nil)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.pem"), []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	files.ClientCAFile = "bad.pem"
	var down *dimse.DownError
	if _, err := dimse.LoadTLS(dir, *files, time.Now()); !errors.As(err, &down) || down.Detail != tenant.PhraseClientCAUnreadable {
		t.Errorf("a client CA file that is not PEM: %v", err)
	}
}

// TestAChangedClientCAFileRestartsTheListener guards the CAs a caller is
// verified against, read once when the listener starts: Check reports a
// client CA file changed since (a CA removed to revoke its callers) as a
// restart, not as the receiver down, and the unchanged file as nothing.
func TestAChangedClientCAFileRestartsTheListener(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	writePair(t, dir, now.Add(-time.Hour), now.Add(time.Hour), false)
	ca, _, _ := clientChain(t)
	write := func(c *x509.Certificate) {
		if err := os.WriteFile(filepath.Join(dir, "clients.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw}), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(ca)
	r := tlsRow()
	r.DIMSE.TLS.ClientCAFile = "clients.pem"
	s := listen(t, r, &fakeSink{}, nil, func(c *dimse.Config) { c.TLSDir = dir })
	if err := s.l.Check(now); err != nil {
		t.Fatalf("Check with the file unchanged: %v", err)
	}
	other, _, _ := clientChain(t)
	write(other)
	err := s.l.Check(now)
	var restart interface{ Restart() bool }
	if !errors.As(err, &restart) || !restart.Restart() {
		t.Fatalf("Check with the file changed: %v, want a restart", err)
	}
}
