package dimse

import (
	"context"
	"net"
	"net/netip"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/qr"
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
	if queries || commits {
		l.trackAs(req.RemoteAddr, addr, cert, queries)
	}
	return nil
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

// callerOf returns who called, as a received file records it: the AE titles
// and the address with its port.
func callerOf(callingAE, calledAE string, remote net.Addr) tenant.Caller {
	c := tenant.Caller{}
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
