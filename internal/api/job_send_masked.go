// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A masked key, held by a service outside the site (an AI assistant among
// them), may never choose where archived data goes: that is a person's
// choice. A person may make the choice ahead of time, for one tenant, by
// listing senders in the tenant's mask.send-to; the key may then make a
// send job, by its targets or by a search, to a sender listed there and to
// no other. The listing is a setting a masked key can never change, so the
// key cannot widen it. What leaves is what the sender sends to anyone: the
// archived files, judged instance by instance when the send starts
// (tenant.SendRefusal), and the key never reads them.

// messageMaskedIdentifiedSender refuses a masked key a send job to a listed
// sender marked to send identified data.
const messageMaskedIdentifiedSender = "a masked key may not send to a sender marked allow-identified, which sends what was archived as received: " +
	"the key would move identified data it may not read; a person sends it, or clears the mark"

// refuseMaskedSendOf judges a masked key's retry or resume of the send job
// j as a new send job to j's sender is judged (maskedSend), since either
// sends again what the job did not: the sender must still be listed in the
// tenant's mask.send-to and unmarked. A refusal is recorded as CreateJob
// records one, in the installation's log, and returned as the API's error;
// nil for any other caller or kind. A job a masked key made is also judged
// as it sends (tenant.Job.Masked), whoever resumes or retries it.
func (c *core) refuseMaskedSendOf(ctx context.Context, d access.Decision, p tenant.Pipeline, st tenant.Store, tenantName string, j tenant.Job) error {
	if !d.Masked() || j.Kind != tenant.JobSend {
		return nil
	}
	masked, err := c.maskedSend(ctx, d, p, st, j.Sender)
	if err == nil {
		return nil
	}
	facts := access.Facts{TenantName: tenantName, Object: j.ID, Details: masked}
	return c.failWith(d, refusalSink(err, st), facts, err)
}

// sendsTo returns the sender a send job or a batch send names, and whether
// req is one.
func sendsTo(req *v1.CreateJobRequest) (string, bool) {
	if b := req.GetSendBatch(); b != nil {
		return b.GetSender(), true
	}
	if s := req.GetSend(); s != nil {
		return s.GetSender(), true
	}
	return "", false
}

// maskedSend judges a send job a masked key asks for, to the sender named:
// it returns the details its audit entry adds, and the refusal when the
// tenant of st does not list the sender in mask.send-to (an empty list, the
// default, lists none), or when the sender is marked allow-identified. For
// any other caller it returns nothing.
//
// A sender marked allow-identified is refused although it is listed. Such a
// sender also sends instances archived as received, whose values are the
// sender's originals (tenant.SendRefusal), and a masked key may read none
// of them (PS3.15 E.1: the original values are what de-identification
// removes); letting it send them would have it move identified data it is
// never shown, where a person never chose that this key may. A sender
// without the mark refuses each such instance when its send starts, so a
// masked key's job sends only what was archived de-identified, and
// records the rest as refused, as_received, by count and label alone.
//
// A sender named but not held by the tenant is left to the job's own
// answer (a failed precondition naming the sender), as it is for every
// caller, once the name is listed.
func (c *core) maskedSend(ctx context.Context, d access.Decision, p tenant.Pipeline, st tenant.Store, sender string) (map[string]string, error) {
	if !d.Masked() {
		return nil, nil
	}
	details := map[string]string{access.DetailMask: access.MaskSendTo, detailSender: senderObject(sender)}
	listed, err := c.values().OnTenant(st).MaskSendTo(ctx)
	if err != nil {
		return details, err
	}
	if !slices.Contains(listed, sender) {
		return details, fault.New(fault.Denied, access.MessageMaskedDestination)
	}
	s, err := p.Sender(ctx, sender)
	switch {
	case fault.KindOf(err) == fault.NotFound:
		return details, nil
	case err != nil:
		return details, err
	case s.AllowIdentified:
		return details, fault.New(fault.Denied, messageMaskedIdentifiedSender)
	}
	return details, nil
}
