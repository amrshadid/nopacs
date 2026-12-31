// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"net/netip"
	"slices"
	"strconv"
)

// ReceiversClash returns why r cannot stand beside other, another receiver of
// the same tenant, or nil when it can.
//
// Two stow receivers clash when they list a key in common, since a request
// names no receiver and is taken by the one receiver that lists its key.
//
// Two DIMSE receivers whose bind addresses overlap on one port share it, and
// a caller says which it wants by the Called AE Title of its association
// (PS3.8 9.3.2). They clash when they have the same title, enabled or not,
// since nothing would then tell them apart. They also clash when both are
// enabled and differ in what is settled before the title is read:
//
//   - the bind address, since the port is one socket: "" and "192.0.2.1"
//     overlap, and the system gives the port to one of them;
//   - TLS, since the handshake comes before the A-ASSOCIATE-RQ.
//
// A receiver that is disabled may differ in these, so the receivers of a port
// can be changed one after the other; enabling one is checked again, so no two
// that are enabled ever disagree. Everything else is each receiver's own.
func ReceiversClash(r, other Receiver) error {
	if r.Type == ReceiverSTOW && other.Type == ReceiverSTOW {
		if slices.ContainsFunc(r.STOW.Keys, func(k string) bool { return slices.Contains(other.STOW.Keys, k) }) {
			return Precondition("the receiver " + other.Name + " already takes requests from one of these keys; a key is listed by one stow receiver of a tenant")
		}
		return nil
	}
	if r.Type != ReceiverDIMSE || other.Type != ReceiverDIMSE || r.DIMSE.Port != other.DIMSE.Port ||
		!addressesOverlap(r.DIMSE.BindAddress, other.DIMSE.BindAddress) {
		return nil
	}
	port := strconv.Itoa(r.DIMSE.Port)
	if r.DIMSE.AETitle == other.DIMSE.AETitle {
		return Precondition("the receiver " + other.Name + " already has the AE title " + r.DIMSE.AETitle + " on port " + port +
			"; receivers that share a port are told apart by their AE titles")
	}
	if !r.Enabled || !other.Enabled {
		return nil
	}
	differs := func(setting string) error {
		return Precondition("the receiver " + other.Name + " is enabled on port " + port + " with another " + setting +
			"; receivers enabled on one port have the same bind address and the same TLS files")
	}
	switch a, b := r.DIMSE.TLS, other.DIMSE.TLS; {
	case r.DIMSE.BindAddress != other.DIMSE.BindAddress:
		return differs("bind address")
	case (a == nil) != (b == nil):
		return differs("TLS setting (one has TLS and the other has none)")
	case a == nil:
		return nil
	case a.CertificateFile != b.CertificateFile:
		return differs("TLS certificate file")
	case a.PrivateKeyFile != b.PrivateKeyFile:
		return differs("TLS private key file")
	case a.ClientCAFile != b.ClientCAFile:
		return differs("TLS client CA file")
	}
	return nil
}

// addressesOverlap reports whether two bind addresses contend for one port
// at the operating system: they are equal, either is empty (every address),
// either is "::" (every IPv6 address, and on a dual-stack system every IPv4
// address too, so the rule is the strict one), or either is "0.0.0.0" and
// the other is an IPv4 address. A specific IPv4 and a specific IPv6 address
// do not overlap. IPv4-mapped IPv6 addresses are refused by Validate, so each
// address has one spelling here.
func addressesOverlap(x, y string) bool {
	if x == "" || y == "" || x == y || x == "::" || y == "::" {
		return true
	}
	ipv4 := func(s string) bool { ad, err := netip.ParseAddr(s); return err == nil && ad.Is4() }
	return (x == "0.0.0.0" && ipv4(y)) || (y == "0.0.0.0" && ipv4(x))
}
