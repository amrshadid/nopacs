// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// rootLong is the page a person reads first: what nopacs is, how its things
// connect, and where to begin. How to reach a server and what the exit codes
// mean are asked for by name (helpTopics), because they are not what a person
// needs before the first command. The map is indented four spaces so a
// Markdown page made from this text shows it as it is.
const rootLong = `nopacs is a medical imaging archive. It receives DICOM, de-identifies it,
keeps it whole, and gives it back to people and programs with keys. nopacs is
its command line.

How the things fit together:

    installation             one server and its data
     └ tenant                one archive inside it, with its own database
        ├ storage            where its files are kept (a directory or an S3 bucket)
        ├ profile            how files are de-identified (versioned rules)
        ├ receiver           how data arrives: writes to a storage, through a profile
        ├ sender / node      where data goes to / is pulled in from
        └ patient > study > series > instance     what it holds
     key + grant             who may do what: a grant gives a key a role on a tenant

First steps (on the server's machine, no key needed; set NOPACS_DATA_DIR to
the server's data directory, or pass --data-dir):

    nopacs tenant create lab1
    nopacs tenant status lab1      what it has, and what it still needs to receive data
    nopacs <noun> --help           what each thing is, what it needs, an example

Typed alone in a terminal, nopacs opens guided screens for the same tasks. In a
script or a pipe, nopacs alone prints the usage and the commands by task, and exits 2.

Output is a table for a person; with --json it is one JSON document for a
program. More, by name:

    nopacs help connecting         reach a server on the network: keys, TLS, contexts
    nopacs help roles              what reader, writer, operator and admin may do
    nopacs help exit-codes         what each exit status means`

// rolesText says what each role allows, once. The grant help, the roles help
// topic and the --role flags use it, so they never disagree.
const rolesText = `Roles:
  reader    see the catalog, download, watch receptions and jobs
  writer    also store files (STOW-RS) and keep the worklist
  operator  also send, release or reject quarantined files, try profiles, retry receptions
  admin     also change configuration: storages, receivers, profiles, grants, holds, corrections
  uploader  only upload (STOW-RS) into the receivers that list the key, read those
            receivers and follow the receptions the key's own uploads made
A role from reader to admin includes the roles above it in this list. The
uploader role stands apart: it includes none of them, none includes it, and
it is held on a tenant only. A key holds a role on one tenant, or on the
installation, through a grant. A key made with no role can do
nothing until a grant gives it one.`

// connectingText is the help topic on reaching a server.
const connectingText = `By default nopacs reaches the server on the local socket in the data directory
(--data-dir, or NOPACS_DATA_DIR), as the operating system user that runs the
server, with no key. With --server (or NOPACS_SERVER) it reaches a server on
the network over TLS, with the key read from NOPACS_KEY or from the file named
by --key-file. A key is never an argument: arguments are visible to every user
of the machine and are kept in shell history. A key that works only with a TLS
client certificate is used with --tls-client-cert and --tls-client-key. A
context (nopacs context --help) saves a server with its key file and TLS files
under a name: --context NAME, NOPACS_CONTEXT, or the current context.

Output is a table for a person. With --json it is one JSON document with a
"schemaVersion" field, for a program. An error is one line on standard error;
with --json that line is a JSON object whose "reason" is a fixed word.`

// helpTopic is a page of the help that names no command.
type helpTopic struct {
	name, short, text string
}

// helpTopics returns the topics "nopacs help NAME" prints, in the order the
// root page lists them.
func helpTopics() []helpTopic {
	return []helpTopic{
		{"connecting", "reach a server on the network: keys, TLS, contexts", connectingText},
		{"roles", "what reader, writer, operator and admin may do", rolesText},
		{"exit-codes", "what each exit status means", exitCodesText()},
	}
}

// the groups the root's command list is divided into, in the order a task
// goes: set a tenant up, find what it holds, move data, watch it arrive, change
// and keep it, give people access, connect other systems, run the installation.
const (
	groupSetup    = "setup"
	groupFind     = "find"
	groupMove     = "move"
	groupWatch    = "watch"
	groupKeep     = "keep"
	groupAccess   = "access"
	groupConnect  = "connect"
	groupInstall  = "installation"
	groupOtherCmd = "other"
)

// commandGroups lists the groups, their headings and their commands.
var commandGroups = []struct {
	id, title string
	commands  []string
}{
	{groupSetup, "Set up a tenant:", []string{"tenant", "storage", "profile", "receiver", "route", "setting"}},
	{groupFind, "Find and read:", []string{"catalog", "search", "topic", "patient", "study", "series"}},
	{groupMove, "Move data in and out:", []string{"dataset", "upload", "prepared", "sender", "job", "node", "transfer"}},
	{groupWatch, "Watch arrivals:", []string{"reception", "quarantine"}},
	{groupKeep, "Change and keep:", []string{"correction", "rejection", "hold", "retention", "replica", "deid"}},
	{groupAccess, "Access:", []string{"key", "grant", "whoami", "context"}},
	{groupConnect, "Connect other systems:", []string{"webhook", "worklist", "mcp"}},
	{groupInstall, "The installation:", []string{"audit", "backup", "health", "version"}},
	{groupOtherCmd, "Other:", []string{"agent-guide", "licenses", "help", "completion"}},
}

// groupCommands puts the root's commands in their groups, so the list reads as
// the work does and "nopacs --help" is not an alphabetical wall. A command no
// group names is a mistake the tests catch (TestEveryCommandIsInAGroup).
func groupCommands(root *cobra.Command) {
	for _, g := range commandGroups {
		root.AddGroup(&cobra.Group{ID: g.id, Title: g.title})
	}
	root.SetHelpCommandGroupID(groupOtherCmd)
	root.SetCompletionCommandGroupID(groupOtherCmd)
	for _, c := range root.Commands() {
		for _, g := range commandGroups {
			if slices.Contains(g.commands, c.Name()) {
				c.GroupID = g.id
			}
		}
	}
}

// nounMap is the short map of the commands, by task, that "nopacs" alone
// prints when it cannot open the guided screens: the same groups the root's
// help lists, one line each, so a person reading a log sees where to begin.
func nounMap() string {
	var b strings.Builder
	b.WriteString("\nThe commands, by task:\n")
	width := 0
	for _, g := range commandGroups {
		width = max(width, len(g.title))
	}
	for _, g := range commandGroups {
		b.WriteString("  " + g.title + strings.Repeat(" ", width-len(g.title)+1) + strings.Join(g.commands, " ") + "\n")
	}
	b.WriteString("\nnopacs <noun> --help says what a thing is and what it needs; nopacs help lists the topics.\n")
	return b.String()
}

// newHelp builds the help command: it prints a command's help as cobra's does,
// and a topic (helpTopics) that names no command.
func (a *app) newHelp() *cobra.Command {
	names := make([]string, 0, 3)
	for _, t := range helpTopics() {
		names = append(names, t.name)
	}
	cmd := &cobra.Command{
		Use:   "help [command | topic]",
		Short: "Help about any command, or about connecting, roles or exit-codes",
		Long: `Help about any command. "nopacs help NOUN VERB" prints the same as
"nopacs NOUN VERB --help". The topics, which name no command, are: ` + strings.Join(names, ", ") + `.`,
		RunE: func(c *cobra.Command, args []string) error {
			if len(args) == 1 {
				for _, t := range helpTopics() {
					if t.name == args[0] {
						c.Println(t.text)
						return nil
					}
				}
			}
			target, _, err := c.Root().Find(args)
			if len(args) > 0 && (target == nil || err != nil || target == c.Root()) {
				return fault.New(fault.Invalid, "no command or topic named "+output.Clean(strings.Join(args, " "))+"; topics: "+strings.Join(names, ", "))
			}
			target.InitDefaultHelpFlag()
			target.InitDefaultVersionFlag()
			return target.Help()
		},
	}
	cmd.ValidArgsFunction = func(c *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		var out []string
		for _, t := range helpTopics() {
			if len(args) == 0 && strings.HasPrefix(t.name, toComplete) {
				out = append(out, t.name+"\t"+t.short)
			}
		}
		for _, sub := range c.Root().Commands() {
			if len(args) == 0 && sub.IsAvailableCommand() && sub.Name() != "help" && strings.HasPrefix(sub.Name(), toComplete) {
				out = append(out, sub.Name()+"\t"+sub.Short)
			}
		}
		return out, cobra.ShellCompDirectiveNoFileComp
	}
	return cmd
}
