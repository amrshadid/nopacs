// SPDX-License-Identifier: Apache-2.0

package api

import (
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// commitmentValues returns the storage commitment block a request's DIMSE
// receiver gives (receiver.proto, StorageCommitment), nil for none; the
// rules of the block as a whole are tenant.Receiver.Validate's.
func commitmentValues(field string, cm *v1.StorageCommitment) (*tenant.Commitment, error) {
	if cm == nil {
		return nil, nil
	}
	if len(cm.GetCallers()) > tenant.MaxCallerRules {
		return nil, invalid(field+".dimse.commitment.callers", "holds at most 256 rules")
	}
	if len(cm.GetDestinations()) > tenant.MaxCommitmentDestinations {
		return nil, invalid(field+".dimse.commitment.destinations", "names at most 64 senders")
	}
	c := &tenant.Commitment{RequireTLS: cm.GetRequireTls(), Destinations: cm.GetDestinations(), Protected: cm.GetProtected()}
	if w := cm.GetWait(); w != nil {
		if w.CheckValid() != nil || w.GetNanos() != 0 || w.AsDuration() < 0 || w.AsDuration() > tenant.MaxCommitmentWait {
			return nil, invalid(field+".dimse.commitment.wait", "is a whole number of seconds from 0 to 60")
		}
		c.Wait = w.AsDuration()
	}
	for _, cr := range cm.GetCallers() {
		c.Callers = append(c.Callers, tenant.CallerRule{CallingAETitle: trimAE(cr.GetCallingAeTitle()), AddressRange: cr.GetAddressRange(),
			CertificateSHA256: cr.GetCertificateSha256()})
	}
	return c, nil
}

// commitmentMessage returns a receiver's storage commitment block as the
// contract answers it; nil for none.
func commitmentMessage(c *tenant.Commitment) *v1.StorageCommitment {
	if c == nil {
		return nil
	}
	m := &v1.StorageCommitment{RequireTls: c.RequireTLS, Destinations: c.Destinations, Protected: c.Protected}
	if c.Wait > 0 {
		m.Wait = durationpb.New(c.Wait.Truncate(time.Second))
	}
	for _, cr := range c.Callers {
		m.Callers = append(m.Callers, &v1.CallerRule{CallingAeTitle: cr.CallingAETitle, AddressRange: cr.AddressRange,
			CertificateSha256: cr.CertificateSHA256})
	}
	return m
}

// commitmentEventMessage sets m's payload when p is the payload of a
// storage commitment's event; it leaves m as it is otherwise.
func commitmentEventMessage(m *v1.Event, p tenant.EventPayload) {
	caller := func(c tenant.GroupCaller) *v1.Caller {
		return &v1.Caller{CallingAeTitle: c.CallingAETitle, CalledAeTitle: c.CalledAETitle, Address: c.Address}
	}
	switch p := p.(type) {
	case *tenant.CommitmentRequested:
		m.Payload = &v1.Event_CommitmentRequested{CommitmentRequested: &v1.CommitmentRequested{Receiver: p.Receiver,
			Commitment: p.Commitment, Caller: caller(p.Caller), Instances: p.Instances, Sender: p.Sender, CountsWithheld: p.CountsWithheld}}
	case *tenant.CommitmentAnswered:
		m.Payload = &v1.Event_CommitmentAnswered{CommitmentAnswered: &v1.CommitmentAnswered{Receiver: p.Receiver,
			Commitment: p.Commitment, Outcome: v1.CommitmentOutcome(word("COMMITMENT_OUTCOME_", string(p.Outcome), v1.CommitmentOutcome_value)),
			OnAssociation: p.OnAssociation, Sender: p.Sender, Committed: p.Committed, Failed: p.Failed, CountsWithheld: p.CountsWithheld}}
	case *tenant.CommitmentRefused:
		m.Payload = &v1.Event_CommitmentRefused{CommitmentRefused: &v1.CommitmentRefused{Receiver: p.Receiver, Caller: caller(p.Caller),
			Refusal: v1.CommitmentRefusal(word("COMMITMENT_REFUSAL_", string(p.Refusal), v1.CommitmentRefusal_value))}}
	}
}
