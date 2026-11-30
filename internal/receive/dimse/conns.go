package dimse

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/qr"
)

// The library shows a caller's verified certificate chains to admission
// alone (network.AssociationRequest.VerifiedChains); a C-FIND, C-MOVE or
// C-GET handler sees the association's addresses and titles. So the
// listener keeps, for each connection a Query/Retrieve block admitted, the
// certificate it was admitted with, by the connection's remote address
// (host and port, one connection's at a time), and forgets it when the
// connection closes. The same entry counts the caller's associations open
// against qr.caller-associations.

// conns are the connections of Query/Retrieve callers now open.
type conns struct {
	mu sync.Mutex
	m  map[string]connCaller
}

// connCaller is one connection's caller, and the cancels of the
// operations running on it.
type connCaller struct {
	addr    netip.Addr
	cert    string
	cancels map[uint64]context.CancelFunc
}

// opSeq numbers the operations bound to a connection (bindOp).
var opSeq atomic.Uint64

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

// track keeps the caller of the connection from remote, admitted to
// Query/Retrieve with cert, and counts its association open.
func (l *Listener) track(remote net.Addr, addr netip.Addr, cert string) {
	if remote == nil || l.qr == nil {
		return
	}
	l.conns.mu.Lock()
	if l.conns.m == nil {
		l.conns.m = map[string]connCaller{}
	}
	_, had := l.conns.m[remote.String()]
	l.conns.m[remote.String()] = connCaller{addr: addr, cert: cert, cancels: map[uint64]context.CancelFunc{}}
	l.conns.mu.Unlock()
	if !had {
		l.qr.Opened(addr, cert)
	}
}

// untrack forgets the connection from remote when it closes.
func (l *Listener) untrack(remote string) {
	l.conns.mu.Lock()
	c, had := l.conns.m[remote]
	delete(l.conns.m, remote)
	l.conns.mu.Unlock()
	for _, cancel := range c.cancels {
		cancel()
	}
	if had && l.qr != nil {
		l.qr.Closed(c.addr, c.cert)
	}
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

// cancelOps cancels the operations running on the connection from remote,
// keeping its caller: an association aborted ends what runs on it before
// its connection closes, which the library does only once they have ended.
func (l *Listener) cancelOps(remote string) {
	l.conns.mu.Lock()
	c := l.conns.m[remote]
	cancels := make([]context.CancelFunc, 0, len(c.cancels))
	for _, cancel := range c.cancels {
		cancels = append(cancels, cancel)
	}
	l.conns.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// bindOp returns ctx canceled also when the connection of the association
// info closes, and the release to call when the operation ends. The DICOM
// library does not cancel a streaming operation's context when its peer
// aborts the association: a handler blocked handing it an answer would wait
// for a reader that is gone, the association would never end, and a stop of
// the listener, which waits for associations, never would either. A
// connection's close is its end, whatever the library's state.
func (l *Listener) bindOp(ctx context.Context, info *network.AssociationInfo) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	if info == nil || info.RemoteAddr == nil {
		return ctx, cancel
	}
	key, id := info.RemoteAddr.String(), opSeq.Add(1)
	l.conns.mu.Lock()
	c, ok := l.conns.m[key]
	if ok {
		c.cancels[id] = cancel
	}
	l.conns.mu.Unlock()
	return ctx, func() {
		cancel()
		l.conns.mu.Lock()
		if c, ok := l.conns.m[key]; ok {
			delete(c.cancels, id)
		}
		l.conns.mu.Unlock()
	}
}
