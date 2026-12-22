// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/sealedplace"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// An import without the values the transfer key does not open
// (ImportConfig.DropUnopened): the way for an export whose source cannot
// export again. A value is never stored unopened. Its row loses it on the
// way in, or is left out where it is nothing without it, and what held it
// is turned off or ended before the tenant is registered, so nothing runs
// without the secret it is meant to have.

// dropFlag is the flag of the import command that sets
// ImportConfig.DropUnopened.
const dropFlag = "--drop-unopened-values"

// DroppedValue is a sealed value an import left out.
type DroppedValue struct {
	// Name is its place and row.
	Name string
	// Done says what became of what held it, and Again is the command that
	// gives it again.
	Done, Again string

	kind master.SealedKind
	row  []string
}

// dropRule is what an import does about a value of one kind that does not
// open.
type dropRule struct {
	// without leaves the whole row out: the value is all it is.
	without bool
	// fresh makes a value in its place, sealed with the keys given, where
	// a row must have one: one nobody holds.
	fresh func(to *secret.Keys, tenantID string, row []string) ([]byte, error)
	// off is a column of the row set to false with the value.
	off string
	// keep leaves the row as it is until end takes it, where the database
	// refuses the row without its value.
	keep bool
	// end finishes it through the tenant's port once the tenant is loaded;
	// nil when the row is all there is to do.
	end func(ctx context.Context, p tenant.Pipeline, row []string, now time.Time, audit master.AuditEntry) error
	// done and again are DroppedValue's texts, again given the tenant and
	// the row.
	done  string
	again func(tenantName string, row []string) string
}

// dropRules are the kinds an import may leave out. The tenant's own secrets
// and the credentials of its storages are not among them: without the first
// its labels, UIDs and dates cannot be made as they were, and without the
// second its files cannot be read.
var dropRules = map[master.SealedKind]dropRule{ //nolint:gosec // G101: command lines for a person to read, not credentials.
	master.SealedSenderCredential: {off: "enabled", done: "the sender is turned off", again: func(t string, r []string) string {
		return "nopacs sender update " + t + " " + r[0] + " --credential-file FILE --enabled"
	}},
	master.SealedNodeCredential: {done: "the node keeps its sign-in and has no credential, so every retrieve from it is refused", again: func(t string, r []string) string {
		return "nopacs node update " + t + " " + r[0] + " --credential-file FILE"
	}},
	master.SealedWebhookCredential: {end: holdWebhook, done: "the webhook is paused, and is not resumed until its credential is given again or removed", again: func(t string, r []string) string {
		return "nopacs webhook update " + t + " " + r[0] + " --credential-file FILE"
	}},
	master.SealedWebhookSecret: {fresh: freshWebhookSecret, end: pauseWebhook, done: "the webhook is paused, its secret replaced by one nobody holds", again: func(t string, r []string) string {
		return "nopacs webhook rotate " + t + " " + r[0] + " --overlap 0s, and give its receiver the new secret"
	}},
	master.SealedRetrieveSelection: {end: cancelRetrieve, done: "the retrieve is canceled", again: func(t string, _ []string) string {
		return "nopacs node retrieve " + t + " NODE --study UID --reason TEXT"
	}},
	master.SealedCommitmentRequest: {keep: true, end: endCommitment, done: "the request is ended as undelivered", again: func(string, []string) string {
		return "nothing here: the device asks for the commitment again"
	}},
	master.SealedWorklistStep: {without: true, done: "the step is removed", again: func(t string, _ []string) string {
		return "nopacs worklist create " + t + " --file STEP.json"
	}},
}

// freshWebhookSecret makes a webhook a secret at random: a webhook without
// one can be given no next one, and what the new one signs no receiver
// takes.
func freshWebhookSecret(to *secret.Keys, tenantID string, row []string) ([]byte, error) {
	version, err := strconv.Atoi(row[1])
	if err != nil {
		return nil, badLayout("a webhook's secret has no version")
	}
	s, err := secret.MakeWebhookSecret()
	if err != nil {
		return nil, err
	}
	return place.SealWebhookSecret(to, tenantID, row[0], version, s)
}

// pauseWebhook stops a webhook, whose place in the feed stays.
func pauseWebhook(ctx context.Context, p tenant.Pipeline, row []string, now time.Time, audit master.AuditEntry) error {
	hooks, ok := p.(tenant.WebhookControls)
	if !ok {
		return fault.New(fault.Internal, "backup: this database type keeps no webhooks")
	}
	_, err := hooks.PauseWebhook(ctx, row[0], now, audit, nil)
	return err
}

// holdWebhook pauses a webhook whose FHIR server credential was left out, in
// whatever state it was, so that it is not resumed before its credential is
// given again or removed (tenant.WebhookCredentialHolds): resumed before, it
// would call its server with none.
func holdWebhook(ctx context.Context, p tenant.Pipeline, row []string, now time.Time, audit master.AuditEntry) error {
	hooks, ok := p.(tenant.WebhookCredentialHolds)
	if !ok {
		return fault.New(fault.Internal, "backup: this database type cannot hold a webhook for its credential")
	}
	_, err := hooks.HoldWebhookCredential(ctx, row[0], now, audit)
	return err
}

// cancelRetrieve cancels a retrieve that has not ended.
func cancelRetrieve(ctx context.Context, p tenant.Pipeline, row []string, now time.Time, audit master.AuditEntry) error {
	j, err := p.Job(ctx, row[0])
	if err != nil || j.State.Ended() {
		return err
	}
	_, err = p.CancelJob(ctx, row[0], now, audit, nil)
	return err
}

// endCommitment ends a commitment request undelivered, which removes what it
// held.
func endCommitment(ctx context.Context, p tenant.Pipeline, row []string, now time.Time, audit master.AuditEntry) error {
	if _, err := p.DecideCommitments(ctx, row[0], row[1], true, false, now); err != nil {
		return err
	}
	_, err := p.EndCommitment(ctx, tenant.CommitmentEnd{ID: row[1], State: tenant.CommitmentUndelivered,
		Reason: "the tenant was imported without what the request held", Now: now}, audit)
	return err
}

// unopenedDrop takes the values that do not open out of the rows of an
// import, and keeps which they were.
type unopenedDrop struct {
	dropped []DroppedValue
}

// take looks at the sealed values of one row on its way in: each that does
// not open is taken out of it as its kind's rule says. without reports that
// the row is not to be loaded, and kept that its value is to pass as it now is.
func (d *unopenedDrop) take(tenantID string, from, to *secret.Keys, at []sealedAt, cols []snapshot.Column, values []any) (without, kept bool, err error) {
	for _, s := range at {
		sealed, under, name, err := s.read(tenantID, values)
		if err != nil {
			return false, false, err
		}
		if sealed == nil {
			continue
		}
		plain, err := from.Open(under, sealed)
		clear(plain)
		if err == nil {
			continue
		}
		rule, ok := dropRules[s.kind]
		if !ok {
			return false, false, fault.New(fault.Precondition, "backup: the "+name+" does not open, and the tenant is nothing without it")
		}
		row := s.names(values)
		d.dropped = append(d.dropped, DroppedValue{Name: name, Done: rule.done, kind: s.kind, row: row})
		without, kept = without || rule.without, kept || rule.keep || rule.fresh != nil
		switch {
		case rule.fresh != nil:
			if values[s.value], err = rule.fresh(to, tenantID, row); err != nil {
				return false, false, err
			}
		case !rule.without && !rule.keep:
			values[s.value] = nil
		}
		if rule.off == "" {
			continue
		}
		i := slices.IndexFunc(cols, func(c snapshot.Column) bool { return c.Name == rule.off })
		if i < 0 {
			return false, false, badLayout("a table has no column " + rule.off)
		}
		if values[i], err = snapshot.Convert(int64(0), snapshot.KindInt, cols[i].Kind); err != nil {
			return false, false, err
		}
	}
	return without, kept, nil
}

// resume returns the command that starts the webhook of the i-th value
// again, on the last of its values only: resumed after the first, it would
// deliver without the others.
func (d *unopenedDrop) resume(i int, tenantName string) string {
	holds := func(v DroppedValue) bool {
		return v.kind == master.SealedWebhookCredential || v.kind == master.SealedWebhookSecret
	}
	v := d.dropped[i]
	if !holds(v) {
		return ""
	}
	if slices.ContainsFunc(d.dropped[i+1:], func(later DroppedValue) bool { return holds(later) && later.row[0] == v.row[0] }) {
		return ""
	}
	return ", then, with all it lost given again, nopacs webhook resume " + tenantName + " " + v.row[0]
}

// end turns off or ends what held each value, with an entry of its own in
// the tenant's log, then opens every sealed value the tenant holds: one that
// does not open here was missed, and the tenant is not registered.
func (d *unopenedDrop) end(ctx context.Context, st tenant.Store, keys *secret.Keys, row master.Tenant, from string, now time.Time) ([]DroppedValue, error) {
	p, ok := st.(tenant.Pipeline)
	sealed, isSealed := st.(master.SealedStore)
	if !ok || !isSealed {
		return nil, fault.New(fault.Internal, "backup: this database type keeps no sealed values")
	}
	for i, v := range d.dropped {
		rule := dropRules[v.kind]
		d.dropped[i].Again = rule.again(row.Name, v.row) + d.resume(i, row.Name)
		e := master.AuditEntry{ID: randid.ID(), Time: now, LocalUser: importUser, Method: ImportMethod, TenantName: row.Name,
			Object: v.row[0], Outcome: master.OutcomeDone,
			Reason: "the " + v.Name + ", which the export's transfer key does not open, is left out: " + v.Done}.WithDetails("from_installation", from)
		if err := st.AppendAudit(ctx, e); err != nil {
			return nil, err
		}
		if rule.end == nil {
			continue
		}
		e.ID = randid.ID()
		if err := rule.end(ctx, p, v.row, now, e); err != nil {
			return nil, fault.Wrap(fault.KindOf(err), err, "the "+v.Name+": "+fault.Message(err))
		}
	}
	return d.dropped, sealed.SealedValues(ctx, func(v master.SealedValue) error {
		under, err := sealedplace.Context(row.ID, v.Kind, v.Row)
		if err != nil {
			return err
		}
		plain, err := keys.Open(under, v.Sealed)
		clear(plain)
		if err != nil {
			return fault.Wrap(fault.Internal, err, "the "+sealedplace.Name(v.Kind, v.Row)+" was loaded and does not open here")
		}
		return nil
	})
}

// droppedNote names, at the end of the import's audit reason, the values it
// left out, cut as droppedDetail cuts the settings' names; each has an entry
// of its own in the tenant's log. The entry's details are as many as an
// entry may have.
func droppedNote(dropped []DroppedValue) string {
	if len(dropped) == 0 {
		return ""
	}
	names := make([]string, len(dropped))
	for i, d := range dropped {
		names[i] = d.Name
	}
	return "; left out, since the transfer key does not open them: " + droppedDetail(names)
}
