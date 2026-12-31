// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"os"
	"time"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// Which receiver of a port a connection is for. A port with one receiver
// asks nothing: every connection is that receiver's, untouched, as if it held
// the socket itself. A port with more, or with one that is to listen again
// (away.go), reads the connection's first PDU, the A-ASSOCIATE-RQ, and gives
// the connection, that PDU still to be read, to the server of the receiver
// whose AE title it calls, when that receiver admits the caller.
//
// Every other connection goes to the port's refuser, a server that admits
// nobody. What it answers depends on who calls and never on which title was
// called: a caller that any receiver of the port admits is told its called
// title is not recognized, whether the title is nobody's or that of a
// receiver that does not admit it; a caller no receiver admits is told its
// calling title is not (PS3.8 9.3.4, Table 9-21). So neither can find the
// titles of a port by trying them. One answer more is given to a caller that
// a receiver away admits, when it calls that receiver: try again.

// requestBound is how long a connection may take to send its whole request,
// its TLS handshake included: the ARTIM timer of PS3.8 9.1.5, as the library
// has it for a server's own connections.
const requestBound = network.DefaultARTIMTimeout

// maxRequest bounds what is read of a connection to find its request: the
// longest A-ASSOCIATE-RQ the library reads, with its header (PS3.8 9.3.1).
const maxRequest = int64(network.MaxAssociatePDULength) + 6

// take starts on a connection just accepted.
func (p *port) take(c net.Conn) {
	p.mu.Lock()
	conf, by := p.tls, p.trust
	if len(p.members) == 0 || len(p.members) == 1 && len(p.away) == 0 {
		var only *feed
		for _, f := range p.members {
			only = f
		}
		p.mu.Unlock()
		if only == nil {
			_ = c.Close()
			return
		}
		if conf != nil {
			c = tls.Server(c, conf)
		}
		only.give(c)
		return
	}
	leave := p.room.enter(c.RemoteAddr())
	if leave == nil {
		p.mu.Unlock()
		_ = c.Close()
		return
	}
	p.asking[c] = true
	p.work.Add(1)
	p.mu.Unlock()
	go func() {
		defer p.work.Done()
		// What a caller sends is read here, outside the library's own
		// goroutine for a connection: a fault met in it ends this
		// connection and not the server, as there.
		defer func() {
			if recover() != nil {
				_ = c.Close()
				p.teller().log.Error("receiver: a connection was closed because the server failed while reading its request", "port", p.number)
			}
		}()
		to, conn := func() (*feed, net.Conn) {
			defer func() {
				leave()
				p.mu.Lock()
				delete(p.asking, c)
				p.mu.Unlock()
			}()
			return p.ask(c, conf, by)
		}()
		if to == nil {
			_ = c.Close()
			return
		}
		to.give(conn)
	}()
}

// ask reads the request of a connection of a shared port and returns the
// feed it goes to and the connection as that server is to read it, from its
// first byte. No feed is a connection to close: one that sent no whole
// request in time, which PS3.8 9.2 (AA-2) closes with no answer, or one whose
// handshake no longer counts (route). by is what conf verifies callers by.
func (p *port) ask(raw net.Conn, conf *tls.Config, by trust) (*feed, net.Conn) {
	if raw.SetDeadline(time.Now().Add(requestBound)) != nil {
		return nil, nil
	}
	conn, cert := raw, ""
	if conf != nil {
		tc := tls.Server(raw, conf)
		if err := tc.HandshakeContext(context.Background()); err != nil {
			// The refuser meets the same failure when it reads, and reports
			// it: no title was ever read, so it is no receiver's.
			_ = raw.SetDeadline(time.Time{})
			return p.refuser.feed, tc
		}
		conn, cert = tc, leafSHA256(tc.ConnectionState().VerifiedChains)
	}
	var read bytes.Buffer
	pdu, err := network.DecodePDU(io.TeeReader(io.LimitReader(conn, maxRequest), &read))
	if errors.Is(err, os.ErrDeadlineExceeded) || raw.SetDeadline(time.Time{}) != nil {
		return nil, nil
	}
	asked := &askedConn{Conn: conn, unread: read.Bytes(), remote: provenAddr{Addr: conn.RemoteAddr(), cert: cert}}
	rq, ok := pdu.(*network.AssociateRQ)
	if err != nil || !ok {
		// Not a request: the library answers it as the standard says.
		return p.refuser.feed, asked
	}
	if p.asked != nil {
		p.asked()
	}
	return p.route(rq.CallingAE, rq.CalledAE, asked.remote, by), asked
}

// route returns the feed of the receiver a request is for: the one place a
// port chooses. It is the receiver whose AE title is the title called, with
// its insignificant spaces taken off (PS3.5 6.2) and compared exactly, and
// only when that receiver admits the caller; otherwise the refuser. When the
// others have left the port since the connection came, it is the one left's,
// which answers as a receiver alone does, unless another is to listen again.
//
// by is what the connection's handshake verified the caller by. When the port
// has another client CA since, or asks for certificates where it did not, the
// caller has proved nothing that counts now, and nil closes its connection, as
// the restart of a receiver alone on its port does: a CA taken away must admit
// nobody, however long before the caller had connected. A restart with the
// files unchanged changes nothing here.
func (p *port) route(calling, called string, remote net.Addr, by trust) *feed {
	calling, one := network.CleanAETitle(calling)
	called, two := network.CleanAETitle(called)
	p.mu.RLock()
	defer p.mu.RUnlock()
	if by != p.trust {
		return nil
	}
	if len(p.members) == 1 && len(p.away) == 0 {
		for _, f := range p.members {
			return f
		}
	}
	f := p.members[called]
	if !one || !two || f == nil {
		return p.refuser.feed
	}
	if !f.l.admits(calling, remote, certOf(nil, remote)).any() {
		return p.refuser.feed
	}
	return f
}

// provenAddr is the remote address of a connection whose handshake the port
// made, with the certificate it proved, as leafSHA256 writes it. The library
// shows a server the verified chain of a *tls.Conn only, which a connection
// already read from cannot be.
type provenAddr struct {
	net.Addr
	cert string
}

// askedConn is a connection whose first bytes were read to find its receiver
// and are read again by the receiver's server.
type askedConn struct {
	net.Conn
	unread []byte
	remote provenAddr
}

// Read returns the bytes read before, then the connection's.
func (c *askedConn) Read(b []byte) (int, error) {
	if len(c.unread) == 0 {
		return c.Conn.Read(b)
	}
	n := copy(b, c.unread)
	if c.unread = c.unread[n:]; len(c.unread) == 0 {
		c.unread = nil
	}
	return n, nil
}

// RemoteAddr returns the caller's address with the certificate it proved.
func (c *askedConn) RemoteAddr() net.Addr { return c.remote }

// CloseWrite ends this side's sending, which the library does after an
// A-ABORT so that the caller reads it.
func (c *askedConn) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return nil
}

// refuser is a port's server for the connections no receiver is to have.
type refuser struct {
	feed *feed
	srv  *network.Server
}

// newRefuser starts p's refuser. It serves nothing: it admits nobody, and
// would offer Verification alone if it did.
func newRefuser(p *port) (*refuser, error) {
	events := network.NewEventManager()
	observeFaults(events, func(f tenant.AssociationFailure, c tenant.GroupCaller) { p.report(f, c) }, func() {
		p.teller().log.Error("receiver: an association was aborted because the server failed while refusing it")
	})
	f := &feed{port: p, conns: make(chan net.Conn), done: make(chan struct{})}
	srv, err := network.StartServerOn(context.Background(), network.SCPConfig{
		AETitle: "REFUSED", AcceptAnyCalledAE: true, Admit: p.refuse, MaxAssociations: DefaultMaxAssociations,
		AbstractSyntaxes: []string{network.VerificationSOPClassUID}, Network: listenerNetwork(tenant.DefaultMaxFileBytes),
		Events: events, Logger: discard,
	}, &network.EchoHandler{}, f)
	if err != nil {
		return nil, err
	}
	return &refuser{feed: f, srv: srv}, nil
}

// stop ends the refuser and the connections it still holds, each answered
// already or never to be.
func (r *refuser) stop() { r.srv.Stop() }

// refuse answers a request no receiver of the port is to have, always with a
// refusal. Every receiver, those away too, is asked whether it admits the
// caller, whichever title was called, so that the answer and the work are the
// same for a title that exists and one that does not.
func (p *port) refuse(_ context.Context, req *network.AssociationRequest) *network.AssociationRejection {
	cert := certOf(req.VerifiedChains, req.RemoteAddr)
	var named *feed
	known, chosen := false, false
	feeds, away := p.feeds(), p.awayNow()
	for _, f := range feeds {
		admits := f.l.admits(req.CallingAE, req.RemoteAddr, cert).any()
		known = known || admits
		if f.l.cfg.Receiver.DIMSE.AETitle == req.CalledAE {
			named, chosen = f, admits
		}
	}
	unavailable := false
	for title, l := range away {
		admits := l.admits(req.CallingAE, req.RemoteAddr, cert).any()
		known = known || admits
		unavailable = unavailable || admits && title == req.CalledAE && named == nil
	}
	switch {
	case unavailable:
		away[req.CalledAE].cfg.Report(tenant.FailureReceiverUnavailable, requestCaller(req))
		return network.RejectBusy()
	case chosen || len(feeds) == 0:
		// The receiver called started, or the last one left, since the
		// connection was read: the caller tries again and finds it so.
		return network.RejectBusy()
	case named != nil:
		// The receiver exists and does not admit the caller: its own refusal
		// to report, record and audit.
		named.l.refuse(req, cert)
	case known:
		p.report(tenant.FailureCalledAETitleNotRecognized, requestCaller(req))
	default:
		p.report(tenant.FailureCallerNotAllowed, requestCaller(req))
		t := p.teller()
		addr, from := hostOf(req.RemoteAddr)
		t.audit(refusedEntry(t.tenant, "", req, addr, from, p.number))
	}
	if known {
		return network.RejectCalledAE()
	}
	return network.RejectCallingAE()
}

// awayNow returns the receivers that are to listen on the port again, by AE
// title.
func (p *port) awayNow() map[string]*Listener {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.away
}

// teller returns where the port says what is no receiver's.
func (p *port) teller() portTeller {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.tell
}

// report tells of a caller turned away at the port and at no receiver of it.
func (p *port) report(f tenant.AssociationFailure, c tenant.GroupCaller) {
	p.teller().report(p.number, f, c)
}
