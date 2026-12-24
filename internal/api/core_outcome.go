// SPDX-License-Identifier: Apache-2.0

package api

import (
	"errors"
	"time"

	connect "connectrpc.com/connect/v2"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/storageswitch"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// toAPI returns the API error for err, an error a package below already
// recorded in the audit log or one that needs no entry. An internal fault's
// cause is logged with the request's id and replaced by the fixed message; an
// unavailable one is logged too, since a database that does not answer is
// for the operator to see.
func (c *core) toAPI(d access.Decision, err error) error {
	err = withReason(err)
	switch fault.KindOf(err) {
	case fault.Internal:
		e := d.Entry(master.OutcomeFailed, "", access.Facts{})
		c.log.Error("api: internal error", "request_id", e.RequestID, "method", e.Method, "error", err.Error())
		return codes.Ensure(connect.NewError(connect.CodeInternal, internalMessage))
	case fault.Unavailable:
		e := d.Entry(master.OutcomeFailed, "", access.Facts{})
		c.log.Warn("api: unavailable", "request_id", e.RequestID, "method", e.Method, "error", err.Error())
	}
	return codes.ToConnect(err)
}

// withReason marks err with the contract's reason and retry delay for the
// cases inside the unavailable kind that name one (access.proto): a write to
// a storage being switched to its replica, STORAGE_SWITCHING, told to wait
// for the swap; an object its storage cannot read at once, NOT_ONLINE, with
// no delay, since waiting brings nothing back unless a recall runs, which a
// read does not know of; a creation of a tenant whose failed creation is
// still being undone, the general UNAVAILABLE reason with a retry delay.
// Inside the precondition kind: a delete a hold
// covers, HELD with the hold's id; a person's delete a retention rule keeps,
// RETENTION_MINIMUM with the time it keeps it until; a disposal that names
// a study not due under its rule now, NOT_DUE, so a client tells it from
// the other preconditions of a disposal (a paused retention, too many
// studies) without reading the message. An error already marked keeps its
// mark.
func withReason(err error) error {
	if _, _, ok := codes.ReasonOf(err); ok {
		return err
	}
	var held *tenant.HeldRefusal
	var kept *tenant.RetentionMinimum
	switch kind := fault.KindOf(err); {
	case kind == fault.Unavailable && errors.Is(err, storageswitch.ErrStorageSwitching):
		return codes.WithReason(err, storageswitch.ReasonStorageSwitching, nil, storageswitch.RetryAfter)
	case kind == fault.Unavailable && errors.Is(err, blob.ErrNotOnline):
		return codes.WithReason(err, reasonNotOnline, nil, 0)
	case kind == fault.Unavailable && errors.Is(err, registry.ErrCreationUndoing):
		return codes.WithReason(err, codes.General(connect.CodeUnavailable), nil, registry.CreationUndoingRetryAfter)
	case kind == fault.Precondition && errors.As(err, &held):
		return codes.WithReason(err, reasonHeld, map[string]string{"hold": held.Hold}, 0)
	case kind == fault.Precondition && errors.As(err, &kept):
		return codes.WithReason(err, reasonRetentionMinimum, map[string]string{"keep_until": kept.KeepUntil.UTC().Format(time.RFC3339)}, 0)
	case kind == fault.Precondition && errors.Is(err, tenant.ErrNotDue):
		return codes.WithReason(err, reasonNotDue, nil, 0)
	}
	return err
}

// outcomeOf returns the outcome and the reason an audit entry records for a
// request that did not complete with err. A refusal is refused; anything else
// the caller was allowed to try is failed. The reason is the message the
// caller may see, except for an internal fault, whose cause is only in the
// log, under the same request id, and an error that names the reason to
// record in place of its message (recordedAs).
func outcomeOf(err error) (master.Outcome, string) {
	var r *recordedError
	if errors.As(err, &r) {
		outcome, _ := outcomeOf(r.error)
		return outcome, r.reason
	}
	switch fault.KindOf(err) {
	case fault.Denied:
		return master.OutcomeRefused, fault.Message(err)
	case fault.Internal:
		return master.OutcomeFailed, "internal error; the cause is in the server's log under this request's id"
	}
	return master.OutcomeFailed, fault.Message(err)
}

// record hands the audit entry of a request that changed nothing (a read, or
// a request that did not complete) to the access package's audit writer, in
// the one place that chooses its log: the tenant's log when st, the store of
// the tenant the request concerns, is in hand (the contract: "one entry in
// the log of the scope asked for"), and the installation's log otherwise. It
// never blocks and never fails the request: an entry the tenant's log does
// not take is written to the installation's log with access.DetailRerouted,
// and one that cannot be queued is counted. facts is what the handler learned
// after the check.
func (c *core) record(d access.Decision, st tenant.Store, outcome master.Outcome, reason string, facts access.Facts) {
	if st != nil {
		c.access.RecordTo(st, d, outcome, reason, facts)
		return
	}
	c.access.Record(d, outcome, reason, facts)
}

// fail records a request that did not complete in the installation's log,
// and returns its API error. It is for an error no package below has
// recorded, met before any tenant's store was in hand, in a request whose
// facts the check already has.
func (c *core) fail(d access.Decision, err error) error {
	return c.failWith(d, nil, access.Facts{}, err)
}

// failIn is fail for a request into a tenant whose store is in hand: its
// entry goes to the tenant's log.
func (c *core) failIn(d access.Decision, st tenant.Store, err error) error {
	return c.failWith(d, st, access.Facts{}, err)
}

// failWith records a request that did not complete, in the log record
// chooses for st, with the facts the handler learned, and returns its API
// error. A change the master refused because the caller's key may no longer
// act is answered as the check answers such a key (access.RefusedAtChange)
// and recorded as refused in the installation's log, whatever st is, as the
// check's own refusals are: a refused caller causes no write in a tenant's
// database.
func (c *core) failWith(d access.Decision, st tenant.Store, facts access.Facts, err error) error {
	if reason, refusal := access.RefusedAtChange(err); refusal != nil {
		c.record(d, nil, master.OutcomeRefused, reason, facts)
		return c.toAPI(d, refusal)
	}
	outcome, reason := outcomeOf(err)
	c.record(d, st, outcome, reason, facts)
	return c.toAPI(d, err)
}

// done records a read that answered, in the log record chooses for st, after
// the read.
func (c *core) done(d access.Decision, st tenant.Store) {
	c.record(d, st, master.OutcomeDone, "", access.Facts{})
}

// noTenant is the answer for a tenant a lookup after the check did not find
// (it was removed meanwhile, or the registry does not hold it): NOT_FOUND for
// a caller who may list every tenant, and otherwise PERMISSION_DENIED with the
// same message as for no grant, so a later lookup cannot undo what the check
// decided (access.proto, "A tenant that does not exist").
func noTenant(d access.Decision) error {
	if _, linked := d.Principal().StudyLink(); linked {
		// A study link's holder is told what a bad key is told, as the check
		// tells it of a tenant that is gone.
		return fault.New(fault.Unauthenticated, access.MessageUnauthenticated)
	}
	if d.Principal().CanListTenants() {
		return fault.New(fault.NotFound, access.MessageNoTenant)
	}
	return fault.New(fault.Denied, access.MessageDenied)
}

// reroutedValue is the value of access.DetailRerouted on the entry of a
// request whose tenant's log could not be had at all, so the entry was
// written to the installation's log from the start.
const reroutedValue = "the tenant's database is not ready; written to the installation's log"
