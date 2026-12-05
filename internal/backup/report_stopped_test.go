// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// tenantSection returns the lines of the report text out under the tenant
// named name, up to the next tenant or the end.
func tenantSection(t *testing.T, out, name string) string {
	t.Helper()
	_, rest, ok := strings.Cut(out, "\nTenant "+name+":\n")
	if !ok {
		t.Fatalf("the report has no section for the tenant %s:\n%s", name, out)
	}
	if i := strings.Index(rest, "\nTenant "); i >= 0 {
		rest = rest[:i]
	}
	return rest
}

// TestStoppedReportClaimsNothingOfItsTenant guards the report of a run that
// stopped: the tenant it stopped on, reconciled part way or being fenced,
// says it stopped and was not reconciled, names the owner records already
// taken, and has none of the lines of a tenant done (catalog rebuilt,
// correction records read, lost, left fenced, objects); a tenant done before
// it keeps its lines; and a tenant with no rebuild job has no line saying
// its catalog was rebuilt.
func TestStoppedReportClaimsNothingOfItsTenant(t *testing.T) {
	rep := Report{Installation: "inst", Stopped: true, Tenants: []TenantResult{
		{Tenant: "done", Records: 2, Rebuild: tenant.Job{ID: "rb-1", State: tenant.JobState("done")}},
		{Tenant: "half", Stopped: true, Records: 4, Owners: []Owner{{Storage: "main", Generation: 3}},
			Rebuild: tenant.Job{ID: "rb-2", State: tenant.JobState("failed")}},
		{Tenant: "fencing", Stopped: true, Fenced: "the storage main's owner record names installation other"},
		{Tenant: "norebuild", Records: 1},
	}}
	var b strings.Builder
	if err := rep.Print(&b); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if s := tenantSection(t, out, "done"); !strings.Contains(s, "catalog rebuilt from the storages by job rb-1") {
		t.Fatalf("the tenant done before the stop lost its lines:\n%s", s)
	}
	for _, name := range []string{"half", "fencing"} {
		s := tenantSection(t, out, name)
		if !strings.Contains(s, "STOPPED here; the reason follows this report. This tenant is not reconciled.") {
			t.Fatalf("the tenant %s the run stopped on does not say so:\n%s", name, s)
		}
		for _, claim := range []string{"catalog rebuilt", "correction records read", "lost:", "left fenced", "objects:", "taken over at"} {
			if strings.Contains(s, claim) {
				t.Fatalf("the tenant %s the run stopped on says %q:\n%s", name, claim, s)
			}
		}
	}
	if s := tenantSection(t, out, "half"); !strings.Contains(s, "its storage main's owner record was already taken, at owner generation 3") {
		t.Fatalf("the stopped tenant does not name the owner record already taken:\n%s", s)
	}
	if s := tenantSection(t, out, "norebuild"); strings.Contains(s, "catalog rebuilt") {
		t.Fatalf("a tenant with no rebuild job says its catalog was rebuilt:\n%s", s)
	}
}
