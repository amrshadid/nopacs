// SPDX-License-Identifier: Apache-2.0

package dialer_test

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/dialer"
)

// answers is a resolver whose answer a test changes between calls, and
// which counts its calls.
type answers struct {
	mu    sync.Mutex
	addrs []netip.Addr
	calls int
}

// set changes the answer.
func (a *answers) set(addrs ...string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.addrs = nil
	for _, s := range addrs {
		a.addrs = append(a.addrs, netip.MustParseAddr(s))
	}
}

// lookup answers the list now.
func (a *answers) lookup(context.Context, string) ([]netip.Addr, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	return append([]netip.Addr{}, a.addrs...), nil
}

// destinations parses a list or fails the test.
func destinations(t *testing.T, v string) settings.Destinations {
	t.Helper()
	d, err := settings.ParseDestinations(v)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// kindOf returns the kind of a dialer error, 0 for none.
func kindOf(err error) dialer.Kind {
	var de *dialer.Error
	if errors.As(err, &de) {
		return de.Kind
	}
	return 0
}

// TestResolveRefusesSpecialAddresses guards the shared check every outbound
// connection takes: a listed name that resolves to a private, loopback,
// shared, link-local, cloud metadata, unspecified, multicast or broadcast
// address is refused on a line without flags; the line's private-address and
// link-local flags admit only their own blocks, and the metadata,
// unspecified, multicast and broadcast addresses stay refused whatever the
// line says.
func TestResolveRefusesSpecialAddresses(t *testing.T) {
	ctx := context.Background()
	special := map[string]struct{ private, linkLocal bool }{
		"10.0.0.1": {private: true}, "172.16.5.4": {private: true}, "192.168.1.1": {private: true},
		"127.0.0.1": {private: true}, "::1": {private: true}, "fd12::1": {private: true}, "100.64.0.1": {private: true},
		"169.254.10.1": {linkLocal: true}, "fe80::1": {linkLocal: true},
		"169.254.169.254": {}, "fd00:ec2::254": {}, "0.0.0.0": {}, "::": {},
		"224.0.0.1": {}, "ff02::1": {}, "255.255.255.255": {},
		"::ffff:10.0.0.1": {private: true}, "::ffff:169.254.169.254": {},
	}
	plain := destinations(t, "hook.example")
	flagged := destinations(t, "hook.example private-address link-local")
	for addr, admit := range special {
		a := &answers{}
		a.set(addr)
		if _, err := dialer.Resolve(ctx, plain, a.lookup, "hook.example", 443); kindOf(err) != dialer.NotAllowed ||
			!errors.Is(err, settings.ErrDestinationAddress) {
			t.Errorf("%s on a line without flags: %v, want not allowed", addr, err)
		}
		got, err := dialer.Resolve(ctx, flagged, a.lookup, "hook.example", 443)
		if want := admit.private || admit.linkLocal; want != (err == nil) {
			t.Errorf("%s on a line with both flags: %v, %v; allowed should be %v", addr, got, err, want)
		}
		if err == nil && got[0].Addr().Is4In6() {
			t.Errorf("%s answered as %s: an IPv4-mapped address is dialed as its IPv4 address", addr, got[0])
		}
	}
}

// TestResolveChecksAfterEachLookup guards against a name that moves after
// it was checked: each Resolve looks the name up again, so an answer that
// moves from a public address to the metadata address or a private one is
// refused at the next connection; a name not listed, a port the line leaves
// out and a name that resolves to nothing are refused before any address is
// answered; an address given as host is not looked up.
func TestResolveChecksAfterEachLookup(t *testing.T) {
	ctx := context.Background()
	dests := destinations(t, "hook.example ports=443\n203.0.113.9")
	a := &answers{}
	a.set("8.8.8.8")
	got, err := dialer.Resolve(ctx, dests, a.lookup, "hook.example", 443)
	if err != nil || len(got) != 1 || got[0] != netip.MustParseAddrPort("8.8.8.8:443") {
		t.Fatalf("a public answer: %v, %v; want 8.8.8.8:443", got, err)
	}
	for _, moved := range []string{"169.254.169.254", "10.1.2.3", "127.0.0.1"} {
		a.set(moved)
		if _, err := dialer.Resolve(ctx, dests, a.lookup, "hook.example", 443); kindOf(err) != dialer.NotAllowed {
			t.Errorf("the name moved to %s after its check: %v, want not allowed", moved, err)
		}
	}
	a.set("10.0.0.1", "8.8.4.4", "8.8.8.8")
	if got, err := dialer.Resolve(ctx, dests, a.lookup, "hook.example", 443); err != nil || len(got) != 2 || got[0].Addr().String() != "8.8.4.4" {
		t.Errorf("a mixed answer: %v, %v; want the two public addresses, in order", got, err)
	}
	if a.calls != 5 {
		t.Errorf("%d lookups for 5 connections, want one each", a.calls)
	}
	if _, err := dialer.Resolve(ctx, dests, a.lookup, "other.example", 443); !errors.Is(err, settings.ErrDestinationNotListed) {
		t.Errorf("a name not listed: %v, want not listed", err)
	}
	if _, err := dialer.Resolve(ctx, dests, a.lookup, "hook.example", 8443); !errors.Is(err, settings.ErrDestinationPort) {
		t.Errorf("a port the line leaves out: %v, want the port refusal", err)
	}
	a.set()
	if _, err := dialer.Resolve(ctx, dests, a.lookup, "hook.example", 443); kindOf(err) != dialer.Unresolved {
		t.Errorf("an empty answer: %v, want unresolved", err)
	}
	calls := a.calls
	if got, err := dialer.Resolve(ctx, dests, a.lookup, "203.0.113.9", 443); err != nil || len(got) != 1 || a.calls != calls {
		t.Errorf("a listed address: %v, %v, %d lookups; want itself without a lookup", got, err, a.calls-calls)
	}
}

// TestDialTakesTheFirstThatAnswers guards the connection itself: it is made
// to the checked addresses only, the next tried when one does not take it,
// and none taking it is Refused (nothing listens) with its cause.
func TestDialTakesTheFirstThatAnswers(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	port := netip.MustParseAddrPort(ln.Addr().String()).Port()
	dests := destinations(t, "hook.test ports="+strconv.Itoa(int(port))+" private-address")
	a := &answers{}
	// ::1 listens nowhere on this port, so the dial moves to 127.0.0.1.
	a.set("::1", "127.0.0.1")
	ctx := context.Background()
	aps, err := dialer.Resolve(ctx, dests, a.lookup, "hook.test", int(port))
	if err != nil {
		t.Fatal(err)
	}
	d := &net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.Dial(ctx, d, aps)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if got := conn.RemoteAddr().String(); got != ln.Addr().String() {
		t.Errorf("connected to %s, want %s", got, ln.Addr())
	}
	_ = conn.Close()
	_ = ln.Close()
	if _, err := dialer.Dial(ctx, d, aps); kindOf(err) != dialer.Refused || errors.Unwrap(err) == nil {
		t.Errorf("no address listening: %v, want refused with its cause", err)
	}
}

// TestDialTellsARefusalFromAnAddressThatDidNotAnswer guards the two ways a
// connection is not made to an address the list allows: a port nothing
// listens on answers with a refusal (Refused, IsRefused), and a context that
// ends before any answer is Unreachable, which no refusal is.
func TestDialTellsARefusalFromAnAddressThatDidNotAnswer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ap := netip.MustParseAddrPort(ln.Addr().String())
	_ = ln.Close()
	d := &net.Dialer{Timeout: 5 * time.Second}
	_, err = dialer.Dial(context.Background(), d, []netip.AddrPort{ap})
	if kindOf(err) != dialer.Refused || !dialer.IsRefused(err) {
		t.Errorf("a port nothing listens on: %v, want refused", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = dialer.Dial(ctx, d, []netip.AddrPort{ap})
	if kindOf(err) != dialer.Unreachable || dialer.IsRefused(err) {
		t.Errorf("a context that ended: %v, want unreachable and no refusal", err)
	}
}
