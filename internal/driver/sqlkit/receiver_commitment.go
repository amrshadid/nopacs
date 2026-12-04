// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// commitmentConfig is a DIMSE receiver's storage commitment block
// (tenant.Commitment) as its config column keeps it; the wait in whole
// seconds.
type commitmentConfig struct {
	Callers      []callerRuleConfig `json:"callers,omitempty"`
	RequireTLS   bool               `json:"require_tls,omitempty"`
	Destinations []string           `json:"destinations,omitempty"`
	WaitSeconds  int64              `json:"wait_seconds,omitempty"`
	Protected    bool               `json:"protected,omitempty"`
}

// commitmentConfigOf returns c as the config column keeps it; nil for none.
func commitmentConfigOf(c *tenant.Commitment) *commitmentConfig {
	if c == nil {
		return nil
	}
	out := &commitmentConfig{RequireTLS: c.RequireTLS, Destinations: slices.Clone(c.Destinations),
		WaitSeconds: int64(c.Wait / time.Second), Protected: c.Protected}
	for _, cr := range c.Callers {
		out.Callers = append(out.Callers, callerRuleConfig(cr))
	}
	return out
}

// commitmentOf returns the block c keeps; nil for none.
func commitmentOf(c *commitmentConfig) *tenant.Commitment {
	if c == nil {
		return nil
	}
	out := &tenant.Commitment{RequireTLS: c.RequireTLS, Destinations: slices.Clone(c.Destinations),
		Wait: time.Duration(c.WaitSeconds) * time.Second, Protected: c.Protected}
	for _, cr := range c.Callers {
		out.Callers = append(out.Callers, tenant.CallerRule(cr))
	}
	return out
}

// CheckCommitment refuses, as a precondition, a DIMSE receiver's storage
// commitment block whose destinations are not DIMSE senders of the tenant
// of distinct called AE titles (tenant.CheckCommitmentDestinations), each
// sender's row held from removal to the commit. A driver calls it in the
// transaction that adds or changes the receiver, with the receiver as it
// will be stored.
func CheckCommitment(ctx context.Context, tx SendingTx, d SendingDialect, r tenant.Receiver) error {
	c := r.DIMSE.Commitment
	if r.Type != tenant.ReceiverDIMSE || c == nil {
		return nil
	}
	senders := map[string]tenant.Sender{}
	for _, name := range c.Destinations {
		s, err := senderInTx(ctx, tx, name, d.Share)
		switch {
		case fault.KindOf(err) == fault.NotFound:
			continue
		case err != nil:
			return err
		}
		senders[name] = s
	}
	return tenant.CheckCommitmentDestinations(c, senders)
}

// receiverCommittingTo returns the name of a receiver whose storage
// commitment block lists the sender, or "".
func receiverCommittingTo(ctx context.Context, tx SendingTx, sender string) (string, error) {
	return receiverWhose(ctx, tx, func(c dimseConfig) bool {
		return c.Commitment != nil && slices.Contains(c.Commitment.Destinations, sender)
	})
}

// checkCommitmentsAfterSenderChange refuses a change of a sender's called
// AE title that would leave a commitment block listing it with two senders
// of one title (tenant.CheckCommitmentDestinations). next is the sender as
// it will be stored.
func checkCommitmentsAfterSenderChange(ctx context.Context, tx SendingTx, next tenant.Sender) error {
	var blocks []*tenant.Commitment
	err := tx.Query(ctx, `SELECT config FROM receivers ORDER BY name`, nil, func(r Row) error {
		var config string
		if err := r.Scan(&config); err != nil {
			return err
		}
		var c dimseConfig
		if err := FromJSON(config, &c); err != nil {
			return err
		}
		if b := commitmentOf(c.Commitment); b != nil && slices.Contains(b.Destinations, next.Name) {
			blocks = append(blocks, b)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, b := range blocks {
		senders := map[string]tenant.Sender{}
		for _, name := range b.Destinations {
			if name == next.Name {
				senders[name] = next
				continue
			}
			s, err := senderInTx(ctx, tx, name, "")
			if err != nil {
				return err
			}
			senders[name] = s
		}
		if err := tenant.CheckCommitmentDestinations(b, senders); err != nil {
			return err
		}
	}
	return nil
}
