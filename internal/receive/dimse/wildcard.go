// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"errors"
	"net"
	"strconv"
	"sync"
)

// listenEvery returns a listener of the port on every address of both
// families: one socket on the IPv4 wildcard 0.0.0.0 and one on the IPv6
// wildcard [::] that takes IPv6 alone (Go sets IPV6_V6ONLY for "tcp6"),
// both held from the moment each is bound until the listener is closed.
//
// One dual-stack socket on [::] is not used: on macOS and the BSDs it binds
// beside another program that holds the port on 0.0.0.0, which then takes
// every IPv4 caller while the receiver shows up, and a check of 0.0.0.0
// before that bind leaves the port free for a moment. Holding 0.0.0.0
// itself, any program already there refuses this bind (address in use),
// and one that comes later is refused its own.
//
// Port 0 asks the system for a port: the IPv6 socket takes the one IPv4 was
// given, tried again on another when that one is taken for IPv6. A host
// with no IPv6 is served over IPv4 alone; a port taken for IPv6 or not
// permitted is an error, nothing left bound. between, when not nil, runs
// after the IPv4 bind and before the IPv6 one, with the port (a test seam).
func listenEvery(port int, between func(port int)) (net.Listener, error) {
	tries := 1
	if port == 0 {
		tries = 3
	}
	var err error
	for range tries {
		var v4, v6 net.Listener
		// #nosec G102 -- a receiver with no bind address listens on every
		// address, as its configuration says.
		v4, err = net.Listen("tcp4", net.JoinHostPort("0.0.0.0", strconv.Itoa(port)))
		if err != nil {
			return nil, err
		}
		given := v4.Addr().(*net.TCPAddr).Port
		if between != nil {
			between(given)
		}
		v6, err = net.Listen("tcp6", net.JoinHostPort("::", strconv.Itoa(given)))
		switch {
		case err == nil:
			return newBothFamilies(v4, v6), nil
		case addrInUse(err) && port == 0:
			_ = v4.Close()
			continue
		case addrInUse(err), permissionDenied(err):
			_ = v4.Close()
			return nil, err
		default:
			// No IPv6 on this host: IPv4 is every address there is.
			return v4, nil
		}
	}
	return nil, err
}

// bothFamilies is one net.Listener over the two sockets of listenEvery:
// Accept answers a connection from either, as it comes.
type bothFamilies struct {
	v4, v6 net.Listener
	// conns and errs carry what each socket's accept loop got; done ends
	// the loops and every Accept waiting.
	conns chan net.Conn
	errs  chan error
	done  chan struct{}
	once  sync.Once
}

// newBothFamilies starts an accept loop on each socket.
func newBothFamilies(v4, v6 net.Listener) *bothFamilies {
	b := &bothFamilies{v4: v4, v6: v6, conns: make(chan net.Conn), errs: make(chan error), done: make(chan struct{})}
	go b.loop(v4)
	go b.loop(v6)
	return b
}

// loop hands each connection ln accepts to Accept, and each failure but its
// close, which the caller retries as it would a single socket's (running
// out of descriptors may pass). A connection nobody takes, once the
// listener is closed, is closed.
func (b *bothFamilies) loop(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			select {
			case b.errs <- err:
				continue
			case <-b.done:
				return
			}
		}
		select {
		case b.conns <- c:
		case <-b.done:
			_ = c.Close()
			return
		}
	}
}

// Accept returns the next connection from either family.
func (b *bothFamilies) Accept() (net.Conn, error) {
	select {
	case c := <-b.conns:
		return c, nil
	case err := <-b.errs:
		return nil, err
	case <-b.done:
		return nil, &net.OpError{Op: "accept", Net: "tcp", Addr: b.Addr(), Err: net.ErrClosed}
	}
}

// Close closes both sockets; a second Close does nothing.
func (b *bothFamilies) Close() error {
	var err error
	b.once.Do(func() {
		close(b.done)
		err = errors.Join(b.v4.Close(), b.v6.Close())
	})
	return err
}

// Addr returns the IPv6 wildcard's address, [::] and the port both share.
func (b *bothFamilies) Addr() net.Addr { return b.v6.Addr() }
