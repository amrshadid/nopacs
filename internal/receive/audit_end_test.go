// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// endedEntries returns the tenant's audit entries of ended receptions.
func (e *env) endedEntries() []master.AuditEntry {
	e.t.Helper()
	out, _, err := e.store.ListAudit(e.ctx, master.AuditFilter{Method: reception.AuditMethodEnded}, master.Page{Limit: 100})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

// TestAReceptionThatEndsWritesOneAuditEntryWithItsCounts guards the entry a
// reception leaves when it ends: one entry, not one for each of its files,
// naming the receiver, the study by labels and the counts the reception
// itself holds, and written again for the same reception (a step taken twice
// after a crash) it is not written twice.
func TestAReceptionThatEndsWritesOneAuditEntryWithItsCounts(t *testing.T) {
	e := newEnv(t, envOptions{})
	e.send(studyFiles...)
	rs := e.settle(1)
	if len(rs) != 1 || !done(rs[0]) {
		t.Fatalf("receptions %+v", rs)
	}
	r := rs[0]
	e.waitFor("the ended entry", 3*time.Second, func() bool { return len(e.endedEntries()) == 1 })
	entries := e.endedEntries()
	if len(entries) != 1 {
		t.Fatalf("%d ended entries for 7 files in one reception, want 1: %+v", len(entries), entries)
	}
	got := entries[0]
	want := map[string]string{
		reception.AuditDetailReception: r.ID,
		reception.AuditDetailReceiver:  "dimse",
		reception.AuditDetailState:     "done",
		reception.AuditDetailReceived:  strconv.FormatInt(r.Counts.FilesReceived, 10),
		reception.AuditDetailArchived:  strconv.FormatInt(r.Counts.FilesArchived, 10),
		reception.AuditDetailHeld:      strconv.FormatInt(r.Counts.FilesQuarantined, 10),
		reception.AuditDetailDuplicate: strconv.FormatInt(r.Counts.FilesDuplicate, 10),
	}
	for k, v := range want {
		if got.Details[k] != v {
			t.Errorf("detail %s = %q, want %q", k, got.Details[k], v)
		}
	}
	if r.Counts.FilesReceived != 7 || got.Details[reception.AuditDetailArchived] != "7" {
		t.Errorf("counts: reception %+v, entry %v", r.Counts, got.Details)
	}
	if got.Object != r.PatientLabel+"/"+r.StudyLabel || got.TenantName != "lab" || got.LocalUser != "server" || got.Outcome != master.OutcomeDone {
		t.Errorf("entry = %+v", got)
	}
	for _, v := range got.Details {
		if strings.Contains(v, ".dcm") || strings.Contains(v, "/") {
			t.Errorf("a detail holds a file name or a path: %q", v)
		}
	}
	// The same reception recorded again adds nothing.
	if err := e.p.recordEnded(e.ctx, r); err != nil {
		t.Fatalf("recording again: %v", err)
	}
	if n := len(e.endedEntries()); n != 1 {
		t.Errorf("%d entries after recording again, want 1", n)
	}
}

// TestAReceptionNotEndedWritesNoEntry guards that only an end is recorded.
func TestAReceptionNotEndedWritesNoEntry(t *testing.T) {
	e := newEnv(t, envOptions{manual: true})
	if err := e.p.recordEnded(e.ctx, tenant.Reception{ID: "r1", State: reception.Identified}); err != nil {
		t.Fatal(err)
	}
	if n := len(e.endedEntries()); n != 0 {
		t.Errorf("%d entries for a reception not ended", n)
	}
}
