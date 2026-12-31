// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// writeTLSPair writes a self-signed certificate valid from notBefore to
// notAfter, and its key, into dir as cert and key, in PEM form.
func writeTLSPair(t *testing.T, dir, cert, key string, notBefore, notAfter time.Time) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "archive.test"}, NotBefore: notBefore, NotAfter: notAfter}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, cert), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, key), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
}

// receiverChecks writes a receiver's checks as STEP=OUTCOME, space
// separated.
func receiverChecks(c *v1.ReceiverChecks) string {
	var out []string
	for _, r := range c.GetResults() {
		out = append(out, strings.TrimPrefix(r.GetStep().String(), "RECEIVER_CHECK_STEP_")+"="+strings.TrimPrefix(r.GetOutcome().String(), "RECEIVER_CHECK_OUTCOME_"))
	}
	return strings.Join(out, " ")
}

// TestCreateReceiverValidateOnly guards CreateReceiver with validate_only: each
// check that needs no listening is answered (a free port passed, a port
// another program holds failed, TLS files read from the tenant's TLS
// directory passed, a key that does not match its certificate, an expired
// certificate and a file not there each failed with the health's phrase, the
// profile of a receiver that de-identifies passed and that of one that
// archives as received skipped), none an error; the entry says
// validate_only and passed; nothing is saved and nothing listens; a port the
// receiver would share is not bound, since the other holds it, and the check
// names that receiver; a port outside the tenant's allotment, an AE title
// held on the port and a name the tenant holds are refused as the add
// refuses them, the last two by the store's own check; a masked admin is
// refused what the add refuses it (a receiver open to any caller).
func TestCreateReceiverValidateOnly(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	tlsRoot := filepath.Join(f.dir, "tls")
	tlsDir := filepath.Join(tlsRoot, "lab1")
	if err := os.MkdirAll(tlsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	now := f.now() // the server's clock, which the validity is judged by
	writeTLSPair(t, tlsDir, "good.pem", "good.key", now.Add(-time.Hour), now.Add(24*time.Hour))
	writeTLSPair(t, tlsDir, "old.pem", "old.key", now.Add(-48*time.Hour), now.Add(-24*time.Hour))
	writeTLSPair(t, tlsDir, "other.pem", "other.key", now.Add(-time.Hour), now.Add(24*time.Hour))
	api.SetTLSDir(f.handlers, func(name string) string { return filepath.Join(tlsRoot, name) })
	api.SetPortProbe(f.handlers, func(_ string, port int) bool { return port != 11124 })
	validate := func(r *v1.Receiver) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.receivers.CreateReceiver, &v1.CreateReceiverRequest{Tenant: "lab1", Receiver: r, ValidateOnly: true})
		}
	}
	called := func(r *v1.Receiver, title string) *v1.Receiver {
		r.GetDimse().AeTitle = title
		return r
	}
	withTLS := func(port int32, cert, key string) *v1.Receiver {
		r := dimseReceiver("secure", "main", port)
		r.Deidentification = &v1.Receiver_Profile{Profile: profileRef("alpha")}
		r.GetDimse().Tls = &v1.ReceiverTls{CertificateFile: cert, PrivateKeyFile: key}
		return r
	}
	checked := func(want, detail string) func(t *testing.T, o outcome) {
		return func(t *testing.T, o outcome) {
			res := o.res.(*v1.CreateReceiverResponse)
			if got := receiverChecks(res.GetChecks()); got != want {
				t.Errorf("checks %q, want %q", got, want)
			}
			if res.GetChecks().GetPassed() != !strings.Contains(want, "FAILED") || res.GetReceiver().GetHealth() != nil {
				t.Errorf("answered %v", res)
			}
			if detail != "" && !strings.Contains(res.GetChecks().String(), detail) {
				t.Errorf("no detail holds %q: %v", detail, res.GetChecks())
			}
		}
	}
	open := dimseReceiver("open", "main", 11123)
	open.GetDimse().Callers = &v1.DimseReceiver_AnyCaller{AnyCaller: true}
	open.Deidentification = &v1.Receiver_Profile{Profile: profileRef("alpha")}
	f.run(t, []tcase{
		{name: "masked admin, open to any caller", as: masked, call: validate(open), code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision},
		{name: "a port not allotted", as: f.lab1Admin, call: validate(dimseReceiver("x", "main", 4000)), code: connect.CodeFailedPrecondition},
		{name: "a name held", as: f.lab1Admin, call: validate(dimseReceiver("plain", "main", 11123)), code: connect.CodeAlreadyExists},
		{name: "good", as: f.lab1Admin, call: validate(withTLS(11123, "good.pem", "good.key")),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "passed": "true"}},
			check: checked("PORT=PASSED TLS=PASSED PROFILE=PASSED", "")},
		{name: "as received", as: f.lab1Admin, call: validate(dimseReceiver("asis", "main", 11123)), check: checked("PORT=PASSED TLS=SKIPPED PROFILE=SKIPPED", "")},
		{name: "a port held", as: f.lab1Admin, call: validate(withTLS(11124, "good.pem", "good.key")),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "passed": "false"}},
			check: checked("PORT=FAILED TLS=PASSED PROFILE=PASSED", "not free")},
		{name: "a port shared", as: f.lab1Admin, call: validate(called(dimseReceiver("second", "main", 11121), "SECOND")),
			check: checked("PORT=SKIPPED TLS=SKIPPED PROFILE=SKIPPED", "the port is shared with the receiver plain")},
		{name: "a title held on the port", as: f.lab1Admin, call: validate(dimseReceiver("second", "main", 11121)),
			code: connect.CodeFailedPrecondition, msg: "the receiver plain already has the AE title NOPACS on port 11121"},
		{name: "a key of another certificate", as: f.lab1Admin, call: validate(withTLS(11123, "good.pem", "other.key")),
			check: checked("PORT=PASSED TLS=FAILED PROFILE=PASSED", tenant.PhraseCertificateKeyMismatch)},
		{name: "an expired certificate", as: f.lab1Admin, call: validate(withTLS(11123, "old.pem", "old.key")),
			check: checked("PORT=PASSED TLS=FAILED PROFILE=PASSED", tenant.PhraseCertificateExpired)},
		{name: "a certificate not there", as: f.lab1Admin, call: validate(withTLS(11123, "none.pem", "good.key")),
			check: checked("PORT=PASSED TLS=FAILED PROFILE=PASSED", tenant.PhraseCertificateUnreadable)},
		{name: "not saved", as: f.lab1Admin, call: func(c clients) outcome {
			return call(c.receivers.GetReceiver, &v1.GetReceiverRequest{Tenant: "lab1", Name: "secure"})
		}, code: connect.CodeNotFound},
	})
}

// TestUpdateReceiverValidateOnly guards UpdateReceiver with validate_only: a
// change of the port is checked on the new port, a change that does not
// move the port number leaves it unbound (the receiver holds it), whether
// the mask names it or a new bind address is given, and the stored
// receiver keeps its port.
func TestUpdateReceiverValidateOnly(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t)
	f.setSetting(installation(), settings.ReceiverBindAddresses, "127.0.0.1")
	// 11121 is "plain"'s own port, held by its listener: bound again it
	// would answer not free.
	api.SetPortProbe(f.handlers, func(_ string, port int) bool { return port != 11124 && port != 11121 })
	set := func(r *v1.Receiver, paths ...string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1", Receiver: r, UpdateMask: mask(paths...), ValidateOnly: true})
		}
	}
	port := func(p int32) *v1.Receiver {
		return &v1.Receiver{Name: "plain", Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: p}}}
	}
	f.run(t, []tcase{
		{name: "to a port held", as: f.lab1Admin, call: set(port(11124), "dimse.port"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "passed": "false"}},
			check: func(t *testing.T, o outcome) {
				if got := receiverChecks(o.res.(*v1.UpdateReceiverResponse).GetChecks()); got != "PORT=FAILED TLS=SKIPPED PROFILE=SKIPPED" {
					t.Errorf("checks %q", got)
				}
			}},
		{name: "a new bind address on the same port", as: f.lab1Admin,
			call: set(&v1.Receiver{Name: "plain", Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{BindAddress: "127.0.0.1", Port: 11121}}}, "dimse.bind_address", "dimse.port"),
			check: func(t *testing.T, o outcome) {
				if got := receiverChecks(o.res.(*v1.UpdateReceiverResponse).GetChecks()); got != "PORT=SKIPPED TLS=SKIPPED PROFILE=SKIPPED" {
					t.Errorf("checks %q: the receiver's own port is not tried", got)
				}
			}},
		{name: "the quiet period", as: f.lab1Admin, call: set(&v1.Receiver{Name: "plain", QuietPeriod: seconds(90)}, "quiet_period"),
			check: func(t *testing.T, o outcome) {
				if got := receiverChecks(o.res.(*v1.UpdateReceiverResponse).GetChecks()); got != "PORT=SKIPPED TLS=SKIPPED PROFILE=SKIPPED" {
					t.Errorf("checks %q", got)
				}
			}},
		{name: "unchanged", as: f.lab1Admin, call: func(c clients) outcome {
			return call(c.receivers.GetReceiver, &v1.GetReceiverRequest{Tenant: "lab1", Name: "plain"})
		}, check: func(t *testing.T, o outcome) {
			if p := o.res.(*v1.GetReceiverResponse).GetReceiver().GetDimse().GetPort(); p != 11121 {
				t.Errorf("the port is %d after a check only", p)
			}
		}},
	})
}
