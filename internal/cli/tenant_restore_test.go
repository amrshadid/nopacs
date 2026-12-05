// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
)

// TestTenantRestore guards "tenant restore": --preview shows what was found
// and registers nothing; --tenant-id is sent, so an id no removal recorded
// is not found; --yes restores the tenant; a run sent again with the
// idempotency key that restored it is answered the tenant, though the
// preview it begins with is now refused for the name taken; and the same run
// with a key that restored nothing is refused for the name taken (exit 8).
func TestTenantRestore(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("tenant", "delete", "lab1", "--yes")

	res := r.must("tenant", "restore", "lab1", "--preview")
	for _, want := range []string{"Tenant id", "fake-lab1", "Schema version", "The tenant has no storage."} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("the preview lacks %q:\n%s", want, res.stdout)
		}
	}
	if got := r.run("tenant", "show", "lab1"); got.code != 4 {
		t.Fatalf("the preview registered the tenant: %+v", got)
	}
	// --tenant-id is sent: a removal with another id is not found.
	if got := r.run("tenant", "restore", "lab1", "--tenant-id", "otherid", "--preview"); got.code != 4 || !strings.Contains(got.stderr, "no removal") {
		t.Errorf("a --tenant-id no removal recorded: %+v", got)
	}
	r.must("tenant", "restore", "lab1", "--tenant-id", "fake-lab1", "--preview")

	res = r.must("tenant", "restore", "lab1", "--yes", "--idempotency-key", "restore-1")
	if !strings.Contains(res.stdout, "lab1") || !strings.Contains(res.stdout, "ready") {
		t.Errorf("the restore printed:\n%s", res.stdout)
	}
	r.must("tenant", "show", "lab1")

	res = r.must("tenant", "restore", "lab1", "--yes", "--idempotency-key", "restore-1")
	if !strings.Contains(res.stdout, "lab1") {
		t.Errorf("the repeat printed:\n%s", res.stdout)
	}
	if got := r.run("tenant", "restore", "lab1", "--yes", "--idempotency-key", "restore-2"); got.code != 8 || !strings.Contains(got.stderr, "exists") {
		t.Errorf("a key that restored nothing: %+v", got)
	}
}
