// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// The archive's levels were named subject, session and scan before they
// took the words DICOM uses (patient, study, series), which clinical staff
// and researchers both read. A script written with the earlier nouns and
// flags keeps working: each earlier noun is a hidden copy of the command,
// and each earlier flag name is read as the flag it became. Neither is in
// the help, the agent guide or the MCP tools, so nothing new is written
// with them.

// renamedFlags maps a flag's earlier name to its name now.
var renamedFlags = map[string]string{
	"subject":        "patient",
	"session":        "study",
	"sessions":       "studies",
	"max-sessions":   "max-studies",
	"naming-subject": "naming-patient",
	"naming-session": "naming-study",
	"naming-scan":    "naming-series",
}

// renamedLevels maps a --level value's earlier word to its word now.
var renamedLevels = map[string]string{"subject": "patient", "session": "study", "scan": "series"}

// renamedFlagName is the normalization every command's flags are read
// through: an earlier name becomes the flag's name now.
func renamedFlagName(_ *pflag.FlagSet, name string) pflag.NormalizedName {
	if now, ok := renamedFlags[name]; ok {
		return pflag.NormalizedName(now)
	}
	return pflag.NormalizedName(name)
}

// Some flags were renamed on one command only, so that each name keeps one
// meaning across the tree: --to names where data goes (a tenant, a patient),
// --out a file or directory written here, --since and --until a time,
// --from-seq and --to-seq a position in the audit log, --label a new label,
// and a filter by a quarantine's own reason --quarantine-reason, as on
// release and reject, since --reason is the justification a change
// records. The earlier name of such a flag is read through the command's
// own table, so a script keeps working while the help shows only the name
// now.

// renameFlags records, for cmd's own flags, earlier names that are read as
// the names they became, given as pairs: earlier, now.
func (a *app) renameFlags(cmd *cobra.Command, pairs ...string) {
	if a.flagRenames == nil {
		a.flagRenames = map[*pflag.FlagSet]map[string]string{}
	}
	m := a.flagRenames[cmd.Flags()]
	if m == nil {
		m = map[string]string{}
		a.flagRenames[cmd.Flags()] = m
	}
	for i := 0; i+1 < len(pairs); i += 2 {
		m[pairs[i]] = pairs[i+1]
	}
}

// flagName is the normalization the root sets on every command: a name a
// command renamed on its own is read first, then a name every command
// renamed.
func (a *app) flagName(fs *pflag.FlagSet, name string) pflag.NormalizedName {
	if now, ok := a.flagRenames[fs][name]; ok {
		return pflag.NormalizedName(now)
	}
	return renamedFlagName(fs, name)
}

// movedVerbs are the commands that were verbs of their own at the top of
// the tree and are now verbs of the noun they act on, so that every command
// reads nopacs <noun> <verb>: repair, recall and switch of a replica, query
// and retrieve of a node, link of a series, watch of a tenant, export of a
// search and download of a dataset. Each earlier name stays as a hidden
// copy, so a script keeps working; nothing new is written with it. version,
// health and whoami stay at the top: they ask about this program and its
// connection, not about a thing of the archive.
func (a *app) movedVerbs() []*cobra.Command {
	cmds := []*cobra.Command{
		a.newRepair(), a.newRecall(), a.newSwitch(), a.newQuery(), a.newRetrieve(),
		a.newLink(), a.newWatch(), a.newExport(), a.newDownload(),
	}
	for _, c := range cmds {
		c.Hidden = true
	}
	return cmds
}

// renamedLevel returns a --level value with an earlier word replaced by its
// word now; any other value is returned as given.
func renamedLevel(v string) string {
	if now, ok := renamedLevels[v]; ok {
		return now
	}
	return v
}

// hiddenAs returns cmd under its earlier name, hidden from the help and from
// every list of commands.
func hiddenAs(cmd *cobra.Command, earlier string) *cobra.Command {
	cmd.Use = earlier + strings.TrimPrefix(cmd.Use, cmd.Name())
	cmd.Hidden = true
	return cmd
}
