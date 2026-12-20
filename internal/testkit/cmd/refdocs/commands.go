// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/amrshadid/nopacs/internal/cli"
	"github.com/amrshadid/nopacs/internal/servecmd"
)

// noEnv reads no environment variable, so a default that depends on the
// machine the page is made on never reaches the page.
func noEnv(string) string { return "" }

// renderCommands writes both programs' command trees, as the programs'
// own command constructors define them.
func renderCommands(string) (string, error) {
	var b strings.Builder
	b.WriteString("Every command of the two programs, with the flags each takes. `nopacs <command> --help` prints the same,\n" +
		"with examples. Each program also has the commands `help` and `completion`, which the command library adds:\n" +
		"`completion bash` (also `zsh`, `fish` and `powershell`) writes the shell's completion script.\n\n" +
		"- [nopacs](#nopacs), the command line: a client of the API that links no database or storage driver.\n" +
		"- [nopacs-server](#nopacs-server): the server, and the commands that touch the data directory while it is stopped.\n\n")
	client := cli.Command(cli.Env{Getenv: noEnv})
	server := servecmd.Command(servecmd.Env{Getenv: noEnv})
	for _, root := range []*cobra.Command{client, server} {
		fmt.Fprintf(&b, "## %s\n\n", root.Name())
		fmt.Fprintf(&b, "%s\n\n", strings.TrimSpace(root.Long))
		if flags := flagTable(root.PersistentFlags()); flags != "" {
			b.WriteString("Flags every command takes:\n\n" + flags + "\n")
		}
		writeCommands(&b, root, 3)
	}
	return b.String(), nil
}

// writeCommands writes the visible subcommands of parent, depth first, each
// under a heading of level.
func writeCommands(b *strings.Builder, parent *cobra.Command, level int) {
	subs := slices.Clone(parent.Commands())
	slices.SortFunc(subs, func(x, y *cobra.Command) int { return strings.Compare(x.Name(), y.Name()) })
	for _, c := range subs {
		if c.Hidden || c.Name() == "help" || c.Name() == "completion" {
			continue
		}
		fmt.Fprintf(b, "%s `%s`\n\n", strings.Repeat("#", min(level, 6)), c.CommandPath())
		if c.Short != "" {
			fmt.Fprintf(b, "%s\n\n", c.Short)
		}
		if c.Runnable() {
			fmt.Fprintf(b, "Usage: `%s`\n\n", c.UseLine())
		}
		if c.Runnable() && parent.Root().Name() == "nopacs" {
			b.WriteString(assistantLine(strings.TrimPrefix(c.CommandPath(), "nopacs ")))
		}
		b.WriteString(commandFlags(c))
		writeCommands(b, c, level+1)
	}
}

// commandFlags writes a command's own flags: one table, or, for a command that
// groups its flags in the help, one table under each of the help's headings in
// the same order, with the flags no heading names last.
func commandFlags(c *cobra.Command) string {
	titles := cli.FlagSectionTitles(c)
	if len(titles) == 0 {
		if flags := flagTable(c.NonInheritedFlags()); flags != "" {
			return flags + "\n"
		}
		return ""
	}
	var b strings.Builder
	for _, title := range append(titles, "") {
		set := pflag.NewFlagSet(title, pflag.ContinueOnError)
		c.NonInheritedFlags().VisitAll(func(f *pflag.Flag) {
			if cli.FlagSection(f) == title {
				set.AddFlag(f)
			}
		})
		flags := flagTable(set)
		if flags == "" {
			continue
		}
		heading := title
		if heading == "" {
			heading = "Other flags"
		}
		b.WriteString("**" + heading + "**\n\n" + flags + "\n")
	}
	return b.String()
}

// flagTable writes the visible flags of set as a table, or nothing when it
// has none.
func flagTable(set *pflag.FlagSet) string {
	var rows []string
	set.VisitAll(func(f *pflag.Flag) {
		if f.Hidden || f.Name == "help" {
			return
		}
		name := "`--" + f.Name + "`"
		if f.Shorthand != "" {
			name += ", `-" + f.Shorthand + "`"
		}
		def := ""
		switch f.DefValue {
		case "", "[]", "false", "0", "0s":
		default:
			def = "`" + f.DefValue + "`"
		}
		// A reader needs to know a flag takes a whole number, not how many
		// bits hold it: a flag read as 64 bits so that it cannot wrap on a
		// 32-bit system before its range is checked is still "int" to them.
		typ := f.Value.Type()
		if typ == "int32" || typ == "int64" {
			typ = "int"
		}
		rows = append(rows, fmt.Sprintf("| %s | %s | %s | %s |", name, typ, def, cell(f.Usage)))
	})
	if len(rows) == 0 {
		return ""
	}
	return "| Flag | Type | Default | What it does |\n|---|---|---|---|\n" + strings.Join(rows, "\n") + "\n"
}

// assistantLine says which tool of the AI assistant's server runs the command,
// or why none does. It is empty for a path the table does not know, which the
// program's own test refuses.
func assistantLine(path string) string {
	tool, reason, found := cli.MCPCommandLine(path)
	switch {
	case !found:
		return ""
	case tool != "":
		return fmt.Sprintf("In an assistant ([over MCP](../use/mcp.md)): the tool `%s`.\n\n", tool)
	default:
		return fmt.Sprintf("In an assistant ([over MCP](../use/mcp.md)): no tool runs it (%s); the assistant gives the person the command line.\n\n", reason)
	}
}
