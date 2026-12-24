// SPDX-License-Identifier: Apache-2.0

package dialer

import (
	"context"
	"net"
	"syscall"
)

// NotSentLowWater is the most bytes a connection made by LowWater leaves in
// its kernel not yet sent (TCP_NOTSENT_LOWAT).
//
// A sender learns a peer's progress only as its own writes are taken. A
// kernel's send buffer grows on its own to several MiB, so once the last
// byte of an instance is written, what the kernel still holds has to cross
// the link before the peer can answer, and that time counts against the
// response timeout, which runs from the last write: on a slow link a steady
// peer that did receive the instance was cut. With the bound a write returns
// only once the unsent bytes are below it, so at the last write little is
// left to cross. The bytes in flight are not counted (the congestion
// window), so a fast link keeps its speed. 64 KiB crosses a link of 64 KiB a
// second in one second, a fifth of the least response timeout.
const NotSentLowWater = 64 << 10

// LowWater returns a copy of d whose connections are made with
// TCP_NOTSENT_LOWAT set to NotSentLowWater on Linux, where the kernel takes
// no more of a write than keeps the unsent bytes near the bound, after any
// control function d already has. Another system dials as d does
// (lowwater_other.go says why macOS is one). The option is set as the socket is
// made, before it connects; one the kernel refuses (a kernel older than
// the option) is left unset and the connection is made all the same, as
// it was before the option was set.
func LowWater(d *net.Dialer) *net.Dialer {
	c := *d
	prev, prevCtx := d.Control, d.ControlContext
	c.Control = nil
	c.ControlContext = func(ctx context.Context, network, address string, rc syscall.RawConn) error {
		switch {
		case prevCtx != nil:
			if err := prevCtx(ctx, network, address, rc); err != nil {
				return err
			}
		case prev != nil:
			if err := prev(network, address, rc); err != nil {
				return err
			}
		}
		return rc.Control(func(fd uintptr) { _ = setNotSentLowWater(fd, NotSentLowWater) })
	}
	return &c
}
