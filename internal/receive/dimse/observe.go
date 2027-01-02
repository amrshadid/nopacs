// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"net"
	"slices"
	"strings"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// observe reports the refusals the library makes outside admission, which
// only its events show:
//
//   - an association accepted with every presentation context rejected
//     (PS3.8 9.3.3.2: abstract syntax or transfer syntaxes not supported),
//     on which nothing can be sent: no_acceptable_context;
//   - an A-ABORT this side sent (PS3.8 9.3.8) because the caller broke the
//     protocol or a bound, or went quiet past the timers of PS3.8 9.1.5:
//     protocol_error. An abort for any other cause is the server's own
//     doing and no fault of the caller's: a handler that panicked is logged
//     as the server's failure, and one made by stopping is not reported;
//   - a TLS handshake that failed before any association was asked for:
//     tls_failed, with the caller's address and no AE titles.
//
// The library calls the handlers on the connection's goroutine; each only
// builds the caller and hands it to Report, which does not block.
func (l *Listener) observe(events *network.EventManager) {
	events.On(network.EVTAssocAccepted, func(e *network.Event) {
		if e.Role != "SCP" {
			return
		}
		var proposed []string
		for _, c := range e.PresentationContexts() {
			if c.Result == network.PCResultAcceptance {
				return
			}
			proposed = append(proposed, c.AbstractSyntax)
		}
		l.cfg.NoContext(eventCaller(e), proposedClasses(proposed))
	})
	observeFaults(events, l.cfg.Report, func() {
		l.log.Error("receiver: an association was aborted because the server failed while serving it")
	})
	// The library raises it as the request is read, before admission.
	events.On(network.EVTAssocRequested, func(e *network.Event) {
		if rq, ok := e.PDU.(*network.AssociateRQ); ok && e.Role == "SCP" {
			l.proposed(e.RemoteAddr, rq.PresentationContexts)
		}
	})
	events.On(network.EVTAssocRejected, func(e *network.Event) {
		if e.Role == "SCP" {
			l.rejected(e.RemoteAddr)
		}
	})
	// A Query/Retrieve caller's connection ending ends its association's
	// count and the certificate kept for it (conns.go).
	events.On(network.EVTConnClose, func(e *network.Event) {
		l.untrack(e.RemoteAddr)
	})
}

// observeFaults reports the callers a server aborted for breaking the
// protocol and those whose TLS handshake failed, and says when it aborted one
// for a failure of its own. failed logs a phrase only: a panic's text may
// hold what a file said.
func observeFaults(events *network.EventManager, report Report, failed func()) {
	events.On(network.EVTPDUSent, func(e *network.Event) {
		if e.PDUType != network.PDUTypeAbort || e.Role != "SCP" || e.LocalAbort == nil {
			return
		}
		switch e.LocalAbort.Cause {
		case network.AbortCauseProtocolViolation, network.AbortCauseTimeout:
			report(tenant.FailureProtocolError, eventCaller(e))
		case network.AbortCauseHandlerPanic:
			failed()
		}
	})
	events.On(network.EVTTLSHandshakeFailed, func(e *network.Event) {
		report(tenant.FailureTLSFailed, eventCaller(e))
	})
}

// proposedClasses returns the SOP classes a caller proposed as an event
// names them: each once, in the caller's order, the first
// tenant.MaxProposedClasses that are well-formed UIDs (PS3.5 9.1). What else
// a caller wrote there is its own text, and is left out.
func proposedClasses(proposed []string) []string {
	var out []string
	for _, c := range proposed {
		if c = strings.TrimRight(c, "\x00 "); !uid.Valid(c) || slices.Contains(out, c) {
			continue
		}
		if out = append(out, c); len(out) == tenant.MaxProposedClasses {
			break
		}
	}
	return out
}

// eventCaller returns who called, from an event of the association: the AE
// titles when well formed, and the host's address without its port.
func eventCaller(e *network.Event) tenant.GroupCaller {
	c := tenant.GroupCaller{}
	if ae := strings.TrimSpace(e.CallingAE); tenant.ValidateAETitle(ae) == nil {
		c.CallingAETitle = ae
	}
	if ae := strings.TrimSpace(e.CalledAE); tenant.ValidateAETitle(ae) == nil {
		c.CalledAETitle = ae
	}
	if host, _, err := net.SplitHostPort(e.RemoteAddr); err == nil {
		if addr, _ := hostOf(&net.TCPAddr{IP: net.ParseIP(host)}); addr.IsValid() {
			c.Address = addr.String()
		}
	}
	return c
}
