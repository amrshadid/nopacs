// SPDX-License-Identifier: Apache-2.0

package send

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// testCA is an authority of a test, which issues its peers' certificates.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

// newTestCA makes an authority of its own.
func newTestCA(t *testing.T) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test authority"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &testCA{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// issue returns a server certificate for the DNS name host.
func (ca *testCA) issue(t *testing.T, host string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// tlsFront is a TLS endpoint before a plain DIMSE peer: it completes the
// server handshake with its certificate, records the server name each
// client asked for (SNI), and relays the connection's bytes to the peer.
type tlsFront struct {
	mu    sync.Mutex
	names []string
}

// start listens on a free loopback port and returns its address.
func (f *tlsFront) start(t *testing.T, cert tls.Certificate, peer string) string {
	t.Helper()
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert},
		GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			f.mu.Lock()
			f.names = append(f.names, h.ServerName)
			f.mu.Unlock()
			return nil, nil
		}}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				if err := c.(*tls.Conn).Handshake(); err != nil {
					return
				}
				p, err := net.Dial("tcp", peer)
				if err != nil {
					return
				}
				defer func() { _ = p.Close() }()
				go func() { _, _ = io.Copy(p, c) }()
				_, _ = io.Copy(c, p)
			}()
		}
	}()
	return ln.Addr().String()
}

// serverNames returns the server names the clients asked for.
func (f *tlsFront) serverNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.names...)
}

// silentPeer listens on a free loopback port, accepts every connection and
// never writes a byte, and returns its address.
func silentPeer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var held []net.Conn
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range held {
			_ = c.Close()
		}
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, c)
			mu.Unlock()
		}
	}()
	return ln.Addr().String()
}

// TestADIMSESenderOverTLS guards a DIMSE sender's TLS connection (TLS 1.2
// at least, BCP 195): with the peer's authority in its CA file and the name the peer's
// certificate is issued for, the handshake asks for that name (SNI) and the
// study is stored; a certificate of another authority, or issued for
// another name, fails as tls_failed with the certificate phrase; a peer
// that does not speak TLS fails as tls_failed and is never sent a plain
// association; a peer that never answers the handshake is unreachable once
// the connect timeout passes. Nothing is stored at a peer the handshake did
// not verify.
func TestADIMSESenderOverTLS(t *testing.T) {
	const host = "peer.example"
	ca, other := newTestCA(t), newTestCA(t)
	setup := func(t *testing.T, addr string, tlsOf *tenant.SenderTLS) (*fixture, tenant.Job, *Supervisor) {
		t.Helper()
		f := newFixture(t)
		dir := filepath.Join(f.dir, "tls", "lab")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, b := range map[string][]byte{"ca.pem": ca.pem, "other.pem": other.pem} {
			if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		f.archive("stu-1", seriesFiles{"mr", generated(t, 2, 256)})
		f.addDIMSE("peer", addr, func(s *tenant.Sender) {
			s.DIMSE.TLS = tlsOf
			s.ConnectTimeout = time.Second
		})
		job := f.createJob("peer", "stu-1")
		return f, job, f.start(f.config())
	}
	fails := func(t *testing.T, s *Supervisor, fault tenant.SenderFault, detail string) {
		t.Helper()
		var last tenant.SenderHealthChanged
		waitFor(t, 30*time.Second, "the sender's fault "+string(fault), func() bool {
			last, _ = s.Health("lab", "peer")
			return last.Fault == fault && last.Detail == detail
		})
	}

	t.Run("trusted", func(t *testing.T) {
		peer := &dimsePeer{}
		front := &tlsFront{}
		addr := front.start(t, ca.issue(t, host), startPeer(t, peer))
		f, job, s := setup(t, addr, &tenant.SenderTLS{CAFile: "ca.pem", ServerName: host})
		if j := f.waitJob(s, job.ID, 30*time.Second, ended); j.State != tenant.JobDone || j.Counts.InstancesSent != 2 {
			t.Fatalf("job %s %+v, want done with 2 sent over TLS", j.State, j.Counts)
		}
		if peer.arrivals() != 2 {
			t.Errorf("the peer took %d instances, want 2", peer.arrivals())
		}
		for _, n := range front.serverNames() {
			if n != host {
				t.Errorf("a handshake asked for the server name %q, want %q", n, host)
			}
		}
		if len(front.serverNames()) == 0 {
			t.Error("no handshake reached the peer")
		}
	})
	for _, c := range []struct {
		name string
		tls  tenant.SenderTLS
	}{
		{"unknown authority", tenant.SenderTLS{CAFile: "other.pem", ServerName: host}},
		{"wrong host name", tenant.SenderTLS{CAFile: "ca.pem", ServerName: "elsewhere.example"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			peer := &dimsePeer{}
			addr := (&tlsFront{}).start(t, ca.issue(t, host), startPeer(t, peer))
			_, _, s := setup(t, addr, &c.tls)
			fails(t, s, tenant.SenderFaultTLSFailed, phraseCertificate)
			if peer.arrivals() != 0 {
				t.Errorf("a peer whose certificate did not verify took %d instances", peer.arrivals())
			}
		})
	}
	t.Run("plaintext peer", func(t *testing.T) {
		peer := &dimsePeer{}
		_, _, s := setup(t, startPeer(t, peer), &tenant.SenderTLS{CAFile: "ca.pem", ServerName: host})
		fails(t, s, tenant.SenderFaultTLSFailed, phraseTLSHandshake)
		if peer.arrivals() != 0 {
			t.Errorf("a peer that speaks no TLS took %d instances in plain", peer.arrivals())
		}
	})
	t.Run("silent peer", func(t *testing.T) {
		_, _, s := setup(t, silentPeer(t), &tenant.SenderTLS{CAFile: "ca.pem", ServerName: host})
		fails(t, s, tenant.SenderFaultUnreachable, phraseUnreachable)
	})
}
