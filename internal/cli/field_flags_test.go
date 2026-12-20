// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"

	"github.com/spf13/cobra"
)

// findCommand returns the command at path from a fresh root.
func findCommand(t *testing.T, path ...string) *cobra.Command {
	t.Helper()
	cmd, _, err := Command(Env{}).Find(path)
	if err != nil || cmd == nil || cmd.Name() != path[len(path)-1] {
		t.Fatalf("no command %v: %v", path, err)
	}
	return cmd
}

// TestEveryMappedFieldNamesAFlagTheCommandHas guards the tables that turn the
// server's field paths into flags: each flag a table names exists on the
// command that carries it, for create and for update, so a renamed flag cannot
// leave an error naming a flag that is gone.
func TestEveryMappedFieldNamesAFlagTheCommandHas(t *testing.T) {
	for _, path := range [][]string{
		{"sender", "create"}, {"sender", "update"},
		{"receiver", "create"}, {"receiver", "update"},
		{"node", "create"}, {"node", "update"},
		{"correction", "delete"}, {"correction", "merge"}, {"key", "extend"}, {"replica", "detach"},
	} {
		cmd := findCommand(t, path...)
		table := fieldFlagsOf(cmd)
		if len(table) == 0 {
			t.Errorf("%v has no field table", path)
		}
		for field, flags := range table {
			if len(flags) == 0 {
				t.Errorf("%v: field %s maps to no flag", path, field)
			}
			for _, f := range flags {
				if cmd.Flags().Lookup(f) == nil {
					t.Errorf("%v: field %s maps to --%s, which the command does not have", path, field, f)
				}
			}
		}
	}
}

// TestWithFlagNames guards the rewriting of a refusal: a field path becomes
// the flag, a longer path or a word that holds one is left alone, and a field
// with several flags names them all.
func TestWithFlagNames(t *testing.T) {
	create := findCommand(t, "receiver", "create")
	sender := findCommand(t, "sender", "create")
	for _, c := range []struct {
		cmd      *cobra.Command
		in, want string
	}{
		{create, "receiver.naming.patient: a label is empty", "--naming-patient: a label is empty"},
		{create, "receiver.dimse.port: no port is free", "--port: no port is free"},
		{create, "receiver.dimse.port.x: kept", "receiver.dimse.port.x: kept"},
		{create, "myreceiver.dimse.port: kept", "myreceiver.dimse.port: kept"},
		{create, "receiver.naming: a rule", "--naming-patient, --naming-study or --naming-series: a rule"},
		{sender, "sender.dimse.port is wrong and sender.stow.url too.", "--port is wrong and --url too."},
		{sender, "sender.stow.credential: is empty", "--credential-env, --credential-file or --credential-stdin: is empty"},
		{sender, "tenant.name: unchanged", "tenant.name: unchanged"},
		{sender, `sender.stow.url: "http://sender.stow.url/x" is refused`, `--url: "http://sender.stow.url/x" is refused`},
	} {
		if got := withFlagNames(c.cmd, c.in); got != c.want {
			t.Errorf("withFlagNames(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
