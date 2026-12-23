// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"net/netip"
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// The events of the storage commitment a DIMSE receiver answers (PS3.4
// Annex J). Each names the receiver, the commitment's id, the requestor's
// AE title and address and counts; never a UID of the request.
const (
	// EventCommitmentRequested is a request taken (CommitmentRequested),
	// written with it.
	EventCommitmentRequested EventType = "commitment_requested"
	// EventCommitmentAnswered is a commitment ended, its report delivered
	// or given up (CommitmentAnswered), written with its end.
	EventCommitmentAnswered EventType = "commitment_answered"
	// EventCommitmentRefused is a request refused (CommitmentRefused); the
	// server reports it through AppendEvents.
	EventCommitmentRefused EventType = "commitment_refused"
)

// CommitmentRequested is a storage commitment request a receiver took, the
// contract's message of that name.
type CommitmentRequested struct {
	// Receiver names the receiver.
	Receiver string `json:"receiver"`
	// Commitment is the commitment's id.
	Commitment string `json:"commitment"`
	// Caller is who asked.
	Caller GroupCaller `json:"caller"`
	// Instances counts the instances it names.
	Instances int64 `json:"instances"`
	// Sender names the sender the report goes to on a new association;
	// empty for one answered on the request's association only.
	Sender string `json:"sender"`
	// CountsWithheld is set on the copy told to a key that may not read the
	// totals, whose counts were cleared. It is never stored: the event
	// written holds the counts.
	CountsWithheld bool `json:"-"`
}

// EventType implements EventPayload.
func (*CommitmentRequested) EventType() EventType { return EventCommitmentRequested }

// validate implements EventPayload.
func (p *CommitmentRequested) validate() error {
	if err := validateCommitmentRefs(p.Receiver, p.Commitment, p.Sender, p.Caller); err != nil {
		return err
	}
	if p.Instances < 1 || p.Instances > MaxCommitmentInstances {
		return invalid("a commitment names 1 to 20000 instances")
	}
	return nil
}

// CommitmentOutcome is how a commitment ended, its state as the contract's
// CommitmentOutcome names it.
type CommitmentOutcome string

// The outcomes of a commitment.
const (
	// CommitmentOutcomeReported is a report its requestor took.
	CommitmentOutcomeReported CommitmentOutcome = "reported"
	// CommitmentOutcomeUndelivered is a report that could not be delivered.
	CommitmentOutcomeUndelivered CommitmentOutcome = "undelivered"
)

// CommitmentAnswered is a commitment ended, the contract's message of that
// name.
type CommitmentAnswered struct {
	// Receiver names the receiver.
	Receiver string `json:"receiver"`
	// Commitment is the commitment's id.
	Commitment string `json:"commitment"`
	// Outcome is how it ended.
	Outcome CommitmentOutcome `json:"outcome"`
	// OnAssociation says the report went on the request's own association.
	OnAssociation bool `json:"on_association"`
	// Sender names the sender the report went to, or was owed to; empty
	// on the association.
	Sender string `json:"sender"`
	// Committed and Failed count the instances reported each way.
	Committed int64 `json:"committed"`
	Failed    int64 `json:"failed"`
	// CountsWithheld is set on the copy told to a key that may not read the
	// totals, whose counts were cleared. It is never stored: the event
	// written holds the counts.
	CountsWithheld bool `json:"-"`
}

// EventType implements EventPayload.
func (*CommitmentAnswered) EventType() EventType { return EventCommitmentAnswered }

// validate implements EventPayload.
func (p *CommitmentAnswered) validate() error {
	if err := validateCommitmentRefs(p.Receiver, p.Commitment, p.Sender, GroupCaller{}); err != nil {
		return err
	}
	if p.Outcome != CommitmentOutcomeReported && p.Outcome != CommitmentOutcomeUndelivered {
		return invalid("a commitment ends reported or undelivered")
	}
	if p.Committed < 0 || p.Failed < 0 || p.Committed+p.Failed > MaxCommitmentInstances {
		return invalid("a commitment's counts are 0 to 20000")
	}
	return nil
}

// CommitmentAnsweredEvent returns the event of r's end.
func CommitmentAnsweredEvent(r CommitmentRecord, onAssociation bool, at time.Time) (EventRecord, error) {
	outcome := CommitmentOutcomeReported
	if r.State == CommitmentUndelivered {
		outcome = CommitmentOutcomeUndelivered
	}
	sender := r.Sender
	if onAssociation {
		sender = ""
	}
	return NewEvent(&CommitmentAnswered{Receiver: r.Receiver, Commitment: r.ID, Outcome: outcome, OnAssociation: onAssociation,
		Sender: sender, Committed: r.Committed, Failed: r.Failed}, at)
}

// CommitmentRefusal is why a storage commitment request was refused, the
// contract's CommitmentRefusal in lowercase without its prefix.
type CommitmentRefusal string

// The refusals of a storage commitment request.
const (
	// CommitmentRefusedNotListed is a caller the block does not list.
	CommitmentRefusedNotListed CommitmentRefusal = "not_listed"
	// CommitmentRefusedTLSRequired is a caller on plain TCP where the block
	// requires TLS.
	CommitmentRefusedTLSRequired CommitmentRefusal = "tls_required"
	// CommitmentRefusedMalformed is a request of more than
	// MaxCommitmentInstances instances, of none, or with a reference that
	// is not a pair of UIDs.
	CommitmentRefusedMalformed CommitmentRefusal = "malformed"
	// CommitmentRefusedDuplicate is a Transaction UID a request of the
	// receiver that has not ended holds.
	CommitmentRefusedDuplicate CommitmentRefusal = "duplicate_transaction"
	// CommitmentRefusedNoDestination is a requestor whose AE title no
	// listed sender has, at a block that does not answer on the
	// association.
	CommitmentRefusedNoDestination CommitmentRefusal = "no_destination"
	// CommitmentRefusedNotReady is a tenant that could not keep the request
	// now; the requestor asks again.
	CommitmentRefusedNotReady CommitmentRefusal = "not_ready"
	// CommitmentRefusedLimit is a request past a bound: the receiver's
	// open commitments or instances (MaxOpenCommitments,
	// MaxOpenCommitmentInstances), or the caller's associations open
	// (qr.caller-associations).
	CommitmentRefusedLimit CommitmentRefusal = "limit"
)

// commitmentRefusals are the refusals, in the contract's order.
var commitmentRefusals = []CommitmentRefusal{CommitmentRefusedNotListed, CommitmentRefusedTLSRequired, CommitmentRefusedMalformed,
	CommitmentRefusedDuplicate, CommitmentRefusedNoDestination, CommitmentRefusedNotReady, CommitmentRefusedLimit}

// CommitmentRefused is a storage commitment request a receiver refused, the
// contract's message of that name.
type CommitmentRefused struct {
	// Receiver names the receiver.
	Receiver string `json:"receiver"`
	// Caller is who asked.
	Caller GroupCaller `json:"caller"`
	// Refusal is why.
	Refusal CommitmentRefusal `json:"refusal"`
}

// EventType implements EventPayload.
func (*CommitmentRefused) EventType() EventType { return EventCommitmentRefused }

// validate implements EventPayload.
func (p *CommitmentRefused) validate() error {
	if err := validateCommitmentRefs(p.Receiver, "", "", p.Caller); err != nil {
		return err
	}
	if !slices.Contains(commitmentRefusals, p.Refusal) {
		return invalid("a refused commitment names one of the contract's refusals")
	}
	return nil
}

// validateCommitmentRefs checks the names a commitment's event carries: a
// receiver, an id unless empty, a sender unless empty, and a caller's AE
// titles and address as an event of a refused caller writes them.
func validateCommitmentRefs(receiver, id, sender string, caller GroupCaller) error {
	if err := ValidateName("receiver", receiver); err != nil {
		return err
	}
	if id != "" {
		if err := master.ValidateID("commitment id", id); err != nil {
			return err
		}
	}
	if sender != "" {
		if err := ValidateSenderName(sender); err != nil {
			return err
		}
	}
	for _, ae := range []string{caller.CallingAETitle, caller.CalledAETitle} {
		if ae != "" {
			if err := ValidateAETitle(ae); err != nil {
				return err
			}
		}
	}
	if caller.Address != "" {
		a, err := netip.ParseAddr(caller.Address)
		if err != nil || a.Zone() != "" || a.String() != caller.Address {
			return invalid("a caller's address is an IP address without its port, written as Go writes it")
		}
	}
	return nil
}
