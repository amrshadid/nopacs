// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"strings"

	"github.com/amrshadid/nopacs/internal/cli"
)

// renderExitStatuses writes the table of every exit status of `nopacs`, made
// from the table its help and agent guide use. The kinds' table above lists
// the statuses an API error gives (1 to 10); a followed job that ended
// partial or a gateway key rotation that only finished an earlier one (11),
// and a success (0), come from no error kind, so only this table has them.
func renderExitStatuses() string {
	var b strings.Builder
	b.WriteString("\n## Exit statuses of `nopacs`\n\n" +
		"Every status the command can return, whether an API error gives it or not. A job followed with `job watch` or\n" +
		"`--wait` that ended partial, and a `mcp rotate-key` that only finished an earlier rotation, are status 11, which no\n" +
		"error kind carries.\n\n")
	b.WriteString("| Exit status | What it means |\n|---|---|\n")
	for _, e := range cli.ExitCodes() {
		fmt.Fprintf(&b, "| %d | %s |\n", e.Code, cell(e.Meaning))
	}
	return b.String()
}
