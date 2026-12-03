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
