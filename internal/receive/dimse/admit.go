// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// admit decides an association before anything is negotiated (PS3.8
// 9.3.4), in an order that tells a caller no more than it may know:
//
//  1. a caller no rule of the receiver matches is rejected permanently,
//     calling-AE-title-not-recognized, whatever title it called, so a
//     stranger cannot learn the receiver's title by trying titles;
//  2. an admitted caller that called another title is rejected
//     permanently, called-AE-title-not-recognized;
//  3. while the archive cannot take files, or the listener is starting or
//     stopping, an admitted caller is rejected as transient
//     (temporary-congestion), so it keeps its copies and tries again;
//  4. a caller that asks for Query/Retrieve while the callers its rule
//     admits hold as many such associations as the rule lets them is
//     rejected as transient too (local-limit-exceeded, as one past the
//     receiver's own bound is, PS3.8 Table 9-21). An association that asks
//     for none, such as the same host's stores, is neither counted nor
//     refused. Last, so nothing refused for another reason holds a place.
//
// Each refusal but the start's and the stop's is reported with its reason;
// those are the server's own doing and the receiver's health says so.
func (l *Listener) admit(ctx context.Context, req *network.AssociationRequest) *network.AssociationRejection {
	// Runs last, after every place is taken. The library stops waiting for an
	// answer that takes too long, and the connection may have been rejected and
	// closed meanwhile: no end would give the places back.
	defer func() {
		if ctx.Err() != nil && req.RemoteAddr != nil {
			l.untrack(req.RemoteAddr.String())
		}
	}()
	addr, _ := hostOf(req.RemoteAddr)
	d := l.cfg.Receiver.DIMSE
	cert := certOf(req.VerifiedChains, req.RemoteAddr)
	may := l.admits(req.CallingAE, req.RemoteAddr, cert)
	if !may.any() {
		l.refuse(req, cert)
		return network.RejectCallingAE()
	}
	if may.worklists {
		defer l.trackWorklist(req.RemoteAddr, addr, cert)
	}
	// Compared here whichever way the connection came: on a port of several
	// receivers it was given to this one by the same title (route), and a
	// file is never taken for a title that is not the receiver's.
	if req.CalledAE != d.AETitle {
		l.cfg.Report(tenant.FailureCalledAETitleNotRecognized, requestCaller(req))
		return network.RejectCalledAE()
	}
	if l.isStopping() {
		return network.RejectBusy()
	}
	if !may.stores {
		// A caller that only queries, or only asks for commitment, takes no
		// file, so a full disk or the tenant's incoming limit is no reason
		// to turn it away.
		if r := l.holdRule(ctx, req, addr, cert, may); r != nil {
			return r
		}
		l.trackAs(req.RemoteAddr, addr, cert, may.queries)
		return nil
	}
	if f := l.cfg.Refusal(); f != "" {
		l.cfg.Report(f, requestCaller(req))
		return network.RejectBusy()
	}
	if r := l.holdRule(ctx, req, addr, cert, may); r != nil {
		return r
	}
	if may.queries || may.commits || cert != "" {
		// A storing caller's certificate is kept too: a rejection note it
		// sends may be applied for the certificate alone (callerOf).
		l.trackAs(req.RemoteAddr, addr, cert, may.queries)
	}
	return nil
}

// admission is what the receiver's lists admit a caller to: storing, its
// Query/Retrieve block, its storage commitment block (commitment.go) and its
// worklist block (worklist.go). A caller any one of them lists is admitted;
// what it may negotiate is narrowed after (narrow).
type admission struct{ stores, queries, commits, worklists bool }

// any reports whether the caller is admitted at all.
func (a admission) any() bool { return a.stores || a.queries || a.commits || a.worklists }

// admits returns what the receiver admits a caller to, by its calling title,
// its address and the certificate it proved (certOf).
func (l *Listener) admits(calling string, remote net.Addr, cert string) admission {
	addr, _ := hostOf(remote)
	d := l.cfg.Receiver.DIMSE
	_, worklists := d.Worklist.Admits(calling, addr, cert)
	return admission{stores: d.Admits(calling, addr), queries: d.QueryRetrieve.Admits(calling, addr, cert),
		commits: d.Commitment.Admits(calling, addr, cert), worklists: worklists}
}

// refuse reports, records and audits a caller no rule of the receiver
// matches.
func (l *Listener) refuse(req *network.AssociationRequest, cert string) {
	d := l.cfg.Receiver.DIMSE
	caller := requestCaller(req)
	l.cfg.Report(tenant.FailureCallerNotAllowed, caller)
	l.cfg.Refused(refusedService(d, req.CallingAE), caller)
	// The refusal is reported once, by the one service it can be told
	// apart for: Query/Retrieve when the receiver answers it (its
	// refusal names the association, whatever the caller came for),
	// the worklist when it is the only service besides storing and
	// commitment, nothing more (the association failure above already
	// says the caller was turned away).
	addr, port := hostOf(req.RemoteAddr)
	switch {
	case d.QueryRetrieve != nil && l.qr != nil:
		l.qr.RefusedAssociation(l.cfg.Receiver, qr.Caller{CallingAE: req.CallingAE, Address: addr, Port: port,
			TLS: l.leaf != nil, CertificateSHA256: cert})
	case l.wl != nil && d.Commitment == nil:
		l.wl.RefusedAssociation(l.cfg.Receiver, worklist.Caller{CallingAE: req.CallingAE, CalledAE: req.CalledAE, Address: addr,
			Port: port, TLS: l.leaf != nil, CertificateSHA256: cert})
	default:
		// Neither service audits it, so the listener does: a refusal
		// is an access refused, audited as every one is.
		l.cfg.Audit(refusedEntry(l.cfg.Tenant, l.cfg.Receiver.Name, req, addr, port, 0))
	}
}

// requestCaller returns who asked for an association, as an event names it.
func requestCaller(req *network.AssociationRequest) tenant.GroupCaller {
	c := tenant.GroupCaller{CallingAETitle: req.CallingAE, CalledAETitle: req.CalledAE}
	if addr, _ := hostOf(req.RemoteAddr); addr.IsValid() {
		c.Address = addr.String()
	}
	return c
}

// refusedService returns the service a caller of aeTitle that no rule of
// the receiver admitted is recorded as refused: Query/Retrieve when a rule
// of its block names the title (the caller is a viewer calling from an
// address, or without a certificate, the rule does not admit), the
// worklist likewise, storage otherwise. A title is what a caller chose to
// send, so it only says which list a person should look at; nothing is
// admitted by it.
func refusedService(d tenant.DIMSEReceiver, aeTitle string) tenant.RefusedService {
	if d.QueryRetrieve != nil && namesTitle(d.QueryRetrieve.Rules(), aeTitle) {
		return tenant.RefusedQueryRetrieve
	}
	if d.Worklist != nil {
		for _, c := range d.Worklist.Callers {
			if c.Rule.CallingAETitle == aeTitle {
				return tenant.RefusedWorklist
			}
		}
	}
	return tenant.RefusedStorage
}

// namesTitle reports whether a rule of rules names the calling AE title
// aeTitle.
func namesTitle(rules []tenant.CallerRule, aeTitle string) bool {
	for _, r := range rules {
		if r.CallingAETitle == aeTitle {
			return true
		}
	}
	return false
}

// The audit entry of an association refused to a caller no rule lists: the
// method the Query/Retrieve and worklist services name the same refusal
// with, and their detail of the calling title, so one search of the audit
// log finds every such refusal whichever service recorded it.
const (
	refusedMethod   = "dimse.Associate"
	refusedReason   = "the caller is not one the receiver lists"
	detailCallingAE = "calling_ae"
	detailCalledAE  = "called_ae"
	// A shared port's own refusal (route.go).
	refusedAtPort = "the caller is not one any receiver of the port lists, and called none of them"
	detailPort    = "port"
)

// refusedEntry returns the audit entry of an association of a tenant refused
// to a caller no rule lists: who called (its titles, as far as they are valid
// AE titles, and its address with its port), at which receiver, when. A
// shared port refuses a caller whose title is no receiver's with no receiver
// and its own number, listening. It holds nothing of a patient: no
// association has been made.
func refusedEntry(tenantName, receiver string, req *network.AssociationRequest, addr netip.Addr, port uint16, listening int) master.AuditEntry {
	details := map[string]string{}
	if tenant.ValidateAETitle(req.CallingAE) == nil {
		details[detailCallingAE] = req.CallingAE
	}
	if tenant.ValidateAETitle(req.CalledAE) == nil {
		details[detailCalledAE] = req.CalledAE
	}
	reason := refusedReason
	if receiver == "" {
		details[detailPort], reason = strconv.Itoa(listening), refusedAtPort
	}
	e := master.AuditEntry{ID: randid.ID(), Time: time.Now().UTC().Truncate(time.Microsecond), Method: refusedMethod,
		TenantName: tenantName, Object: receiver, Outcome: master.OutcomeRefused, Reason: reason, Details: details}
	if addr.IsValid() {
		e.RemoteAddress = netip.AddrPortFrom(addr, port).String()
	}
	return e
}

// hostOf returns the IP address and port of a connection's remote end, the
// address unmapped from IPv4-mapped IPv6 and without a zone, so a caller
// from 192.0.2.7 on a listener of every address matches "192.0.2.0/24" and
// is written the one way a range and an event write it. The address is not
// valid when it cannot be read.
func hostOf(a net.Addr) (netip.Addr, uint16) {
	var ap netip.AddrPort
	switch v := a.(type) {
	case *net.TCPAddr:
		ap = v.AddrPort()
	case nil:
		return netip.Addr{}, 0
	default:
		p, err := netip.ParseAddrPort(v.String())
		if err != nil {
			return netip.Addr{}, 0
		}
		ap = p
	}
	return ap.Addr().Unmap().WithZone(""), ap.Port()
}

// callerOf returns who called, as a received file records it: the AE titles,
// the address with its port, and cert, the SHA-256 of the certificate the
// TLS handshake verified for the connection (empty for none), by which a
// rejection policy may name the caller (IHE RAD-66, over mutual TLS).
func callerOf(callingAE, calledAE string, remote net.Addr, cert string) tenant.Caller {
	c := tenant.Caller{CertificateSHA256: cert}
	if tenant.ValidateAETitle(callingAE) == nil {
		c.CallingAETitle = callingAE
	}
	if tenant.ValidateAETitle(calledAE) == nil {
		c.CalledAETitle = calledAE
	}
	if addr, port := hostOf(remote); addr.IsValid() {
		c.Address = netip.AddrPortFrom(addr, port).String()
	}
	return c
}
