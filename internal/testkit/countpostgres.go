// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"encoding/binary"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// CountPostgres returns an address of the database at address whose
// statements are recorded: the address of a proxy on this machine that
// passes every byte on and reads, in what the client sends, which statements
// are executed. A tracer of the driver would need a way into the driver from
// every package that counts; the wire needs none. The connection to the
// proxy is without TLS, so the address must be to a server that allows that,
// as the test servers do. The proxy ends with tb.
func CountPostgres(tb testing.TB, address string) (string, *Statements) {
	tb.Helper()
	u, err := url.Parse(address)
	if err != nil {
		tb.Fatal("the address is not a URL")
	}
	target := u.Host
	if u.Port() == "" {
		target = net.JoinHostPort(u.Hostname(), "5432")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		tb.Fatal(err)
	}
	p := &countProxy{target: target, s: &Statements{}, conns: map[net.Conn]bool{}}
	p.wg.Go(func() { p.accept(l) })
	tb.Cleanup(func() {
		_ = l.Close() // What ends the accept loop.
		p.closeAll()
		p.wg.Wait()
	})
	q := u.Query()
	q.Set("sslmode", "disable")
	u.RawQuery = q.Encode()
	u.Host = l.Addr().String()
	return u.String(), p.s
}

// countProxy passes connections on to target and records the statements
// their clients execute.
type countProxy struct {
	target string
	s      *Statements
	wg     sync.WaitGroup

	mu     sync.Mutex
	closed bool
	conns  map[net.Conn]bool
}

// accept serves each connection of l until it is closed.
func (p *countProxy) accept(l net.Listener) {
	for {
		client, err := l.Accept()
		if err != nil {
			return
		}
		p.wg.Go(func() { p.serve(client) })
	}
}

// keep remembers c so closeAll ends it, or closes it when that has run.
func (p *countProxy) keep(c net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		_ = c.Close()
		return false
	}
	p.conns[c] = true
	return true
}

// closeAll closes every connection.
func (p *countProxy) closeAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for c := range p.conns {
		_ = c.Close()
	}
}

// serve passes one connection's bytes both ways until either side ends.
func (p *countProxy) serve(client net.Conn) {
	if !p.keep(client) {
		return
	}
	defer func() { _ = client.Close() }()
	server, err := net.DialTimeout("tcp", p.target, 20*time.Second)
	if err != nil {
		return // The client sees its connection closed.
	}
	if !p.keep(server) {
		return
	}
	defer func() { _ = server.Close() }()
	p.wg.Go(func() {
		_, _ = io.Copy(client, server) // An end of either side is the other's too.
		_ = client.Close()
	})
	// The statements are recorded before they are passed on, so an execution
	// answered is one already counted.
	_, _ = io.Copy(server, io.TeeReader(client, &frontendReader{s: p.s, statements: map[string]string{}, portals: map[string]string{}}))
}

// frontendReader reads the messages a Postgres client sends, as far as they
// say what is executed (the protocol's Parse, Bind, Execute and Query), and
// records each execution.
type frontendReader struct {
	s *Statements
	// pending is a message not whole yet; skip how many bytes of one not read
	// are still to come.
	pending []byte
	skip    int
	started bool
	// statements are the texts prepared, by name; portals the texts bound.
	statements, portals map[string]string
}

// Write reads what the client sent; it never fails.
func (f *frontendReader) Write(b []byte) (int, error) {
	n := len(b)
	if f.skip > 0 {
		cut := min(f.skip, len(b))
		f.skip -= cut
		b = b[cut:]
	}
	f.pending = append(f.pending, b...)
	for {
		// The first message has no type byte: its length, a code and the
		// parameters. A client asking first for encryption or a cancel sends
		// another code and then begins again, or ends.
		head := 5
		if !f.started {
			head = 4
		}
		if len(f.pending) < head || !f.started && len(f.pending) < 8 {
			return n, nil
		}
		size := head - 4 + int(binary.BigEndian.Uint32(f.pending[head-4:head]))
		if f.started && !strings.ContainsRune("PBEQ", rune(f.pending[0])) {
			// A row of a copy, a password, a sync: of no interest, and of any
			// size.
			if size > len(f.pending) {
				f.skip, f.pending = size-len(f.pending), nil
				return n, nil
			}
			f.pending = f.pending[size:]
			continue
		}
		if size > len(f.pending) {
			return n, nil
		}
		if f.started {
			f.message(f.pending[0], f.pending[head:size])
		} else {
			// Only once it is whole: the rest of a first message that comes in
			// parts would be read as messages of their own.
			const version3 = 3 // The protocol's major version, in the code's high half.
			f.started = binary.BigEndian.Uint16(f.pending[4:6]) == version3
		}
		f.pending = f.pending[size:]
	}
}

// message reads one message of the kinds that say what is executed.
func (f *frontendReader) message(kind byte, body []byte) {
	first, rest, _ := strings.Cut(string(body), "\x00")
	second, _, _ := strings.Cut(rest, "\x00")
	switch kind {
	case 'P': // Parse: the statement's name and its text.
		f.statements[first] = second
	case 'B': // Bind: the portal's name and the statement's.
		f.portals[first] = f.statements[second]
	case 'E': // Execute: the portal's name.
		f.s.record(f.portals[first])
	case 'Q': // A simple query: its text.
		f.s.record(first)
	}
}
