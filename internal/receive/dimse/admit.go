// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"context"
	"net"
	"net/netip"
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
//     (temporary-congestion), so it keeps its copies and tries again.
//
// Each refusal but the start's and the stop's is reported with its reason;
// those are the server's own doing and the receiver's health says so.
func (l *Listener) admit(_ context.Context, req *network.AssociationRequest) *network.AssociationRejection {
	addr, _ := hostOf(req.RemoteAddr)
	caller := tenant.GroupCaller{CallingAETitle: req.CallingAE, CalledAETitle: req.CalledAE}
	if addr.IsValid() {
		caller.Address = addr.String()
	}
	d := l.cfg.Receiver.DIMSE
	stores := d.Admits(req.CallingAE, addr)
	cert := leafSHA256(req.VerifiedChains)
	// A caller the Query/Retrieve block lists is admitted to query, whether
	// or not it may store; what each may negotiate is narrowed after
	// (narrow).
	queries := d.QueryRetrieve.Admits(req.CallingAE, addr, cert)
	// So is a caller the storage commitment block lists (commitment.go).
	commits := d.Commitment.Admits(req.CallingAE, addr, cert)
	// So is a caller the worklist block lists (worklist.go).
	_, worklists := d.Worklist.Admits(req.CallingAE, addr, cert)
	if !stores && !queries && !commits && !worklists {
		l.cfg.Report(tenant.FailureCallerNotAllowed, caller)
		l.cfg.Refused(refusedService(d, req.CallingAE), caller)
		// The refusal is reported once, by the one service it can be told
		// apart for: Query/Retrieve when the receiver answers it (its
		// refusal names the association, whatever the caller came for),
		// the worklist when it is the only service besides storing and
		// commitment, nothing more (the association failure above already
		// says the caller was turned away).
		_, port := hostOf(req.RemoteAddr)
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
			l.cfg.Audit(l.refusedEntry(req, addr, port))
		}
		return network.RejectCallingAE()
	}
	if worklists {
		defer l.trackWorklist(req.RemoteAddr, addr, cert)
	}
	if req.CalledAE != d.AETitle {
		l.cfg.Report(tenant.FailureCalledAETitleNotRecognized, caller)
		return network.RejectCalledAE()
	}
	if l.isStopping() {
		return network.RejectBusy()
	}
	if !stores {
		// A caller that only queries, or only asks for commitment, takes no
		// file, so a full disk or the tenant's incoming limit is no reason
		// to turn it away.
		l.trackAs(req.RemoteAddr, addr, cert, queries)
		return nil
	}
	if f := l.cfg.Refusal(); f != "" {
		l.cfg.Report(f, caller)
		return network.RejectBusy()
	}
	if queries || commits || cert != "" {
		// A storing caller's certificate is kept too: a rejection note it
		// sends may be applied for the certificate alone (callerOf).
		l.trackAs(req.RemoteAddr, addr, cert, queries)
	}
	return nil
}

// refusedService returns the service a caller of aeTitle that no rule of
// the receiver admitted is recorded as refused: Query/Retrieve when a rule
// of its block names the title (the caller is a viewer calling from an
// address, or without a certificate, the rule does not admit), the
// worklist likewise, storage otherwise. A title is what a caller chose to
// send, so it only says which list a person should look at; nothing is
// admitted by it.
func refusedService(d tenant.DIMSEReceiver, aeTitle string) tenant.RefusedService {
	if d.QueryRetrieve != nil && namesTitle(d.QueryRetrieve.Callers, aeTitle) {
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
)

// refusedEntry returns the audit entry of an association refused to a
// caller no rule of the receiver lists: who called (its titles, as far as
// they are valid AE titles, and its address with its port), at which
// receiver, when. It holds nothing of a patient: no association has been
// made.
func (l *Listener) refusedEntry(req *network.AssociationRequest, addr netip.Addr, port uint16) master.AuditEntry {
	details := map[string]string{}
	if tenant.ValidateAETitle(req.CallingAE) == nil {
		details[detailCallingAE] = req.CallingAE
	}
	if tenant.ValidateAETitle(req.CalledAE) == nil {
		details[detailCalledAE] = req.CalledAE
	}
	e := master.AuditEntry{ID: randid.ID(), Time: time.Now().UTC().Truncate(time.Microsecond), Method: refusedMethod,
		TenantName: l.cfg.Tenant, Object: l.cfg.Receiver.Name, Outcome: master.OutcomeRefused, Reason: refusedReason, Details: details}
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
