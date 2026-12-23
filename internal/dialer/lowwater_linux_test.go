// SPDX-License-Identifier: Apache-2.0

package dialer

import (
	"context"
	"net"
	"net/netip"
	"syscall"
	"testing"
	"time"
)

// TestLowWaterSetsTheOption guards the bound on what a sender's kernel holds
// unsent: a connection made through LowWater has TCP_NOTSENT_LOWAT at
// NotSentLowWater, read back from the socket itself, and a control function
// the dialer already had still runs; a plain dialer's connection has the
// kernel's default, not the bound.
func TestLowWaterSetsTheOption(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	read := func(c net.Conn) int {
		t.Helper()
		rc, err := c.(*net.TCPConn).SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		var v int
		var gerr error
		if err := rc.Control(func(fd uintptr) {
			v, gerr = syscall.GetsockoptInt(int(fd), syscall.IPPROTO_TCP, tcpNotSentLowat) // #nosec G115 -- a socket descriptor fits an int.
		}); err != nil || gerr != nil {
			t.Fatalf("reading TCP_NOTSENT_LOWAT: %v, %v", err, gerr)
		}
		return v
	}
	ran := false
	d := &net.Dialer{Timeout: 5 * time.Second, Control: func(string, string, syscall.RawConn) error {
		ran = true
		return nil
	}}
	at := []netip.AddrPort{netip.MustParseAddrPort(l.Addr().String())}
	c, err := Dial(context.Background(), LowWater(d), at)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if got := read(c); got != NotSentLowWater {
		t.Errorf("TCP_NOTSENT_LOWAT is %d, want %d", got, NotSentLowWater)
	}
	if !ran {
		t.Error("the dialer's own control function did not run")
	}
	plain, err := Dial(context.Background(), &net.Dialer{Timeout: 5 * time.Second}, at)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = plain.Close() }()
	if got := read(plain); got == NotSentLowWater {
		t.Errorf("a plain dialer's connection has TCP_NOTSENT_LOWAT %d already: the check proves nothing", got)
	}
}
