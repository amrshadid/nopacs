// SPDX-License-Identifier: Apache-2.0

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

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/tenant"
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
// against qr.caller-associations, and, for a rule of the block with a limit
// of its own, against that.

// conns are the connections of Query/Retrieve callers now open.
type conns struct {
	mu sync.Mutex
	m  map[string]connCaller
	// noQR are the connections whose association request proposed no
	// Query/Retrieve class, kept when a rule of the block has a limit of its
	// own; one not here is taken as asking for it.
	noQR map[string]bool
	// byRule counts the associations open that a rule's own limit counts, by
	// the rule's place in the block's callers.
	byRule map[int]int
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
	// rule is the place, plus one, of the block's rule whose own limit counts
	// the association; 0 for none.
	rule int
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
	l.conns.m[remote.String()] = connCaller{addr: addr, cert: cert, counted: counted, wl: prev.wl, rule: prev.rule}
	l.conns.mu.Unlock()
	if counted && !prev.counted {
		l.qr.Opened(addr, cert)
	}
}

// untrack forgets the connection from remote when it closes.
func (l *Listener) untrack(remote string) {
	l.conns.mu.Lock()
	l.conns.giveRuleBack(remote)
	c, had := l.conns.m[remote]
	delete(l.conns.m, remote)
	delete(l.conns.noQR, remote)
	l.conns.mu.Unlock()
	if had {
		l.giveBack(c)
	}
}

// giveRuleBack gives back the place the association on the connection from
// remote holds of its rule's own limit, if it holds one: once, since the entry
// then says it holds none. The caller holds mu.
func (c *conns) giveRuleBack(remote string) {
	e := c.m[remote]
	if e.rule == 0 {
		return
	}
	if c.byRule[e.rule-1]--; c.byRule[e.rule-1] <= 0 {
		delete(c.byRule, e.rule-1)
	}
	e.rule = 0
	c.m[remote] = e
}

// rejected gives back the places of an association that was rejected after it
// was admitted, with no class it may use or by a later check: its rule's, and
// those it holds of qr.caller-associations. Its caller may keep the connection
// open for the ARTIM timer (PS3.8 9.1.5), and would be refused its next
// association, or keep another caller out, for as long. The connection's own
// entry stays until it closes, and then gives back nothing more.
func (l *Listener) rejected(remote string) {
	l.conns.mu.Lock()
	l.conns.giveRuleBack(remote)
	c, had := l.conns.m[remote]
	if had {
		kept := c
		kept.counted, kept.wl = false, false
		l.conns.m[remote] = kept
	}
	l.conns.mu.Unlock()
	if had {
		l.giveBack(c)
	}
}

// giveBack tells the services that count a caller's associations that the one
// c stands for no longer counts.
func (l *Listener) giveBack(c connCaller) {
	if c.counted && l.qr != nil {
		l.qr.Closed(c.addr, c.cert)
	}
	if c.wl && l.wl != nil {
		l.wl.Closed(worklist.Caller{Address: c.addr, CertificateSHA256: c.cert})
	}
}

// proposed notes what an association request on the connection from remote
// proposes, before it is admitted: the library shows admission who calls and
// not what for (network.AssociationRequest).
func (l *Listener) proposed(remote string, contexts []network.PresentationContextItem) {
	if !ownLimits(l.cfg.Receiver.DIMSE.QueryRetrieve) {
		return
	}
	for _, c := range contexts {
		if _, asks := qrModels[strings.Trim(c.AbstractSyntax, "\x00 ")]; asks {
			return
		}
	}
	l.conns.mu.Lock()
	defer l.conns.mu.Unlock()
	if l.conns.noQR == nil {
		l.conns.noQR = map[string]bool{}
	}
	l.conns.noQR[remote] = true
}

// ownLimits reports whether a rule of the block has a limit of associations of
// its own.
func ownLimits(q *tenant.QueryRetrieve) bool {
	if q == nil {
		return false
	}
	for _, c := range q.Callers {
		if c.MaxAssociations != 0 {
			return true
		}
	}
	return false
}

// holdRule counts an association that asks for Query/Retrieve against the own
// limit of the rule that admits its caller, or returns the rejection of one
// past it. The count and its check are one step, so callers that come together
// cannot pass it, and the place is given back once: when the association is
// rejected after all (rejected), or when the connection closes (untrack),
// however it does: a release, an abort by either side, a reset.
func (l *Listener) holdRule(ctx context.Context, req *network.AssociationRequest, addr netip.Addr, cert string, may admission) *network.AssociationRejection {
	q := l.cfg.Receiver.DIMSE.QueryRetrieve
	if !may.queries || !ownLimits(q) {
		return nil
	}
	rule, admitted := q.Rule(req.CallingAE, addr, cert)
	if !admitted || q.Callers[rule].MaxAssociations == 0 {
		return nil
	}
	if req.RemoteAddr == nil {
		// Its end could not be told from another's, so it cannot be counted.
		return rejectOverLimit()
	}
	remote := req.RemoteAddr.String()
	l.conns.mu.Lock()
	if l.conns.noQR[remote] {
		l.conns.mu.Unlock()
		return nil
	}
	// A limit that is not one, below zero, admits nobody.
	if l.conns.byRule[rule] >= q.Callers[rule].MaxAssociations {
		l.conns.mu.Unlock()
		if l.qr != nil {
			_, port := hostOf(req.RemoteAddr)
			l.qr.RefusedOverLimit(l.cfg.Receiver, qr.Caller{CallingAE: req.CallingAE, Address: addr, Port: port, TLS: l.leaf != nil,
				CertificateSHA256: cert})
		}
		return rejectOverLimit()
	}
	if l.conns.m == nil {
		l.conns.m = map[string]connCaller{}
	}
	if l.conns.byRule == nil {
		l.conns.byRule = map[int]int{}
	}
	c := l.conns.m[remote]
	c.addr, c.cert, c.rule = addr, cert, rule+1
	l.conns.m[remote] = c
	l.conns.byRule[rule]++
	l.conns.mu.Unlock()
	if ctx.Err() != nil {
		// The library gave up waiting for this answer, and the connection may
		// have closed before the place was taken: no end would give it back.
		l.untrack(remote)
		return network.RejectBusy()
	}
	return nil
}

// rejectOverLimit is the rejection of an association past a rule's limit:
// transient, so the caller tries again (PS3.8 Table 9-21).
func rejectOverLimit() *network.AssociationRejection {
	return &network.AssociationRejection{Result: network.RJResultRejectedTransient, Source: network.RJSourceServiceProviderPresentation,
		Reason: network.RJReasonLocalLimitExceeded}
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
