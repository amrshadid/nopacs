// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRetentionsCheckNotesTheStudiesDue guards the events of the studies
// due as the server writes them: a study archived under a review rule of
// one day is noted by the first check after its due time, one
// retention_due event with its labels and the rule, and a second check
// writes none for it.
func TestRetentionsCheckNotesTheStudiesDue(t *testing.T) {
	r := newWorkRig(t)
	p := r.pipeline()
	r.accept(p, "MR_small.dcm")
	r.waitFor("the reception to be archived", time.Minute, func() bool { return r.archived(1) })
	for name, value := range map[string]string{"retention.shorten-notice": "1d", "retention.max-clock-step": "30d"} {
		if err := r.db.SetSetting(r.ctx, name, value, r.audit(), nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.db.CreateRetentionRule(r.ctx, tenant.RetentionRule{Name: "review1", DisposeAfter: tenant.RetentionPeriod{Days: 1},
		Action: tenant.RetentionReview}, tenant.RetentionChange{Now: time.Now(), Notice: 24 * time.Hour}, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	feed, ok := any(r.db).(tenant.Events)
	if !ok {
		t.Fatal("the rig's database keeps no event feed")
	}
	start, err := feed.EventCursor(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	r.w.setEngines(retentionEngines(t, r))
	ret := &tenantRetention{w: r.w, name: "lab", st: r.db, log: r.w.log}
	read := func() []*tenant.RetentionDue {
		t.Helper()
		page, err := feed.ReadEvents(r.ctx, start, []tenant.EventType{tenant.EventRetentionDue}, 100)
		if err != nil {
			t.Fatal(err)
		}
		var out []*tenant.RetentionDue
		for _, e := range page.Events {
			out = append(out, e.Payload.(*tenant.RetentionDue))
		}
		return out
	}
	if err := ret.once(r.ctx); err != nil {
		t.Fatalf("the check before the due time: %v", err)
	}
	if got := read(); len(got) != 0 {
		t.Fatalf("before the due time: %+v, want no event", got)
	}
	r.w.now = func() time.Time { return time.Now().Add(72 * time.Hour) }
	if err := ret.once(r.ctx); err != nil {
		t.Fatalf("the check after the due time: %v", err)
	}
	got := read()
	if len(got) != 1 || got[0].Rule != "review1" || got[0].PatientLabel == "" || got[0].StudyLabel == "" {
		t.Fatalf("after the due time: %+v, want one event of rule review1 with the study's labels", got)
	}
	if err := ret.once(r.ctx); err != nil {
		t.Fatalf("the next check: %v", err)
	}
	if again := read(); len(again) != 1 {
		t.Fatalf("a second check wrote another event: %+v", again)
	}
}
