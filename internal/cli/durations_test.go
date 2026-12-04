// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// TestDurationFlagsSayTheUnits guards the help of every flag that holds a
// length of time: it says the units the flag's own error says, "s, m, h, d or
// w", so a person never has to fail once to learn that days are taken.
func TestDurationFlagsSayTheUnits(t *testing.T) {
	const units = "s, m, h, d or w"
	var walk func(c *cobra.Command)
	checked := 0
	walk = func(c *cobra.Command) {
		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			u := f.Usage
			isSpan := f.Value.Type() == "duration" ||
				strings.Contains(u, "an age such as") || strings.Contains(u, "an age (") ||
				strings.Contains(u, "how long the links live") || strings.Contains(u, "how long without a file") ||
				strings.Contains(u, "how long to wait for") || strings.Contains(u, "the longest a reception")
			if !isSpan {
				return
			}
			checked++
			if !strings.Contains(u, units) {
				t.Errorf("%s --%s: help %q does not say %q", c.CommandPath(), f.Name, u, units)
			}
		})
		for _, s := range c.Commands() {
			walk(s)
		}
	}
	walk(Command(Env{}))
	if checked < 25 {
		t.Errorf("only %d duration flags found; the walk is wrong", checked)
	}
}
