// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"
	"time"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestRejectionFlagsGiveTheWholePolicy guards the receiver's rejection
// flags: none given sends no policy, any one sends the whole policy with
// the others at their defaults, titles are taken by word or code, a wrong
// title or scope is refused, and --no-rejections on set removes it.
func TestRejectionFlagsGiveTheWholePolicy(t *testing.T) {
	parse := func(forSet bool, args ...string) (*v1.RejectionPolicy, bool, error) {
		t.Helper()
		var f rejectionFlags
		cmd := &cobra.Command{Use: "x"}
		f.add(cmd, forSet)
		if err := cmd.ParseFlags(args); err != nil {
			t.Fatal(err)
		}
		return f.policy(cmd)
	}
	if p, given, err := parse(false); p != nil || given || err != nil {
		t.Errorf("no flag: %v %v %v; want nothing", p, given, err)
	}
	p, given, err := parse(false, "--rejection-caller", "CT1@10.0.0.0/24", "--rejection-title", "quality", "--rejection-title", "131360",
		"--rejection-before-storage", "30m")
	switch {
	case err != nil || !given:
		t.Fatalf("a policy: %v %v", given, err)
	case len(p.GetCallers()) != 1 || p.GetCallers()[0] != "CT1@10.0.0.0/24":
		t.Errorf("callers %v", p.GetCallers())
	case len(p.GetTitles()) != 2 || p.GetTitles()[0] != v1.RejectionTitle_REJECTION_TITLE_QUALITY || p.GetTitles()[1] != v1.RejectionTitle_REJECTION_TITLE_WITHDRAWN:
		t.Errorf("titles %v", p.GetTitles())
	case p.GetScope() != v1.RejectionScope_REJECTION_SCOPE_RECEIVER:
		t.Errorf("scope %v, want the receiver by default", p.GetScope())
	case p.GetBeforeStorage().AsDuration() != 30*time.Minute:
		t.Errorf("before storage %v", p.GetBeforeStorage().AsDuration())
	}
	if _, _, err := parse(false, "--rejection-title", "bogus"); err == nil {
		t.Error("an unknown title was taken")
	}
	if _, _, err := parse(false, "--rejection-scope", "everywhere"); err == nil {
		t.Error("an unknown scope was taken")
	}
	if p, given, err := parse(false, "--rejection-scope", "tenant"); err != nil || !given || p.GetScope() != v1.RejectionScope_REJECTION_SCOPE_TENANT {
		t.Errorf("scope tenant: %v %v %v", p, given, err)
	}
	if p, given, err := parse(true, "--no-rejections"); p != nil || !given || err != nil {
		t.Errorf("--no-rejections: %v %v %v; want the policy removed", p, given, err)
	}
}
