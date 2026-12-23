// SPDX-License-Identifier: Apache-2.0

package servecmd_test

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
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/installation"
)

// testPKI writes, under dir, a CA, a certificate it signs for name, and
// that certificate's key, all PEM and made in the test, never kept: the
// CA's file, the certificate's, the key's, and the certificate's SHA-256.
type testPKI struct {
	caKey *ecdsa.PrivateKey
	ca    *x509.Certificate
}

// newTestPKI makes a CA.
func newTestPKI(t *testing.T) *testPKI {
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
	ca, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &testPKI{caKey: key, ca: ca}
}

// writeCA writes the CA's certificate to path.
func (p *testPKI) writeCA(t *testing.T, path string) {
	t.Helper()
	writePEM(t, path, "CERTIFICATE", p.ca.Raw)
}

// issue writes a certificate the CA signs, for a server at 127.0.0.1 or a
// client, and its key, and returns the certificate's SHA-256.
func (p *testPKI) issue(t *testing.T, serial int64, server bool, certPath, keyPath string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "nopacs test " + strconv.FormatInt(serial, 10)},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	if server {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		tmpl.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.ca, &key.PublicKey, p.caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	writePEM(t, certPath, "CERTIFICATE", der)
	writePEM(t, keyPath, "PRIVATE KEY", keyDER)
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// writePEM writes one PEM block to path.
func writePEM(t *testing.T, path, kind string, der []byte) {
	t.Helper()
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
}

// checkQRTLS guards Query/Retrieve over mutual TLS with dcmtk's findscu: a
// receiver whose TLS verifies callers against a client CA file, its block
// requiring TLS and naming its caller by certificate, answers findscu
// presenting that certificate; refuses it without a certificate, with one
// the CA did not sign, and with one the CA signed that the block does not
// name; and every refused association is in the tenant's audit as a
// refused Query/Retrieve attempt, beside the C-FIND answered.
func checkQRTLS(t *testing.T, hc *http.Client, dataDir, tenantName, findscu string, port int) {
	t.Helper()
	dir := installation.TLSDir(dataDir, tenantName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	pki := newTestPKI(t)
	pki.writeCA(t, filepath.Join(dir, "clients.pem"))
	pki.writeCA(t, filepath.Join(work, "ca.pem"))
	pki.issue(t, 2, true, filepath.Join(dir, "server.pem"), filepath.Join(dir, "server.key"))
	named := pki.issue(t, 3, false, filepath.Join(work, "viewer.pem"), filepath.Join(work, "viewer.key"))
	pki.issue(t, 4, false, filepath.Join(work, "other.pem"), filepath.Join(work, "other.key"))
	stranger := newTestPKI(t)
	stranger.issue(t, 5, false, filepath.Join(work, "stranger.pem"), filepath.Join(work, "stranger.key"))

	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+tenantName+`","receiver":{"name":"secure","enabled":true,"storage":"main",`+
		`"asReceived":{},"dimse":{"port":`+strconv.Itoa(port)+`,"aeTitle":"SECURE","allowedCallers":{"rules":[{"callingAeTitle":"STORESCU","addressRange":"127.0.0.1/32"}]},`+
		`"tls":{"certificateFile":"server.pem","privateKeyFile":"server.key","clientCaFile":"clients.pem"},`+
		`"queryRetrieve":{"find":true,"studyRoot":true,"allowIdentified":true,"requireTls":true,`+
		`"callers":[{"callingAeTitle":"FINDSCU","certificateSha256":"`+named+`"}]}}}}`)
	waitWithin(t, "the TLS receiver to be up", 20*time.Second, func() bool {
		body := post(t, hc, "/nopacs.v1.ReceiverService/GetReceiver", `{"tenant":"`+tenantName+`","name":"secure"}`)
		return bytes.Contains(body, []byte(`"RECEIVER_STATE_UP"`))
	})
	find := func(cert string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		args := []string{"-S", "-aet", "FINDSCU", "-aec", "SECURE", "-k", "QueryRetrieveLevel=STUDY", "-k", "StudyInstanceUID", "-X", "--output-directory", work}
		if cert == "" {
			args = append(args, "+tla", "+cf", filepath.Join(work, "ca.pem"))
		} else {
			args = append(args, "+tls", filepath.Join(work, cert+".key"), filepath.Join(work, cert+".pem"), "+cf", filepath.Join(work, "ca.pem"))
		}
		args = append(args, "127.0.0.1", strconv.Itoa(port))
		return exec.CommandContext(ctx, findscu, args...).CombinedOutput() //nolint:gosec // G204: a test's own tool.
	}
	if out, err := find("viewer"); err != nil {
		t.Fatalf("findscu with the certificate the block names: %v\n%s", err, out)
	}
	answers, _ := filepath.Glob(filepath.Join(work, "rsp*.dcm"))
	if len(answers) == 0 {
		t.Error("findscu with the certificate the block names was answered no study")
	}
	for _, cert := range []string{"", "other", "stranger"} {
		if out, err := find(cert); err == nil {
			t.Errorf("findscu with certificate %q was answered:\n%s", cert, out)
		}
	}
	var entries struct {
		Entries []struct {
			Method  string `json:"method"`
			Object  string `json:"object"`
			Outcome string `json:"outcome"`
		} `json:"entries"`
	}
	waitWithin(t, "the refused associations in the audit", 20*time.Second, func() bool {
		if err := json.Unmarshal(post(t, hc, "/nopacs.v1.AuditService/ListAuditEntries", `{"scope":{"tenant":"`+tenantName+`"},"pageSize":1000}`), &entries); err != nil {
			t.Fatal(err)
		}
		refused, answered := 0, 0
		for _, e := range entries.Entries {
			switch {
			case e.Object == "secure" && e.Method == "dimse.Associate" && e.Outcome == "AUDIT_OUTCOME_REFUSED":
				refused++
			case e.Object == "secure" && e.Method == "dimse.CFind" && e.Outcome == "AUDIT_OUTCOME_DONE":
				answered++
			}
		}
		// The stranger's certificate fails the handshake itself, before
		// any association is asked for: the listener sees no caller.
		return refused >= 2 && answered >= 1
	})
}
