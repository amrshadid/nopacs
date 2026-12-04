// SPDX-License-Identifier: Apache-2.0

package cli

// SurfaceCommands is the surfaces table's command for each method, by
// "Service.Method", for the tests of package cli_test that run those commands.
func SurfaceCommands() map[string]string {
	out := make(map[string]string, len(surfaces))
	for m, s := range surfaces {
		out[m] = s.Command
	}
	return out
}
