// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Receivers that share a port. The port's socket belongs to none of them: it
// is a port of a Ports, open while at least one receiver listens on it, and
// each receiver keeps a server of its own behind it, with its own callers,
// SOP classes, transfer syntaxes, sizes, count of associations and drain. So
// one receiver starts and stops without touching the associations of the
// others, and nothing past the port knows of more than one receiver.
//
// Which receiver a connection is for is decided once, in route.go, by the
// Called AE Title of its A-ASSOCIATE-RQ (PS3.8 9.3.2). The receiver then
// compares the title with its own again (admit), so a mistake there is a
// refused association and never a file under another receiver's profile.

// Ports are the ports the DICOM receivers of one server listen on. The
// listeners given the same Ports share a port when their tenant, address and
// port are the same.
type Ports struct {
	mu   sync.Mutex
	open map[portKey]*port
	// away are the receivers that are enabled and do not listen now: one
	// that starts again, or that cannot start (away.go).
	away map[receiverKey]*Listener
}

// portKey is what makes a port one: receivers of two tenants never share it,
// so the second tenant's finds the address in use.
type portKey struct {
	tenant, address string
	number          int
}

// NewPorts returns Ports with none open.
func NewPorts() *Ports { return &Ports{open: map[portKey]*port{}, away: map[receiverKey]*Listener{}} }

// port is one open socket and the receivers behind it.
type port struct {
	place  place
	number int
	ln     net.Listener
	// refuser answers every connection no receiver is to have (route.go).
	refuser *refuser
	// done says the port is closing; work counts its goroutines.
	done chan struct{}
	work sync.WaitGroup
	room room

	mu sync.RWMutex
	// members are the receivers now listening, by AE title.
	members map[string]*feed
	// away are the receivers of the port that are to listen on it again, by
	// AE title; the map is replaced and never changed.
	away map[string]*Listener
	// tls and leaf are what a new connection's handshake is made with, those
	// of the receiver that started last: its files are the same as every
	// other's (tenant.ReceiversClash), read again when it started, so a
	// renewed certificate is served from then on.
	tls  *tls.Config
	leaf *x509.Certificate
	// trust is what tls verifies callers by (route).
	trust trust
	// asked, when set, runs before a request read is routed (seams).
	asked func()
	// asking are the connections whose request is being read (route.go).
	asking map[net.Conn]bool
	// tell is where the port says what belongs to no receiver.
	tell portTeller
}

// portTeller is where a port reports what it cannot lay at one receiver's
// door.
type portTeller struct {
	tenant string
	report ReportPort
	audit  func(master.AuditEntry)
	log    *slog.Logger
}

// trust is what a handshake proved a caller by: whether there was one, and
// the SHA-256 of the client CA file its certificate was verified against,
// empty when none is asked for.
type trust struct {
	tls bool
	ca  string
}

// join puts l behind its port, opening it for the first receiver of it, and
// returns the feed of the connections meant for l. A receiver the others on
// the port do not agree with is refused, which the stored rows do not allow
// (tenant.ReceiversClash): served anyway, one title would have two receivers.
func (ps *Ports) join(l *Listener, conf *tls.Config, leaf *x509.Certificate) (*feed, error) {
	d := l.cfg.Receiver.DIMSE
	key := portKey{l.cfg.Tenant, l.cfg.BindAddress, d.Port}
	f := &feed{l: l, conns: make(chan net.Conn), done: make(chan struct{}), leave: ps.leave, key: key}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p := ps.open[key]
	if p == nil {
		var err error
		if p, err = openPort(l); err != nil {
			return nil, err
		}
		ps.open[key] = p
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, m := range p.members {
		if err := tenant.ReceiversClash(running(l), running(m.l)); err != nil {
			return nil, &DownError{Reason: tenant.DownOther, Detail: tenant.PhraseCouldNotStart, Err: err}
		}
	}
	f.port = p
	p.members[d.AETitle] = f
	p.tls, p.leaf, p.trust = conf, leaf, trust{tls: conf != nil, ca: l.caSum}
	delete(ps.away, keyOf(l))
	p.away = ps.awayAt(p.place)
	p.tell = portTeller{tenant: l.cfg.Tenant, report: l.cfg.ReportPort, audit: l.cfg.Audit, log: l.portLog}
	if len(p.members) == 1 {
		p.work.Add(1)
		go p.accept()
	}
	return f, nil
}

// running returns l's receiver as one that is enabled, which a receiver that
// listens is, whatever its row says of it.
func running(l *Listener) tenant.Receiver {
	r := l.cfg.Receiver
	r.Enabled = true
	return r
}

// openPort binds l's address and port, with nothing accepting yet.
func openPort(l *Listener) (*port, error) {
	number := l.cfg.Receiver.DIMSE.Port
	if l.seams.anyPort {
		number = 0
	}
	var ln net.Listener
	var err error
	if l.cfg.BindAddress == "" {
		ln, err = listenEvery(number, l.seams.betweenBinds)
	} else {
		ln, err = net.Listen("tcp", net.JoinHostPort(l.cfg.BindAddress, strconv.Itoa(number)))
	}
	if err != nil {
		return nil, listenError(err)
	}
	p := &port{place: placeOf(l), asked: l.seams.asked, number: l.cfg.Receiver.DIMSE.Port, ln: ln, done: make(chan struct{}),
		members: map[string]*feed{}, asking: map[net.Conn]bool{}}
	if p.refuser, err = newRefuser(p); err != nil {
		_ = ln.Close()
		return nil, listenError(err)
	}
	return p, nil
}

// leave takes f from its port, and closes the port behind the last receiver
// of it. The associations of the others go on: they are their own servers'.
func (ps *Ports) leave(f *feed) {
	ps.mu.Lock()
	p := f.port
	p.mu.Lock()
	delete(p.members, f.l.cfg.Receiver.DIMSE.AETitle)
	ps.away[keyOf(f.l)] = f.l
	p.away = ps.awayAt(p.place)
	last := len(p.members) == 0
	if last {
		close(p.done)
		for c := range p.asking {
			_ = c.Close()
		}
	}
	p.mu.Unlock()
	if last {
		delete(ps.open, f.key)
		_ = p.ln.Close()
	}
	ps.mu.Unlock()
	if last {
		p.refuser.stop()
		p.work.Wait()
	}
}

// The pause before a failed accept is tried again doubles from the first to
// the second, as the library's own accept loop has it: running out of
// descriptors may pass.
const (
	acceptRetryMin = 5 * time.Millisecond
	acceptRetryMax = time.Second
)

// accept takes the port's connections until it closes.
func (p *port) accept() {
	defer p.work.Done()
	var delay time.Duration
	for {
		c, err := p.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			delay = min(max(2*delay, acceptRetryMin), acceptRetryMax)
			select {
			case <-p.done:
				return
			case <-time.After(delay):
			}
			continue
		}
		delay = 0
		p.take(c)
	}
}

// certificate returns the leaf certificate a new connection is served with.
func (p *port) certificate() *x509.Certificate {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.leaf
}

// feeds returns the receivers now listening.
func (p *port) feeds() []*feed {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]*feed, 0, len(p.members))
	for _, f := range p.members {
		out = append(out, f)
	}
	return out
}

// feed is the net.Listener of one receiver's server: the connections the
// port found to be the receiver's.
type feed struct {
	l     *Listener
	port  *port
	key   portKey
	leave func(*feed)
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

// give hands c to the receiver's server, or closes it when the receiver has
// stopped meanwhile.
func (f *feed) give(c net.Conn) {
	select {
	case f.conns <- c:
	case <-f.done:
		_ = c.Close()
	}
}

// Accept returns the next connection meant for the receiver.
func (f *feed) Accept() (net.Conn, error) {
	select {
	case c := <-f.conns:
		return c, nil
	case <-f.done:
		return nil, &net.OpError{Op: "accept", Net: "tcp", Addr: f.Addr(), Err: net.ErrClosed}
	}
}

// Close takes the receiver from its port; a second Close does nothing.
func (f *feed) Close() error {
	f.once.Do(func() {
		close(f.done)
		if f.leave != nil {
			f.leave(f)
		}
	})
	return nil
}

// Addr returns the address of the port's socket.
func (f *feed) Addr() net.Addr { return f.port.ln.Addr() }

// The bounds of the connections whose request a shared port reads itself, in
// all and from one address: those the library holds a server's own to. A
// caller sends its request as it connects, so only a silent one waits; past
// a bound the connection is closed with no answer, as the library closes it.
const (
	maxAsking           = 256
	maxAskingPerAddress = 64
)

// room counts the connections whose request is being read.
type room struct {
	mu   sync.Mutex
	all  int
	from map[string]int
}

// enter counts one from a, and returns what uncounts it, nil when a bound is
// reached.
func (r *room) enter(a net.Addr) func() {
	addr, _ := hostOf(a)
	host := addr.String()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.all >= maxAsking || r.from[host] >= maxAskingPerAddress {
		return nil
	}
	if r.from == nil {
		r.from = map[string]int{}
	}
	r.all++
	r.from[host]++
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.all--
		if r.from[host]--; r.from[host] == 0 {
			delete(r.from, host)
		}
	}
}
