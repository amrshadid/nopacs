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
		{"storage", "create"}, {"storage", "update"}, {"retention", "rule", "create"}, {"retention", "rule", "update"},
		{"tenant", "create"}, {"transfer", "create"}, {"key", "create"}, {"study", "link", "create"},
		{"webhook", "create"}, {"webhook", "update"},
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

// TestRefusalsOfEveryCreateAndUpdateNameTheFlag guards the printing of a
// refusal for the commands that make or change a thing: the server's
// "<field path>: is required" reads "--root: is required" for each flag a
// command maps, a path with no flag (the storage's name, an argument) is left
// as the server wrote it, and a plain word that is not a path is not touched.
func TestRefusalsOfEveryCreateAndUpdateNameTheFlag(t *testing.T) {
	for _, path := range [][]string{
		{"storage", "create"}, {"storage", "update"}, {"retention", "rule", "create"}, {"retention", "rule", "update"},
		{"tenant", "create"}, {"transfer", "create"}, {"key", "create"}, {"study", "link", "create"},
		{"webhook", "create"}, {"webhook", "update"},
	} {
		cmd := findCommand(t, path...)
		table := fieldFlagsOf(cmd)
		if len(table) == 0 {
			t.Errorf("%v has no field table", path)
		}
		for field, flags := range table {
			in, want := field+": is required", flagList(flags)+": is required"
			if got := withFlagNames(cmd, in); got != want {
				t.Errorf("%v: withFlagNames(%q) = %q, want %q", path, in, got, want)
			}
		}
	}
	create := findCommand(t, "storage", "create")
	for _, c := range []struct{ in, want string }{
		{"storage.directory.root: is required", "--root: is required"},
		{"storage.s3.secret_access_key: is required", "--credential-env or --credential-file: is required"},
		{"storage.name: is required", "storage.name: is required"},
		{"the tier of the storage is wrong", "the tier of the storage is wrong"},
	} {
		if got := withFlagNames(create, c.in); got != c.want {
			t.Errorf("withFlagNames(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// A one-word field is a name only where a message or a clause starts with
	// it and a colon follows; the same word inside a sentence is English.
	key := findCommand(t, "key", "create")
	for _, c := range []struct{ in, want string }{
		{"networks: lists at most 64 networks", "--network: lists at most 64 networks"},
		{"key rules, networks: is wrong", "key rules, --network: is wrong"},
		{"a key with networks and expire_after unset", "a key with networks and expire_after unset"},
	} {
		if got := withFlagNames(key, c.in); got != c.want {
			t.Errorf("withFlagNames(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := withFlagNames(findCommand(t, "transfer", "create"), "the receiver, the reason and the move are fine"); got != "the receiver, the reason and the move are fine" {
		t.Errorf("a plain sentence was rewritten: %q", got)
	}
}
