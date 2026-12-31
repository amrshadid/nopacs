// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"net"
	"net/netip"
	"strings"
	"sync"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// The library shows a caller's verified certificate chains to admission
// alone (network.AssociationRequest.VerifiedChains); a C-FIND, C-MOVE or
// C-GET handler, or a C-STORE's, sees the association's addresses and
// titles. So the listener keeps, for each connection a Query/Retrieve block
// admitted and each that proved a certificate, the certificate it was
// admitted with, by the connection's remote address
// (host and port, one connection's at a time), and forgets it when the
// connection closes. The same entry counts the caller's associations open
// against qr.caller-associations.

// conns are the connections of Query/Retrieve callers now open.
type conns struct {
	mu sync.Mutex
	m  map[string]connCaller
}

// connCaller is one connection's caller; counted says its association is
// counted against qr.caller-associations (a caller admitted only to ask
// for storage commitment is kept for its certificate alone).
type connCaller struct {
	addr    netip.Addr
	cert    string
	counted bool
	// wl says the association is counted against the worklist block's
	// bounds (worklist.go).
	wl bool
}

// leafSHA256 returns the SHA-256 of the leaf of the first chain the TLS
// handshake verified, in lowercase hexadecimal; empty for none (plain TCP,
// no certificate, or one that was not verified).
func leafSHA256(chains [][]*x509.Certificate) string {
	if len(chains) == 0 || len(chains[0]) == 0 {
		return ""
	}
	sum := sha256.Sum256(chains[0][0].Raw)
	return hex.EncodeToString(sum[:])
}

// certOf returns the certificate a caller proved, as leafSHA256 writes it:
// from the verified chains the library shows, or, on a connection a shared
// port made the handshake of, from its address (provenAddr).
func certOf(chains [][]*x509.Certificate, remote net.Addr) string {
	if a, ok := remote.(provenAddr); ok {
		return a.cert
	}
	return leafSHA256(chains)
}

// track keeps the caller of the connection from remote, admitted to
// Query/Retrieve with cert, and counts its association open.
func (l *Listener) track(remote net.Addr, addr netip.Addr, cert string) {
	l.trackAs(remote, addr, cert, true)
}

// trackAs keeps the caller of the connection from remote with cert, and,
// when counted, counts its association open against the Query/Retrieve
// bounds.
func (l *Listener) trackAs(remote net.Addr, addr netip.Addr, cert string, counted bool) {
	counted = counted && l.qr != nil
	// A certificate is kept for every connection that proved one, a storing
	// caller's included: a rejection note's caller may be named by it, and
	// the store's handler sees no TLS state of its own (callerOn, certOn).
	if remote == nil || (!counted && l.commit == nil && cert == "") {
		return
	}
	l.conns.mu.Lock()
	if l.conns.m == nil {
		l.conns.m = map[string]connCaller{}
	}
	prev := l.conns.m[remote.String()]
	counted = counted || prev.counted
	l.conns.m[remote.String()] = connCaller{addr: addr, cert: cert, counted: counted, wl: prev.wl}
	l.conns.mu.Unlock()
	if counted && !prev.counted {
		l.qr.Opened(addr, cert)
	}
}

// untrack forgets the connection from remote when it closes.
func (l *Listener) untrack(remote string) {
	l.conns.mu.Lock()
	c, had := l.conns.m[remote]
	delete(l.conns.m, remote)
	l.conns.mu.Unlock()
	if had && c.counted && l.qr != nil {
		l.qr.Closed(c.addr, c.cert)
	}
	if had && c.wl && l.wl != nil {
		l.wl.Closed(worklist.Caller{Address: c.addr, CertificateSHA256: c.cert})
	}
}

// trackWorklist keeps the caller of the connection from remote, admitted
// to the worklist block with cert, and counts its association open against
// the block's bounds.
func (l *Listener) trackWorklist(remote net.Addr, addr netip.Addr, cert string) {
	if remote == nil || l.wl == nil {
		return
	}
	l.conns.mu.Lock()
	if l.conns.m == nil {
		l.conns.m = map[string]connCaller{}
	}
	prev := l.conns.m[remote.String()]
	if prev.wl {
		l.conns.mu.Unlock()
		return
	}
	prev.addr, prev.cert, prev.wl = addr, cert, true
	l.conns.m[remote.String()] = prev
	l.conns.mu.Unlock()
	l.wl.Opened(worklist.Caller{Address: addr, CertificateSHA256: cert})
}

// certOn returns the SHA-256 of the verified certificate the connection of
// an association was admitted with, empty for none.
func (l *Listener) certOn(info *network.AssociationInfo) string {
	if info == nil || info.RemoteAddr == nil {
		return ""
	}
	l.conns.mu.Lock()
	defer l.conns.mu.Unlock()
	return l.conns.m[info.RemoteAddr.String()].cert
}

// callerOn returns the Query/Retrieve caller of an association: its
// title and address, whether the listener runs TLS, and the certificate
// its connection was admitted with.
func (l *Listener) callerOn(info *network.AssociationInfo) qr.Caller {
	if info == nil {
		return qr.Caller{TLS: l.leaf != nil}
	}
	addr, port := hostOf(info.RemoteAddr)
	c := qr.Caller{CallingAE: strings.TrimSpace(info.CallingAE), Address: addr, Port: port, TLS: l.leaf != nil}
	if info.RemoteAddr != nil {
		l.conns.mu.Lock()
		c.CertificateSHA256 = l.conns.m[info.RemoteAddr.String()].cert
		l.conns.mu.Unlock()
	}
	return c
}
