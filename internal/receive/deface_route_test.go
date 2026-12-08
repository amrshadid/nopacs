// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// archivedStepEvents reads every reception_step event of the tenant's feed
// that says a reception reached archived, in commit order.
func (e *env) archivedStepEvents() []*tenant.ReceptionStepReached {
	e.t.Helper()
	feed, ok := e.store.(tenant.Feed)
	if !ok {
		e.t.Fatal("the tenant store has no event feed")
	}
	page, err := feed.ReadEvents(e.ctx, "", []tenant.EventType{tenant.EventReceptionStep}, 100)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []*tenant.ReceptionStepReached
	for _, ev := range page.Events {
		if p, ok := ev.Payload.(*tenant.ReceptionStepReached); ok && p.Step == reception.Archived {
			out = append(out, p)
		}
	}
	return out
}

// TestDefaceRuleModeWinsOverTheTenantsAndTheEventCountsIt guards an archive
// rule's defacing choice. A rule that says on defaces a head series though the
// tenant's setting says off, and the reception's archived step event counts
// the series; a rule that says off leaves a head series as it came though the
// tenant's setting says on, and the event counts none. Without the rule's
// mode carried in the route (ArchiveRule.Deface) the first series is not
// defaced; without the count (ReceptionSeriesDefaced) the event says 0.
func TestDefaceRuleModeWinsOverTheTenantsAndTheEventCountsIt(t *testing.T) {
	for _, c := range []struct {
		name    string
		tenant  tenant.DefaceMode
		rule    tenant.DefaceMode
		defaced bool
	}{
		{"rule on over tenant off", tenant.DefaceOff, tenant.DefaceOn, true},
		{"rule off over tenant on", tenant.DefaceOn, tenant.DefaceOff, false},
	} {
		t.Run(c.name, func(t *testing.T) { checkDefaceRule(t, "", c.tenant, c.rule, c.defaced) })
		t.Run(c.name+" on postgres", func(t *testing.T) {
			address, ok := testkit.PostgresSchema(t)
			if !ok {
				t.Skipf("%s is not set; the Postgres variant is skipped", testkit.PostgresEnv)
			}
			checkDefaceRule(t, address, c.tenant, c.rule, c.defaced)
		})
	}
}

// checkDefaceRule receives a head series on a receiver whose one archive rule
// names rule, under the tenant's setting tenantMode, in a SQLite database or
// in the Postgres schema at address, and checks whether the series was
// defaced and how many the archived step event counts.
func checkDefaceRule(t *testing.T, address string, tenantMode, rule tenant.DefaceMode, defaced bool) {
	t.Helper()
	e := newEnv(t, envOptions{deface: tenantMode, postgres: address, routing: &tenant.RuleSet{Archive: []tenant.ArchiveRule{
		{Name: "heads", Storage: "main", Deface: rule},
	}}})
	spec := testkit.DefaultHead()
	e.sendAll(headFiles(t, spec))
	if r := e.settle(1); !done(r[0]) || r[0].Route.Deface != rule {
		t.Fatalf("the reception ended %s with route deface %q, want done with %q", r[0].State, r[0].Route.Deface, rule)
	}
	got, err := e.store.SeriesDefacing(e.ctx, spec.SeriesUID)
	if err != nil {
		t.Fatal(err)
	}
	if defaced != (got != nil && got.Defaced) {
		t.Fatalf("the series' defacing is %+v, want defaced %v", got, defaced)
	}
	steps := e.archivedStepEvents()
	if len(steps) != 1 {
		t.Fatalf("%d archived step events, want 1", len(steps))
	}
	want := int64(0)
	if defaced {
		want = 1
	}
	if steps[0].SeriesDefaced != want {
		t.Fatalf("the archived step event counts %d defaced series, want %d", steps[0].SeriesDefaced, want)
	}
}
