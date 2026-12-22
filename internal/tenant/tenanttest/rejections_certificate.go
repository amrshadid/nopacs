// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// certA and certB are two certificates' SHA-256 digests as a receiver
// lists them.
const (
	certA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	certB = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

// testRejectionCallerCertificate guards a rejection caller named by the
// certificate it proves itself with over mutual TLS (IHE RAD-66 over
// PS3.15 B.9): "+sha256:<hex>" and "TITLE+sha256:<hex>" are kept on a DIMSE
// receiver whose TLS verifies callers against a client CA file and read
// back; refused on one without TLS, on one whose TLS has no client CA file,
// with a digest not of 64 lowercase hexadecimal digits, and on a stow
// receiver; a received file keeps its caller's certificate and reads it
// back, as a received file over plain TCP keeps none; and a note's
// rejection keeps the certificate of its caller.
func testRejectionCallerCertificate(e *cenv) {
	e.createStorage("store")
	policy := func(callers ...string) *tenant.RejectionPolicy {
		return &tenant.RejectionPolicy{Callers: callers, Titles: []tenant.RejectionTitle{tenant.TitleQuality}}
	}
	mutual := &tenant.ReceiverTLS{CertificateFile: "server.pem", PrivateKeyFile: "server.key", ClientCAFile: "clients.pem"}
	r := receiverOf("mtls", "store", 11140)
	r.DIMSE.TLS = mutual
	r.DIMSE.Rejections = policy("+sha256:"+certA, "CT1+sha256:"+certB, "CT2@10.0.0.0/24")
	_, err := e.p.CreateReceiver(e.ctx, r, at(1), e.audit(), nil)
	e.ok("CreateReceiver with rejection callers named by certificate", err)
	read, err := e.p.Receiver(e.ctx, "mtls")
	e.ok("Receiver", err)
	if !read.DIMSE.Rejections.Equal(r.DIMSE.Rejections) {
		e.Fatalf("the rejection policy reads back as %+v, want %+v", read.DIMSE.Rejections, r.DIMSE.Rejections)
	}

	refused := func(what string, rcv tenant.Receiver, phrase string) {
		e.Helper()
		_, err := e.p.CreateReceiver(e.ctx, rcv, at(2), e.audit(), nil)
		e.wantKind(what, err, fault.Invalid)
		if !strings.Contains(fault.Message(err), phrase) {
			e.Errorf("%s: refused with %q, want it to say %q", what, fault.Message(err), phrase)
		}
	}
	plain := receiverOf("plain", "store", 11141)
	plain.DIMSE.Rejections = policy("+sha256:" + certA)
	refused("a caller named by certificate on a receiver without TLS", plain, "client CA file")
	noCA := receiverOf("noca", "store", 11142)
	noCA.DIMSE.TLS = &tenant.ReceiverTLS{CertificateFile: "server.pem", PrivateKeyFile: "server.key"}
	noCA.DIMSE.Rejections = policy("CT1+sha256:" + certA)
	refused("a caller named by certificate on a receiver whose TLS has no client CA file", noCA, "client CA file")
	short := receiverOf("short", "store", 11143)
	short.DIMSE.TLS = mutual
	short.DIMSE.Rejections = policy("+sha256:" + strings.ToUpper(certA))
	refused("a certificate digest in capitals", short, "64 lowercase hexadecimal digits")
	short.DIMSE.Rejections = policy("+sha256:" + certA[:63])
	refused("a certificate digest one digit short", short, "64 lowercase hexadecimal digits")
	stow := stowReceiverOf("web", "store", "K1234567890a")
	stow.STOW.Rejections = policy("+sha256:" + certA)
	refused("a caller named by certificate on a stow receiver", stow, "key id")

	// A received file keeps the certificate its caller proved; one over
	// plain TCP keeps none.
	rc := e.openReception("mtls", 7, at(10))
	withCert, without := file(rc, 7, 7001), file(rc, 7, 7002)
	withCert.Caller.CertificateSHA256 = certA
	_, err = e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{withCert, without}, at(10), nil)
	e.ok("AddReceivedFiles", err)
	files, _, err := e.p.ReceivedFiles(e.ctx, rc.ID, master.Page{Limit: 10})
	e.ok("ReceivedFiles", err)
	certs := map[string]string{}
	for _, f := range files {
		certs[f.SOPInstanceUID] = f.Caller.CertificateSHA256
	}
	if len(files) != 2 || certs[withCert.SOPInstanceUID] != certA || certs[without.SOPInstanceUID] != "" {
		e.Fatalf("the received files read back with the certificates %v, want %s for %s and none for %s", certs, certA,
			withCert.SOPInstanceUID, without.SOPInstanceUID)
	}

	// A note's rejection keeps its caller's certificate.
	e.createReceiver("recv", "store", 11112)
	a := e.archive("recv", 1, 1, 4, 0, at(20), "stu-1")
	n := e.note(0, 30, tenant.TitleQuality, rejectionRef(0, 1))
	n.Caller.CertificateSHA256 = certB
	_, err = e.commitNotes(a, 0, []tenant.RejectionNote{n})
	e.ok("CommitSeries with a note", err)
	got, err := e.rej().Rejection(e.ctx, n.ID)
	e.ok("Rejection", err)
	if got.Caller.CertificateSHA256 != certB || got.Caller.CallingAETitle != "SCANNER1" {
		e.Fatalf("the rejection's caller reads back as %+v, want the certificate %s", got.Caller, certB)
	}
}
