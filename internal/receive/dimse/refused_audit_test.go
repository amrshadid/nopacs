// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"sync"
	"testing"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
)

// TestRefusedCallerIsAudited guards the trace a caller the receiver does
// not list leaves: dcmtk's echoscu, calling as a title no rule lists, is
// refused, and the refusal is handed to the audit with who called (its
// titles and address), at which receiver, as refused; the caller the
// receiver lists leaves no such entry.
func TestRefusedCallerIsAudited(t *testing.T) {
	echoscu := tool(t, "echoscu")
	var mu sync.Mutex
	var entries []master.AuditEntry
	s := listen(t, row(), &fakeSink{}, nil, func(c *dimse.Config) {
		c.Tenant = "lab"
		c.Audit = func(e master.AuditEntry) {
			mu.Lock()
			entries = append(entries, e)
			mu.Unlock()
		}
	})
	if out, err := command(t, echoscu, "-aet", "SCANNER", "-aec", "ARCHIVE", s.host, s.port).CombinedOutput(); err != nil { // #nosec G204
		t.Fatalf("echoscu as an admitted caller: %v\n%s", err, out)
	}
	if out, err := command(t, echoscu, "-aet", "STRANGER", "-aec", "ARCHIVE", s.host, s.port).CombinedOutput(); err == nil { // #nosec G204
		t.Fatalf("echoscu as a stranger succeeded:\n%s", out)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(entries) != 1 {
		t.Fatalf("%d audit entries, want 1 (the stranger's): %+v", len(entries), entries)
	}
	e := entries[0]
	if e.Method != "dimse.Associate" || e.Outcome != master.OutcomeRefused || e.TenantName != "lab" || e.Object != row().Name ||
		e.Details["calling_ae"] != "STRANGER" || e.Details["called_ae"] != "ARCHIVE" || e.ID == "" || e.Time.IsZero() {
		t.Fatalf("audit entry %+v, want the stranger's refused association at the receiver", e)
	}
	if e.RemoteAddress == "" || e.RemoteAddress[:len("127.0.0.1:")] != "127.0.0.1:" {
		t.Fatalf("audit entry's address %q, want the caller's with its port", e.RemoteAddress)
	}
}
