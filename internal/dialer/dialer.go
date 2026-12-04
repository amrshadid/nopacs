// SPDX-License-Identifier: Apache-2.0

// Package dialer connects out of the server only to addresses an allow list
// of the installation permits (settings.Destinations): senders, webhooks and
// anything else that reaches a host a tenant's admin names go through it, so
// one check decides where the server's outbound connections may land.
//
// A host name is resolved once per connection, each address of the answer is
// checked (settings.Destinations.Allowed), and the connection is made to a
// checked address itself, never to the name again: a DNS answer that changes
// between the check and the connection (DNS rebinding) cannot carry it into
// the server's own network, to a link-local cloud metadata address or to any
// address the list does not admit. A caller that speaks TLS or HTTP over the
// connection names the host itself (tls.Config.ServerName, the Host header),
// never the address dialed.
package dialer

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"syscall"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// Lookup resolves a host name to its addresses.
type Lookup func(ctx context.Context, host string) ([]netip.Addr, error)

// SystemLookup resolves with the system's resolver (net.DefaultResolver),
// IPv4 and IPv6 alike.
func SystemLookup(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// Kind is why a connection was not made, the cases a caller reports apart.
type Kind int

// The kinds of Error.
const (
	// Unresolved is a host name that did not resolve, or resolved to
	// nothing.
	Unresolved Kind = iota + 1
	// NotAllowed is a host that resolved only to addresses the list does
	// not allow, or that the list does not name.
	NotAllowed
	// Unreachable is a host none of whose allowed addresses took the
	// connection in time, or to which no route exists.
	Unreachable
	// Refused is a host that answered the last connection with a refusal (a
	// TCP reset, RFC 9293 3.5.2): it is up, and nothing accepts connections
	// at that address and port. A refusal is told from a host that did not
	// answer at all, since the first is mended by starting the peer's
	// service and the second by looking at the network.
	Refused
)

// wsaConnRefused is Windows' code for a refused connection (WSAECONNREFUSED),
// which the standard library's syscall.ECONNREFUSED does not equal there.
const wsaConnRefused syscall.Errno = 10061

// IsRefused reports whether err's chain holds a refused connection: the
// system's ECONNREFUSED on Unix, WSAECONNREFUSED on Windows.
func IsRefused(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && (errno == syscall.ECONNREFUSED || errno == wsaConnRefused)
}

// Error is a connection that was not made: its kind, and the cause (the
// resolver's error, the list's refusal such as
// settings.ErrDestinationAddress, or the last dial's error), which may be
// nil for an answer with no address.
type Error struct {
	// Kind is why.
	Kind Kind
	// Err is the cause.
	Err error
}

// Error says the kind and the cause.
func (e *Error) Error() string {
	var s string
	switch e.Kind {
	case Unresolved:
		s = "dialer: the host name did not resolve"
	case NotAllowed:
		s = "dialer: the host resolves to no address the list allows"
	case Refused:
		s = "dialer: the host refused the connection"
	default:
		s = "dialer: the host could not be reached"
	}
	if e.Err != nil {
		s += ": " + e.Err.Error()
	}
	return s
}

// Unwrap returns the cause.
func (e *Error) Unwrap() error { return e.Err }

// Resolve returns the addresses a connection to host at port may reach:
// host resolved once with lookup (an address given as host is its own
// answer, and lookup is not called), and those of its addresses dests allows
// for host and port, in the order of the answer. An IPv4-mapped IPv6 address
// is judged, and dialed, as the IPv4 address it holds, and a zone is
// dropped. Nothing allowed is an *Error of kind NotAllowed holding the last
// refusal; a name that did not resolve, one of kind Unresolved.
func Resolve(ctx context.Context, dests settings.Destinations, lookup Lookup, host string, port int) ([]netip.AddrPort, error) {
	var ips []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil && a.Zone() == "" {
		ips = []netip.Addr{a}
	} else {
		ips, err = lookup(ctx, host)
		if err != nil || len(ips) == 0 {
			return nil, &Error{Kind: Unresolved, Err: err}
		}
	}
	var out []netip.AddrPort
	var refusal error
	for _, ip := range ips {
		ip = ip.Unmap().WithZone("")
		if err := dests.Allowed(host, ip, port); err != nil {
			refusal = err
			continue
		}
		out = append(out, netip.AddrPortFrom(ip, uint16(port))) // #nosec G115 -- Allowed refuses a port outside 1 to 65535.
	}
	if len(out) == 0 {
		return nil, &Error{Kind: NotAllowed, Err: refusal}
	}
	return out, nil
}

// Dial connects with d to each of aps in turn, as Resolve answered them,
// and returns the first connection made. None made is an *Error of kind
// Unreachable, or Refused when the last dial was refused, holding the last
// dial's error; a context that ends stops the
// tries.
func Dial(ctx context.Context, d *net.Dialer, aps []netip.AddrPort) (net.Conn, error) {
	var last error
	for _, ap := range aps {
		conn, err := d.DialContext(ctx, "tcp", ap.String())
		if err == nil {
			return conn, nil
		}
		last = err
		if ctx.Err() != nil {
			break
		}
	}
	kind := Unreachable
	if IsRefused(last) {
		kind = Refused
	}
	return nil, &Error{Kind: kind, Err: last}
}
