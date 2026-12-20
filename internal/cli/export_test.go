// SPDX-License-Identifier: Apache-2.0

package cli

import v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"

// PlanSentence is planSentence, for the test of what it says is left out.
func PlanSentence(p *v1.DownloadPackage) string { return planSentence(p, nil) }

// SurfaceCommands is the surfaces table's command for each method, by
// "Service.Method", for the tests of package cli_test that run those commands.
func SurfaceCommands() map[string]string {
	out := make(map[string]string, len(surfaces))
	for m, s := range surfaces {
		out[m] = s.Command
	}
	return out
}
