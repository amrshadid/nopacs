// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// flagSectionKey is the pflag annotation that names the section a flag is
// listed under in its command's help.
const flagSectionKey = "nopacs_section"

// flagSectionsKey is the command annotation that holds the section titles in
// the order they print.
const flagSectionsKey = "nopacs_sections"

// flagSectionsUsageTemplate is cobra's default usage template with the local
// flags printed by section. A command that sets no section prints its flags
// exactly as before, because only the commands that call sectionFlags use it.
const flagSectionsUsageTemplate = `Usage:{{if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]{{end}}{{if gt (len .Aliases) 0}}

Aliases:
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

Examples:
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}{{$cmds := .Commands}}{{if eq (len .Groups) 0}}

Available Commands:{{range $cmds}}{{if (or .IsAvailableCommand (eq .Name "help"))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{else}}{{range $group := .Groups}}

{{.Title}}{{range $cmds}}{{if (and (eq .GroupID $group.ID) (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{if not .AllChildCommandsHaveGroup}}

Additional Commands:{{range $cmds}}{{if (and (eq .GroupID "") (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

{{sectionedFlagUsages . | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}

Global Flags:
{{.InheritedFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasHelpSubCommands}}

Additional help topics:{{range .Commands}}{{if .IsAdditionalHelpTopicCommand}}
  {{rpad .CommandPath .CommandPathPadding}} {{.Short}}{{end}}{{end}}{{end}}{{if .HasAvailableSubCommands}}

Use "{{.CommandPath}} [command] --help" for more information about a command.{{end}}
`

func init() {
	cobra.AddTemplateFunc("sectionedFlagUsages", sectionedFlagUsages)
}

// flagSection names the flags of one section: a name ending in "*" matches
// every flag that begins with the text before it.
type flagSection struct {
	title string
	flags []string
}

// sectionFlags groups the command's flags already registered under headings,
// in the order given, so a command with dozens of flags reads by purpose
// rather than as one alphabetical list. A flag named by no section, and one
// registered later, is listed last under "Other flags"; a name the command does
// not have is skipped, so one list serves a command's create and update forms.
func sectionFlags(cmd *cobra.Command, sections ...flagSection) {
	titles := make([]string, 0, len(sections))
	for _, s := range sections {
		titles = append(titles, s.title)
		for _, pattern := range s.flags {
			prefix, isPrefix := strings.CutSuffix(pattern, "*")
			cmd.Flags().VisitAll(func(f *pflag.Flag) {
				if f.Name == pattern || (isPrefix && strings.HasPrefix(f.Name, prefix)) {
					// SetAnnotation fails only for a flag that does not exist.
					_ = cmd.Flags().SetAnnotation(f.Name, flagSectionKey, []string{s.title})
				}
			})
		}
	}
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[flagSectionsKey] = strings.Join(titles, "\n")
	cmd.SetUsageTemplate(flagSectionsUsageTemplate)
}

// sectionedFlagUsages prints a command's local flags under their section
// headings. A section with no flag on this command is left out; the flags no
// section names print last, under "Other flags", so none is ever hidden.
func sectionedFlagUsages(cmd *cobra.Command) string {
	var titles []string
	if t := cmd.Annotations[flagSectionsKey]; t != "" {
		titles = strings.Split(t, "\n")
	}
	groups := map[string]*pflag.FlagSet{}
	other := pflag.NewFlagSet("other", pflag.ContinueOnError)
	cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
		if v := f.Annotations[flagSectionKey]; len(v) == 1 {
			if groups[v[0]] == nil {
				groups[v[0]] = pflag.NewFlagSet(v[0], pflag.ContinueOnError)
			}
			groups[v[0]].AddFlag(f)
			return
		}
		other.AddFlag(f)
	})
	var b strings.Builder
	for _, t := range titles {
		if fs := groups[t]; fs != nil {
			b.WriteString(t + ":\n" + strings.TrimRight(fs.FlagUsages(), " \n") + "\n\n")
		}
	}
	heading := "Flags:"
	if len(groups) > 0 {
		heading = "Other flags:"
	}
	b.WriteString(heading + "\n" + other.FlagUsages())
	return b.String()
}

// FlagSectionTitles returns the section titles a command lists its flags
// under, in print order; none for a command that lists them in one list. The
// generated command reference groups flags the same way the help does.
func FlagSectionTitles(cmd *cobra.Command) []string {
	if t := cmd.Annotations[flagSectionsKey]; t != "" {
		return strings.Split(t, "\n")
	}
	return nil
}

// FlagSection returns the title of the section a flag is listed under, or ""
// for a flag no section names.
func FlagSection(f *pflag.Flag) string {
	if v := f.Annotations[flagSectionKey]; len(v) == 1 {
		return v[0]
	}
	return ""
}
