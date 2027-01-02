// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"net/netip"
	"slices"
)

// EventQRRefused is a DIMSE receiver refusing a Query/Retrieve attempt
// (QRRefused): a caller its block does not list, one on plain TCP where the
// block requires TLS, or one past a per-caller bound. The server reports it
// through AppendEvents.
const EventQRRefused EventType = "qr_refused"

// QRRefusal is why a Query/Retrieve attempt was refused, the contract's
// QrRefusal in lowercase without its prefix.
type QRRefusal string

// The refusals of a Query/Retrieve attempt.
const (
	// QRRefusedNotListed is a caller the block does not list, by its
	// address, its certificate, or both.
	QRRefusedNotListed QRRefusal = "not_listed"
	// QRRefusedTLSRequired is a caller on plain TCP where the block
	// requires TLS.
	QRRefusedTLSRequired QRRefusal = "tls_required"
	// QRRefusedAssociations is a caller past qr.caller-associations, or past
	// its own rule's limit (QRCaller.MaxAssociations).
	QRRefusedAssociations QRRefusal = "caller_associations"
	// QRRefusedFinds is a caller past qr.caller-finds-per-minute.
	QRRefusedFinds QRRefusal = "caller_finds"
)

// qrRefusals are the refusals, in the contract's order.
var qrRefusals = []QRRefusal{QRRefusedNotListed, QRRefusedTLSRequired, QRRefusedAssociations, QRRefusedFinds}

// QROperation is what a refused caller asked for.
type QROperation string

// The operations of a Query/Retrieve attempt.
const (
	// QROperationAssociate is an association, refused before any request.
	QROperationAssociate QROperation = "associate"
	// QROperationFind is a C-FIND.
	QROperationFind QROperation = "find"
	// QROperationMove is a C-MOVE.
	QROperationMove QROperation = "move"
	// QROperationGet is a C-GET.
	QROperationGet QROperation = "get"
)

// qrOperations are the operations, in the contract's order.
var qrOperations = []QROperation{QROperationAssociate, QROperationFind, QROperationMove, QROperationGet}

// QRRefused is Query/Retrieve attempts of one caller a receiver refused for
// one reason, the contract's message of that name: at most one event a
// minute stands for a caller's refusals of one reason, Count saying how
// many, so a caller that tries again and again is seen without filling the
// feed. It names the caller's AE title and address, never a key's value.
type QRRefused struct {
	// Receiver names the receiver.
	Receiver string `json:"receiver"`
	// Caller is who called.
	Caller GroupCaller `json:"caller"`
	// Operation is what the last refused attempt asked for.
	Operation QROperation `json:"operation"`
	// Refusal is why.
	Refusal QRRefusal `json:"refusal"`
	// Count is how many attempts the event stands for, at least 1.
	Count int64 `json:"count"`
}

// EventType implements EventPayload.
func (*QRRefused) EventType() EventType { return EventQRRefused }

// validate implements EventPayload.
func (p *QRRefused) validate() error {
	if err := ValidateName("receiver", p.Receiver); err != nil {
		return err
	}
	if !slices.Contains(qrRefusals, p.Refusal) || !slices.Contains(qrOperations, p.Operation) {
		return invalid("a refused Query/Retrieve attempt names one of the contract's refusals and operations")
	}
	if p.Count < 1 {
		return invalid("a refused Query/Retrieve attempt's count is at least 1")
	}
	for _, ae := range []string{p.Caller.CallingAETitle, p.Caller.CalledAETitle} {
		if ae != "" {
			if err := ValidateAETitle(ae); err != nil {
				return err
			}
		}
	}
	if p.Caller.Address != "" {
		a, err := netip.ParseAddr(p.Caller.Address)
		if err != nil || a.Zone() != "" || a.String() != p.Caller.Address {
			return invalid("a refused caller's address is an IP address without its port, written as Go writes it")
		}
	}
	return nil
}
