// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// RunTraceOrderUpgrade guards the upgrade of a database whose traces were
// written before it kept the order of its writes. Records are written, then
// downgrade takes from the store what the schema that keeps the order
// added, so the store holds them as an earlier version left them; after the
// upgrade they read back with order 0 and are judged by their times as
// before: one dated after a release follows it. A record and a decision
// written after the upgrade are ordered.
func RunTraceOrderUpgrade(t *testing.T, open OpenPipeline, downgrade func(tb testing.TB, p tenant.Pipeline)) {
	p := open(t, SuiteTenant)
	e := &penv{env: &env{T: t, s: p, ctx: context.Background()}, p: p}
	e.createReceiver("a", "store", 11112)

	released, after := e.heldFile("a", 13, 40), e.heldFile("a", 13, 41)
	after.Incoming, after.Quarantined = released.Incoming, at(110)
	_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{released}, nil)
	e.ok("HoldFiles before the upgrade", err)
	_, err = e.p.ReleaseQuarantined(e.ctx, released.ID, tenant.ReleaseAsIs, "", "ordered-1", at(100), e.audit(), nil)
	e.ok("ReleaseQuarantined before the upgrade", err)
	_, err = e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{after}, nil)
	e.ok("HoldFiles after the release", err)
	_, err = e.p.RejectQuarantined(e.ctx, after.ID, "a stray file", at(120), e.audit(), nil)
	e.ok("RejectQuarantined after the release", err)
	downgrade(t, p)
	e.ok("Migrate", e.p.Migrate(e.ctx))

	traces, err := e.p.IncomingTraces(e.ctx, []string{released.Incoming})
	e.ok("IncomingTraces", err)
	if len(traces) != 2 {
		e.Fatalf("the place has the traces %+v, want the two records", traces)
	}
	for _, tr := range traces {
		if tr.Order != 0 || tr.DecidedOrder != 0 {
			e.Errorf("the record %s written before the upgrade reads with the order %d, decided %d; want 0, 0", tr.RecordID, tr.Order, tr.DecidedOrder)
		}
	}
	if v := tenant.JudgeIncoming(traces)[released.Incoming]; v.Release != nil || !v.LetGo {
		e.Errorf("the place written before the upgrade is judged %+v, want let go by the record dated after the release", v)
	}

	ordered := e.heldFile("a", 14, 42)
	_, err = e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{ordered}, nil)
	e.ok("HoldFiles after the upgrade", err)
	_, err = e.p.RejectQuarantined(e.ctx, ordered.ID, "a stray file", at(130), e.audit(), nil)
	e.ok("RejectQuarantined after the upgrade", err)
	traces, err = e.p.IncomingTraces(e.ctx, []string{ordered.Incoming})
	e.ok("IncomingTraces after the upgrade", err)
	if len(traces) != 1 || traces[0].Order == 0 || traces[0].DecidedOrder <= traces[0].Order {
		e.Errorf("the record written after the upgrade reads %+v, want an order and a later decided order", traces)
	}
}
