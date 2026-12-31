// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli"
)

// examplesDoNotReach are the methods whose command's examples do not reach
// them against the fake: they need a file of lookup codes or a worklist step
// the fake does not hold, stream what the example cannot end, or confirm on a
// terminal. The source scan covers them; a method is added here only when its
// command is known to be the one that calls it.
var examplesDoNotReach = map[string]bool{
	"CorrectionService.DeleteBatch": true, "CorrectionService.ResolveInstances": true, "DeidService.Code": true,
	"DeidService.ImportLookupCodes": true, "MetadataService.GetInstanceMetadata": true, "MetadataService.GetSeriesMetadata": true,
	"MonitorService.Watch": true, "NodeService.UpdateNode": true, "ProfileService.ExplainProfile": true,
	"QuarantineService.DecideQuarantinedFiles": true, "SenderService.TestSender": true, "TenantService.ReclaimTenant": true,
	"WebhookService.SkipWebhookEvent": true, "WorklistService.CreateStep": true, "WorklistService.UpdateStep": true,
	// A change reads the record first, which the fake does not hold here:
	// prepared_test.go changes one it does.
	"PreparedService.UpdatePreparedPatient": true, "PreparedService.UpdatePreparedStudy": true,
	// A request is made to a server with no key, a request's status is asked
	// with the key that request made, and an approval needs a request and its
	// code: keyrequest_test.go runs all three against the fake.
	"AccessService.RequestKey": true, "AccessService.KeyRequestStatus": true, "AccessService.ApproveKeyRequest": true,
}

// TestSurfacesAreCalledByTheirCommand guards the surfaces table's claim that
// a command is what calls a method, beyond the source scan (which proves only
// that some command line code calls it): the examples in each command's help
// are run against the fake server, and for every method whose named command
// has an example that reaches it, the server must have received that method.
// A method the table names under another command than the one that calls it
// fails here. The methods no example reaches (an example that needs an
// identifier the fake does not hold) stay with the source scan; the test says
// how many.
func TestSurfacesAreCalledByTheirCommand(t *testing.T) {
	examples := map[string][][]string{}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		text := strings.ReplaceAll(c.Example, "\\\n", " ")
		for _, line := range strings.Split(text, "\n") {
			words := exampleWords(line)
			if len(words) < 2 || !runnableExample(words) {
				continue
			}
			path := strings.TrimPrefix(c.CommandPath(), "nopacs ")
			if strings.Join(words[1:], " ") == path || strings.HasPrefix(strings.Join(words[1:], " "), path+" ") {
				examples[path] = append(examples[path], words)
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(cli.Command(cli.Env{}))

	proven, unproven := 0, 0
	var missed []string
	for method, command := range cli.SurfaceCommands() {
		if command == "" {
			continue
		}
		path, _, _ := strings.Cut(command, " --")
		svc, name, _ := strings.Cut(method, ".")
		procedure := "/nopacs.v1." + svc + "/" + name
		reached := false
		for _, words := range examples[path] {
			r := newArchiveRig(t)
			dir := t.TempDir()
			for _, f := range []string{"research.json", "rules.json", "patients.csv", "doc.json", "template.json"} {
				_ = os.WriteFile(filepath.Join(dir, f), []byte("{}"), 0o600)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			runExample(ctx, r.env, dir, words[1:]...)
			cancel()
			if r.fake.LastRequest(procedure) != nil {
				reached = true
				break
			}
		}
		if reached {
			proven++
		} else {
			unproven++
			missed = append(missed, method)
		}
	}
	sort.Strings(missed)
	t.Logf("%d methods are proven called by their named command, %d are left to the source scan", proven, unproven)
	for _, m := range missed {
		if !examplesDoNotReach[m] {
			t.Errorf("%s: no example of %q reaches it, so the table's naming of the command is not proved; fix the table, or give the command an example the fake can answer", m, cli.SurfaceCommands()[m])
		}
	}
	if proven < 40 {
		t.Errorf("only %d methods reached by the named command's examples; the walk of the examples is wrong", proven)
	}
}
