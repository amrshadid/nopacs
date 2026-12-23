// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/sealedplace"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestImportLeavesOutValuesThatDoNotOpen guards the way for an export whose
// source cannot export again: with the flag the tenant is imported without
// each value that does not open, on both databases; what held it is off,
// paused, refused, canceled, ended or gone, so nothing runs without its
// secret; the report and both audit logs name it; and every value left
// opens here, so a rotation of the key file is not held up.
func TestImportLeavesOutValuesThatDoNotOpen(t *testing.T) {
	for _, postgres := range []bool{false, true} {
		t.Run(map[bool]string{false: "sqlite", true: "postgres"}[postgres], func(t *testing.T) {
			r := newRig(t, postgres)
			r.sealEveryKind()
			enabled := tenant.Sender{Name: "web", Enabled: true}
			if _, err := r.st.(tenant.Pipeline).UpdateSender(r.ctx, enabled, []tenant.SenderField{tenant.FieldSenderEnabled}, time.Now().UTC(), r.audit(), nil); err != nil {
				t.Fatal(err)
			}
			path, key := r.earlierExport(func(db snapshot.Database) snapshot.Database {
				return leavingDB{db, func(k master.SealedKind) bool { return k != master.SealedTenantSecret }}
			})
			tg := newTarget(t, r)
			cfg := tg.config(r, path, key)
			cfg.DropUnopened = true
			rep, err := ImportTenant(r.ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			names := map[string]DroppedValue{}
			for _, d := range rep.DroppedValues {
				names[d.Name] = d
				if d.Done == "" || d.Again == "" {
					t.Errorf("%s: the report does not say what became of it or how it is given again: %+v", d.Name, d)
				}
			}
			for _, want := range []string{"sender credential web", "node credential cloud", "webhook credential fhir", "webhook secret fhir 1",
				"retrieve selection job-1", "commitment request dimse c1", "worklist step st1"} {
				if _, ok := names[want]; !ok {
					t.Errorf("the report does not name the %s: %v", want, rep.DroppedValues)
				}
			}
			if len(names) != 7 {
				t.Errorf("%d values left out, want 7", len(names))
			}
			// Resumed after the first of the two, the webhook would deliver
			// without its other one.
			if n := strings.Count(names["webhook credential fhir"].Again+names["webhook secret fhir 1"].Again, "nopacs webhook resume lab fhir"); n != 1 {
				t.Errorf("the report says %d times to resume the webhook, want once, at the last of what it lost: %+v", n, rep.DroppedValues)
			}
			row, err := tg.m.Tenant(r.ctx, tenantID)
			if err != nil {
				t.Fatal(err)
			}
			opened, err := OpenTenant(r.ctx, tg.keys, tg.dataDir, row)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = opened.Close() }()
			left, kinds := openedValues(r.ctx, t, opened, tg.keys)
			for name, plain := range left {
				if plain == "" {
					t.Errorf("%s was stored and does not open", name)
				}
			}
			if len(kinds) != 2 || !kinds[master.SealedTenantSecret] || !kinds[master.SealedWebhookSecret] {
				t.Errorf("values of the kinds %v are left, want the tenant's secrets and a webhook's new one alone", kinds)
			}
			if old, _ := openedValues(r.ctx, t, r.st, r.keys); left["webhook secret fhir 1"] == old["webhook secret fhir 1"] {
				t.Error("the webhook's secret is the one that did not open")
			}
			nothingRuns(r.ctx, t, opened)
			for log, st := range map[string]interface {
				ListAudit(context.Context, master.AuditFilter, master.Page) ([]master.AuditEntry, string, error)
			}{"installation's": tg.m, "tenant's": opened} {
				list, _, err := st.ListAudit(r.ctx, master.AuditFilter{Method: ImportMethod}, master.Page{Limit: 1000})
				if err != nil {
					t.Fatal(err)
				}
				var said strings.Builder
				for _, e := range list {
					said.WriteString(e.Reason + "\n")
				}
				for name := range names {
					if !strings.Contains(said.String(), name) {
						t.Errorf("the %s audit log does not name the %s", log, name)
					}
				}
			}
		})
	}
}

// nothingRuns fails when something of st that lost its secret could still
// run.
func nothingRuns(ctx context.Context, t *testing.T, opened any) {
	t.Helper()
	st := opened.(interface {
		tenant.Pipeline
		tenant.Webhooks
	})
	if s, err := st.Sender(ctx, "web"); err != nil || s.Enabled || s.STOW.CredentialSet || s.STOW.Authentication != tenant.StowAuthBearer {
		t.Errorf("the sender is %+v (%v), want it off, with its sign-in and no credential", s, err)
	}
	n, err := st.Node(ctx, "cloud")
	if err != nil || n.Web.Authentication != tenant.StowAuthBearer || n.Web.CredentialSet {
		t.Errorf("the node is %+v (%v), want its sign-in kept and no credential", n, err)
	}
	if _, err := st.NodeCredential(ctx, "cloud"); fault.KindOf(err) != fault.NotFound {
		t.Errorf("the node's credential reads as %v, want none, which refuses a retrieve", err)
	}
	w, err := st.Webhook(ctx, "fhir")
	if err != nil || w.State != tenant.WebhookPaused || len(w.SealedCredential) != 0 || len(w.Secrets) != 1 {
		t.Errorf("the webhook is %s with %d secrets (%v), want it paused with no credential and a new secret", w.State, len(w.Secrets), err)
	}
	// Resumed before its credential is given again, it would call its FHIR
	// server with none: it is held for it.
	if w.Reason != tenant.WebhookReasonCredentialLeftOut {
		t.Errorf("the webhook is paused for %q, want %q", w.Reason, tenant.WebhookReasonCredentialLeftOut)
	}
	resume := master.AuditEntry{ID: "resume-held", Time: time.Now().UTC().Truncate(time.Microsecond), LocalUser: "test", Method: "Test", Outcome: master.OutcomeDone}
	if _, err := opened.(tenant.WebhookControls).ResumeWebhook(ctx, "fhir", "", time.Now().UTC(), resume, nil); fault.KindOf(err) != fault.Precondition ||
		!strings.Contains(fault.Message(err), "credential was left out") {
		t.Errorf("resuming the webhook without its credential answered %v, want it refused", err)
	}
	if j, err := st.Job(ctx, "job-1"); err != nil || j.State != tenant.JobCanceled {
		t.Errorf("the retrieve is %s (%v), want it canceled", j.State, err)
	}
	if c, err := st.Commitment(ctx, "c1"); err != nil || c.State != tenant.CommitmentUndelivered {
		t.Errorf("the commitment request is %s (%v), want it undelivered", c.State, err)
	}
	if _, err := st.WorklistStep(ctx, "st1"); fault.KindOf(err) != fault.NotFound {
		t.Errorf("the worklist step reads as %v, want it gone", err)
	}
}

// TestImportNeverLeavesOutWhatTheTenantNeeds guards the flag's bound: a
// tenant's own secret that does not open refuses the import with the flag as
// without it, names it, and writes nothing.
func TestImportNeverLeavesOutWhatTheTenantNeeds(t *testing.T) {
	r := newRig(t, false)
	r.sealEveryKind()
	path, key := r.earlierExport(func(db snapshot.Database) snapshot.Database {
		return leavingDB{db, func(k master.SealedKind) bool {
			return k == master.SealedTenantSecret || k == master.SealedWebhookCredential
		}}
	})
	tg := newTarget(t, r)
	cfg := tg.config(r, path, key)
	cfg.DropUnopened = true
	_, err := ImportTenant(r.ctx, cfg)
	if said := fault.Message(err); fault.KindOf(err) != fault.Precondition || !strings.Contains(said, "tenant secret naming") ||
		!strings.Contains(said, "--drop-unopened-values does not leave them out") {
		t.Errorf("importing it: %v, want it refused, naming the secret", err)
	}
	tg.nothingImported(r)
}

// TestEveryKindIsDroppedOrNeeded guards the list of what an import may leave
// out: a kind added to a tenant's database is decided here, and the tenant's
// secrets and its storages' credentials are never in it.
func TestEveryKindIsDroppedOrNeeded(t *testing.T) {
	needed := map[master.SealedKind]bool{master.SealedTenantSecret: true, master.SealedStorageSecret: true}
	for _, c := range sqlkit.TenantSealed {
		if rule, ok := dropRules[c.Kind]; ok == needed[c.Kind] || ok && (rule.done == "" || rule.again == nil) {
			t.Errorf("%s: left out %v, needed %v", sealedplace.Name(c.Kind, nil), ok, needed[c.Kind])
		}
	}
}
