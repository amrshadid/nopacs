// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"context"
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
	"io"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestEachReceiverOfAPortKeepsItsOwnServices guards the services of a port's
// receivers apart: Query/Retrieve and storage commitment are negotiated
// (PS3.8 9.3.3.2) at the receiver that has them, by the callers its own block
// lists, and by nobody at the other receiver, where a viewer is refused as
// any caller that receiver does not admit.
func TestEachReceiverOfAPortKeepsItsOwnServices(t *testing.T) {
	p := newSharedPort(t)
	p.add("one", "ONE", "CT", func(r *tenant.Receiver) {
		r.DIMSE.Commitment = &tenant.Commitment{Callers: []tenant.CallerRule{{CallingAETitle: "CT", AddressRange: "127.0.0.0/8"}}, Wait: time.Second}
	})
	p.add("two", "TWO", "CT", func(r *tenant.Receiver) {
		r.DIMSE.QueryRetrieve = &tenant.QueryRetrieve{Find: true, Move: true, StudyRoot: true,
			Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", AddressRange: "127.0.0.0/8"}})}
	})
	const find, move, commit, store = network.StudyRootQueryRetrieveFind, network.StudyRootQueryRetrieveMove,
		network.StorageCommitmentPushModelUID, network.CTImageStorageUID
	for _, c := range []struct {
		calling, called string
		want            []string
	}{
		{"CT", "ONE", []string{commit, store}},
		{"CT", "TWO", []string{store}},
		{"VIEWER", "TWO", []string{find, move}},
	} {
		scu := p.open(c.calling, c.called, find, move, commit, store)
		var got []string
		for _, pc := range scu.Association().AcceptedContexts() {
			if pc.AbstractSyntax != network.VerificationSOPClassUID && !slices.Contains(got, pc.AbstractSyntax) {
				got = append(got, pc.AbstractSyntax)
			}
		}
		slices.Sort(got)
		slices.Sort(c.want)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s calling %s negotiates %v, want %v", c.calling, c.called, got, c.want)
		}
	}
	if got := p.rejection("VIEWER", "ONE"); got[2] != rjCalledNotKnown {
		t.Errorf("a viewer of TWO calling ONE is answered %v", got)
	}
}

// clientPair makes a CA, written to file, and a client certificate it signs,
// neither kept past the test, and returns the certificate to present and its
// SHA-256.
func clientPair(t *testing.T, file string) (tls.Certificate, string) {
	t.Helper()
	sign := func(tmpl, parent *x509.Certificate, signer *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if signer == nil {
			signer = key
		}
		tmpl.SerialNumber, tmpl.NotBefore, tmpl.NotAfter = big.NewInt(3), time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, signer)
		if err != nil {
			t.Fatal(err)
		}
		c, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		return c, key
	}
	caTmpl := &x509.Certificate{Subject: pkix.Name{CommonName: "test CA"}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	ca, caKey := sign(caTmpl, caTmpl, nil)
	leaf, key := sign(&x509.Certificate{Subject: pkix.Name{CommonName: "scanner"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}, ca, caKey)
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256(leaf.Raw)
	return tls.Certificate{Certificate: [][]byte{leaf.Raw}, PrivateKey: key, Leaf: leaf}, hex.EncodeToString(s[:])
}

// TestASharedPortOverTLS guards a port whose receivers have the same TLS
// files (PS3.15 Annex B), where the port makes the handshake to read the
// title called: a file carries the certificate its caller proved; a viewer
// listed by its certificate is admitted with it, by the receiver that lists
// it alone, and refused without it; a caller over plain TCP is told
// at the port as a failed handshake, since it called no title; and after one
// receiver starts again with a renewed certificate, the port serves that one
// for every receiver.
func TestASharedPortOverTLS(t *testing.T) {
	dir := t.TempDir()
	writePair(t, dir, time.Now().Add(-time.Hour), time.Now().Add(10*time.Minute), false)
	pair, proven := clientPair(t, filepath.Join(dir, "clients.pem"))
	p := newSharedPort(t)
	overTLS := func(r *tenant.Receiver) {
		r.DIMSE.TLS = &tenant.ReceiverTLS{CertificateFile: "cert.pem", PrivateKeyFile: "key.pem", ClientCAFile: "clients.pem"}
	}
	files := func(c *dimse.Config) { c.TLSDir = dir }
	one := p.add("one", "ONE", "CT", overTLS, files,
		func(r *tenant.Receiver) {
			r.DIMSE.QueryRetrieve = &tenant.QueryRetrieve{Find: true, StudyRoot: true,
				Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", CertificateSHA256: proven}})}
		})
	two := p.add("two", "TWO", "MR", overTLS, files)

	var served []byte
	secure := func(calling, called string, with ...tls.Certificate) (*network.SCU, error) {
		scu := network.NewSCU(network.SCUConfig{CallingAE: calling, CalledAE: called, Address: p.addr, Logger: slog.New(slog.DiscardHandler),
			TLS: &network.TLSConfig{Config: &tls.Config{Certificates: with, InsecureSkipVerify: true, // #nosec G402 -- the test's own server.
				VerifyConnection: func(s tls.ConnectionState) error { served = s.PeerCertificates[0].Raw; return nil }}}})
		ctx, cancel := context.WithTimeout(context.Background(), callFor)
		defer cancel()
		explicit := []string{network.ExplicitVRLittleEndianUID}
		err := scu.Associate(ctx, []network.PresentationContextItem{{ID: 1, AbstractSyntax: network.CTImageStorageUID, TransferSyntaxes: explicit},
			{ID: 3, AbstractSyntax: network.StudyRootQueryRetrieveFind, TransferSyntaxes: explicit}})
		t.Cleanup(func() { _ = scu.Abort(context.Background()) })
		return scu, err
	}
	refused := func(what string, reason int, err error) {
		t.Helper()
		var rj *network.AssociationError
		if !errors.As(err, &rj) || int(rj.Reason) != reason {
			t.Errorf("%s: %v, want a rejection of reason %d", what, err, reason)
		}
	}

	scu, err := secure("CT", "ONE", pair)
	if err != nil {
		t.Fatalf("the caller with its certificate: %v", err)
	}
	if _, err := send(t, scu, "CT_small.dcm"); err != nil {
		t.Errorf("its store: %v", err)
	}
	if got := one.sink.whole(); len(got) != 1 || got[0].arrival.Caller.CertificateSHA256 != proven || got[0].arrival.Receiver != "one" {
		t.Errorf("handed %+v, want one file of the certificate proved", got)
	}
	if _, err := secure("VIEWER", "ONE", pair); err != nil {
		t.Errorf("the viewer with its certificate: %v", err)
	}
	_, err = secure("VIEWER", "ONE")
	refused("the viewer without its certificate", rjCallingNotKnown, err)
	_, err = secure("VIEWER", "TWO", pair)
	refused("the viewer at the other receiver", rjCalledNotKnown, err)
	if _, err = secure("MR", "TWO"); err != nil {
		t.Errorf("the caller of the other receiver, which asks for no certificate: %v", err)
	}
	if _, err := call(p.addr, "MR", "TWO"); err == nil {
		t.Error("a caller over plain TCP is answered")
	}
	waitFor(t, "the failed handshake to be told at the port", func() bool {
		return slices.ContainsFunc(p.atPort.get(), func(f failure) bool {
			return f.failure == tenant.FailureTLSFailed && f.caller.Address == "127.0.0.1" && f.caller.CallingAETitle == ""
		})
	})

	first := slices.Clone(served)
	writePair(t, dir, time.Now().Add(-time.Hour), time.Now().Add(48*time.Hour), false)
	if err := two.l.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.add("two", "TWO", "MR", overTLS, files)
	if _, err := secure("CT", "ONE", pair); err != nil {
		t.Errorf("the other receiver after the renewal: %v", err)
	}
	if slices.Equal(first, served) {
		t.Error("the port still serves the certificate that was replaced")
	}
	if err := one.l.Check(time.Now().Add(24 * time.Hour)); err != nil {
		t.Errorf("the receiver that did not start again is checked by the certificate replaced: %v", err)
	}
}

// TestARevokedCAAdmitsNobodyWhoConnectedBefore guards a client CA taken away
// from a port that stays open while its receivers start again one after the
// other: a caller that made its handshake before, and sends its request after,
// is closed and not admitted by a certificate that counts no more; each
// receiver asks to be started again, which ends the associations it has open;
// and a caller that waits through a restart with the files unchanged is
// admitted as if there had been none.
func TestARevokedCAAdmitsNobodyWhoConnectedBefore(t *testing.T) {
	dir := t.TempDir()
	writePair(t, dir, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), false)
	pair, proven := clientPair(t, filepath.Join(dir, "clients.pem"))
	p := newSharedPort(t)
	add := func(name, title string) *behind {
		return p.add(name, title, "CT", func(r *tenant.Receiver) {
			r.DIMSE.TLS = &tenant.ReceiverTLS{CertificateFile: "cert.pem", PrivateKeyFile: "key.pem", ClientCAFile: "clients.pem"}
			r.DIMSE.QueryRetrieve = &tenant.QueryRetrieve{Find: true, StudyRoot: true,
				Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", CertificateSHA256: proven}})}
		}, func(c *dimse.Config) { c.TLSDir = dir })
	}
	one, two := add("one", "ONE"), add("two", "TWO")
	restart := func() {
		t.Helper()
		if err := one.l.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		one = add("one", "ONE")
		if err := two.l.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		two = add("two", "TWO")
	}
	// connect makes a handshake and sends nothing yet.
	connect := func() net.Conn {
		t.Helper()
		c, err := tls.Dial("tcp", p.addr, &tls.Config{Certificates: []tls.Certificate{pair}, InsecureSkipVerify: true}) // #nosec G402 -- the test's own server.
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	ask := func(c net.Conn) (byte, error) {
		t.Helper()
		b, err := (&network.AssociateRQ{ProtocolVersion: 1, CallingAE: "VIEWER", CalledAE: "ONE", ApplicationContextUID: "1.2.840.10008.3.1.1.1",
			PresentationContexts: []network.PresentationContextItem{{ID: 1, AbstractSyntax: network.StudyRootQueryRetrieveFind,
				TransferSyntaxes: []string{network.ImplicitVRLittleEndianUID}}},
			UserInformation: network.UserInformationItem{MaxPDULength: 16384, ImplementationClassUID: "1.2.3.4"}}).Encode()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Write(b); err != nil {
			return 0, err
		}
		return firstPDU(c, callFor)
	}

	waits := connect()
	restart()
	if first, err := ask(waits); err != nil || first != network.PDUTypeAssociateAC {
		t.Errorf("a caller through a restart with the same files is answered %02X, %v, want accepted", first, err)
	}

	waits, open := connect(), connect()
	if first, err := ask(open); err != nil || first != network.PDUTypeAssociateAC {
		t.Fatalf("a caller before the CA is taken away is answered %02X, %v", first, err)
	}
	clientPair(t, filepath.Join(dir, "clients.pem"))
	for _, b := range []*behind{one, two} {
		var again interface{ Restart() bool }
		if err := b.l.Check(time.Now()); !errors.As(err, &again) || !again.Restart() {
			t.Errorf("a receiver of the port is checked %v after the CA changed, want a restart", err)
		}
	}
	restart()
	if first, err := ask(waits); err == nil {
		t.Errorf("a caller proved by the CA taken away is answered %02X, want its connection closed", first)
	}
	_ = open.SetReadDeadline(time.Now().Add(callFor))
	if _, err := io.Copy(io.Discard, open); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("an association open when the CA was taken away is still open after the restart")
	}
}
