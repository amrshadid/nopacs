// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli"
)

// TestEveryExampleFlagIsAVisibleFlag guards the examples of every command:
// each --flag a line of an example names is a visible flag of the command that
// line runs, or of the root, by the name it has now, so an example never teaches a flag
// that is renamed, hidden or missing.
func TestEveryExampleFlagIsAVisibleFlag(t *testing.T) {
	root := cli.Command(cli.Env{})
	checked := 0
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, line := range strings.Split(c.Example, "\n") {
			words := strings.Fields(line)
			if len(words) < 2 || words[0] != "nopacs" {
				continue
			}
			var path []string
			for _, w := range words[1:] {
				if strings.HasPrefix(w, "-") || strings.ContainsAny(w, "'\"$<") {
					break
				}
				path = append(path, w)
			}
			found, _, err := root.Find(path)
			if err != nil {
				continue
			}
			for _, w := range words {
				if !strings.HasPrefix(w, "--") || w == "--" {
					continue
				}
				name, _, _ := strings.Cut(strings.TrimPrefix(w, "--"), "=")
				f := found.Flags().Lookup(name)
				if f == nil {
					f = root.PersistentFlags().Lookup(name)
				}
				if f == nil || f.Hidden || f.Name != name {
					t.Errorf("the example %q of %s names --%s, which is not a visible flag of %s under that name", strings.TrimSpace(line), c.CommandPath(), name, found.CommandPath())
				}
				checked++
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	if checked < 50 {
		t.Errorf("only %d flags named in examples", checked)
	}
}
