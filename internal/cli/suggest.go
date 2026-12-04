// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// suggestDistance is how many edits away a name may be and still be offered
// for a typed one: two catches a dropped, doubled or swapped letter without
// offering unrelated words.
const suggestDistance = 2

// editDistance is the Levenshtein distance of two names, counting a swap of
// two neighbors as one edit (the commonest typing slip).
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	d := make([][]int, len(ra)+1)
	for i := range d {
		d[i] = make([]int, len(rb)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(ra); i++ {
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(ra)][len(rb)]
}

// closest returns the candidates within suggestDistance of typed (or that
// start with it), nearest first, at most three.
func closest(typed string, candidates []string) []string {
	typed = strings.ToLower(typed)
	type scored struct {
		name string
		d    int
	}
	var found []scored
	for _, c := range candidates {
		d := editDistance(typed, strings.ToLower(c))
		if d <= suggestDistance || strings.HasPrefix(strings.ToLower(c), typed) && typed != "" {
			found = append(found, scored{c, d})
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].d < found[j].d })
	out := make([]string, 0, 3)
	for _, f := range found {
		if len(out) == 3 {
			break
		}
		out = append(out, f.name)
	}
	return out
}

// didYouMean words the suggestions as a clause to end a message with, or "".
func didYouMean(prefix string, names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return fmt.Sprintf("; did you mean %s%s?", prefix, names[0])
	}
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = prefix + n
	}
	return "; did you mean " + strings.Join(quoted[:len(quoted)-1], ", ") + " or " + quoted[len(quoted)-1] + "?"
}

// commandNames are the names a person may type for a command's own verbs: the
// visible ones and their aliases.
func commandNames(cmd *cobra.Command) []string {
	var names []string
	for _, c := range cmd.Commands() {
		if !c.IsAvailableCommand() {
			continue
		}
		names = append(names, c.Name())
		names = append(names, c.Aliases...)
	}
	return names
}

// suggestCommand is the clause that follows an unknown command's message.
func suggestCommand(cmd *cobra.Command, typed string) string {
	return didYouMean("", closest(typed, commandNames(cmd)))
}

var unknownFlagMessage = regexp.MustCompile(`^unknown flag: --([A-Za-z0-9-]+)$`)

// suggestFlag is the clause that follows cobra's "unknown flag" message: the
// command's own flags (and the global ones) nearest to the one typed.
func suggestFlag(cmd *cobra.Command, msg string) string {
	m := unknownFlagMessage.FindStringSubmatch(msg)
	if m == nil || cmd == nil {
		return ""
	}
	var names []string
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		if !f.Hidden {
			names = append(names, f.Name)
		}
	})
	return didYouMean("--", closest(m[1], names))
}
