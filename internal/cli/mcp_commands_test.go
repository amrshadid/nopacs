// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// leafCommands returns the path of every command of the tree a person can
// run, without the program's name: the commands with no verbs under them,
// and those with verbs that also do something of their own (search takes a
// condition and flags; a noun alone only names its verbs). Hidden ones,
// which only say where a command moved, are left out, and so is completion,
// which writes a script for the person's own shell.
func leafCommands(root *cobra.Command) []string {
	var out []string
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Hidden || c.Name() == "completion" {
			return
		}
		own := strings.Contains(c.Use, " ") || c.LocalNonPersistentFlags().HasFlags()
		if c != root && (len(c.Commands()) == 0 || own) {
			out = append(out, strings.TrimPrefix(c.CommandPath(), "nopacs "))
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	slices.Sort(out)
	return out
}

// mcpClosedReasons is the closed list of reasons a command may have no tool.
// Reading is not among them: a command that only reads has the tool that
// serves it. A new reason is added here, in the same change as the command
// that needs it, so the list never grows unseen.
var mcpClosedReasons = []mcpWhy{whyStream, whyDestination, whyValues, whySecret, whyBulk, whyMasked, whyData, whyLocal, whyOperator}

// TestMCPCoversEveryCommand guards the one table of what an assistant has
// for each command: every command of the tree has a tool or a reason from the
// closed list, never both and never "reads"; no entry names a command the
// tree lacks; and each entry's tool, read-back command and document form are
// ones that exist. A new command fails here until it is given one or the
// other; a tool that runs commands serves only the commands that fit it (a
// read tool only reads).
func TestMCPCoversEveryCommand(t *testing.T) {
	root := Command(Env{})
	leaves := leafCommands(root)
	if len(leaves) < 150 {
		t.Fatalf("only %d commands found; the walk is wrong", len(leaves))
	}
	tools := map[string]bool{}
	for _, tool := range (&mcpTools{root: root}).list() {
		tools[tool.Name] = true
	}
	for _, path := range leaves {
		c, ok := mcpCommands[path]
		switch {
		case !ok:
			t.Errorf("%q has no entry in mcpCommands: give it a tool, or a reason why the assistant has none", path)
		case (c.tool == "") == (c.why == ""):
			t.Errorf("%q: an entry has a tool or a reason, exactly one", path)
		case c.tool != "" && !tools[c.tool]:
			t.Errorf("%q: tool %q is not a tool nopacs mcp lists", path, c.tool)
		case c.why != "" && !slices.Contains(mcpClosedReasons, c.why):
			t.Errorf("%q: %q is not a reason from the closed list", path, c.why)
		case c.why != "" && c.note == "":
			t.Errorf("%q: a command with no tool needs its note: the assistant tells the person why", path)
		}
	}
	for _, s := range mcpReadTools {
		for _, path := range mcpActions(s.name) {
			if !mcpCommands[path].reads {
				t.Errorf("%q: read tool %s runs a command that does not only read", path, s.name)
			}
		}
	}
	for path, c := range mcpCommands {
		if !slices.Contains(leaves, path) {
			t.Errorf("mcpCommands names %q, which is not a command", path)
		}
		if c.show != "" && commandAt(root, c.show) == nil {
			t.Errorf("%q: its read-back %q is not a command", path, c.show)
		}
		if cmd := commandAt(root, path); cmd != nil && c.document == "flag" && cmd.Flags().Lookup(documentFlag) == nil {
			t.Errorf("%q takes its document as --%s, which it lacks", path, documentFlag)
		}
		if c.readsWithout != "" {
			if cmd := commandAt(root, path); cmd != nil && cmd.Flags().Lookup(c.readsWithout) == nil {
				t.Errorf("%q: readsWithout names --%s, which it lacks", path, c.readsWithout)
			}
		}
	}
	for _, s := range mcpChangeTools {
		if len(mcpActions(s.name)) == 0 {
			t.Errorf("tool %s runs no command", s.name)
		}
	}
}

// positionalWords returns the names a usage line gives its arguments: each
// word that is not a flag nor a flag's value, split at "|" and stripped of
// brackets, so "<tenant> (FILE | --record ID)" gives tenant and FILE.
func positionalWords(use string) []string {
	var out []string
	afterFlag := false
	for _, tok := range strings.Fields(use)[1:] {
		bare := strings.Trim(tok, "()[]|.")
		if strings.HasPrefix(bare, "-") && bare != "-" {
			// A flag; its value follows unless it is a switch alone in
			// brackets ("[--yes]").
			afterFlag = !strings.HasSuffix(tok, "]")
			continue
		}
		if afterFlag {
			afterFlag = false
			continue
		}
		for _, part := range strings.Split(bare, "|") {
			if p := strings.Trim(part, "<>()[]."); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// TestMCPToolArgumentsNameNoLocalFile guards the arguments of each command
// a tool runs: a usage that names a FILE, a DIR or a PATH among its
// arguments must be one of those listed here with why it reaches no file
// of this computer, so a command that would read one is never offered
// unseen.
func TestMCPToolArgumentsNameNoLocalFile(t *testing.T) {
	known := map[string]string{
		"route create": `its FILE is "-": the document argument, read on standard input`,
		"job import":   "its path is under the receiver's import root, on the server",
	}
	root := Command(Env{})
	for path, c := range mcpCommands {
		// download_data takes its own arguments, never a command's flags; its
		// tests (TestMCPDownload...) guard what it reads and writes.
		if c.tool == "" || c.tool == toolDownloadData {
			continue
		}
		cmd := commandAt(root, path)
		if cmd == nil {
			continue
		}
		for _, word := range positionalWords(cmd.Use) {
			switch w := strings.ToLower(word); {
			case w == "file" || w == "dir" || w == "path" || strings.HasPrefix(w, "file."):
				if _, ok := known[path]; !ok {
					t.Errorf("%s: its usage %q names %s as an argument; a tool must not read a file of this computer", path, cmd.Use, word)
				}
			}
		}
	}
}

// TestMCPToolsTakeNoLocalFile guards that no tool takes a flag that reads
// or writes a file of this computer, its environment or standard input: a
// flag whose help says so must be refused by flagRefusal, so the assistant
// reaches nothing the person did not give it.
func TestMCPToolsTakeNoLocalFile(t *testing.T) {
	root := Command(Env{})
	local := []string{"this computer", "standard input", "your own computer", "on this machine", "environment variable", "path of a file", "readable only by you"}
	for path, c := range mcpCommands {
		// download_data takes its own arguments, never a command's flags; its
		// tests (TestMCPDownload...) guard what it reads and writes.
		if c.tool == "" || c.tool == toolDownloadData {
			continue
		}
		cmd := commandAt(root, path)
		if cmd == nil {
			continue
		}
		cmd.Flags().VisitAll(func(f *pflag.Flag) {
			u := strings.ToLower(f.Usage)
			for _, w := range local {
				if strings.Contains(u, w) && flagRefusal(c, f) == "" {
					t.Errorf("%s --%s says %q but a tool takes it", path, f.Name, w)
				}
			}
		})
		for _, name := range []string{"yes", "wait", "file", "out", "credential-file", "credential-env", "credential-stdin", "map-csv", "client-cert", "local", "db-env", "db-file", "document"} {
			if f := cmd.Flags().Lookup(name); f != nil && flagRefusal(c, f) == "" {
				t.Errorf("%s --%s is taken by a tool", path, name)
			}
		}
	}
}
