// SPDX-License-Identifier: Apache-2.0

// Package pullwindow reads and writes a node's pull windows as a person
// types them, "mon-fri 19:00-06:00", the same on the command line and in the
// program.
package pullwindow

import (
	"slices"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// days are the words of the days of the week, from Monday on; a day's place
// is one less than its number in the contract.
var days = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// everyDay is the word for all of them.
const everyDay = "daily"

// Form says how a window is written, for a flag's or a field's help.
const Form = "DAYS START-END, such as \"mon-fri 19:00-06:00\", \"sat,sun 00:00-24:00\" or \"daily 22:00-05:00\""

// Parse reads one window. The days are names of three letters, joined by
// commas or, for a run of them, a hyphen, or "daily"; a run may pass the end
// of the week (fri-mon). The times are the server's to check.
func Parse(text string) (*v1.PullWindow, error) {
	bad := func() (*v1.PullWindow, error) {
		return nil, fault.New(fault.Invalid, "a pull window is written "+Form)
	}
	words := strings.Fields(strings.ToLower(text))
	if len(words) != 2 {
		return bad()
	}
	start, end, ok := strings.Cut(words[1], "-")
	if !ok || start == "" || end == "" {
		return bad()
	}
	on := make([]bool, len(days))
	for part := range strings.SplitSeq(words[0], ",") {
		first, last, run := strings.Cut(part, "-")
		if part == everyDay {
			first, last, run = days[0], days[len(days)-1], true
		}
		if !run {
			last = first
		}
		i, j := slices.Index(days, first), slices.Index(days, last)
		if i < 0 || j < 0 {
			return bad()
		}
		for on[i] = true; i != j; on[i] = true {
			i = (i + 1) % len(days)
		}
	}
	w := &v1.PullWindow{Start: start, End: end}
	for i, set := range on {
		if set {
			w.Days = append(w.Days, v1.Weekday(i+1)) // #nosec G115 -- a day of the week, 1 to 7
		}
	}
	return w, nil
}

// ParseList reads windows separated by semicolons; an empty text is none.
func ParseList(text string) ([]*v1.PullWindow, error) {
	var out []*v1.PullWindow
	for part := range strings.SplitSeq(text, ";") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		w, err := Parse(part)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, nil
}

// Text writes a window as Parse reads it, three days or more in a row as a
// run.
func Text(w *v1.PullWindow) string {
	var names []string
	at := make([]int, 0, len(days))
	for _, d := range w.GetDays() {
		if d >= v1.Weekday_WEEKDAY_MONDAY && d <= v1.Weekday_WEEKDAY_SUNDAY {
			at = append(at, int(d)-1)
		}
	}
	slices.Sort(at)
	at = slices.Compact(at)
	if len(at) == len(days) {
		names, at = []string{everyDay}, nil
	}
	for i := 0; i < len(at); {
		j := i
		for j+1 < len(at) && at[j+1] == at[j]+1 {
			j++
		}
		if j-i >= 2 {
			names = append(names, days[at[i]]+"-"+days[at[j]])
		} else {
			for _, d := range at[i : j+1] {
				names = append(names, days[d])
			}
		}
		i = j + 1
	}
	return strings.Join(names, ",") + " " + w.GetStart() + "-" + w.GetEnd()
}

// ListText writes windows as ParseList reads them, "" for none.
func ListText(windows []*v1.PullWindow) string {
	out := make([]string, len(windows))
	for i, w := range windows {
		out[i] = Text(w)
	}
	return strings.Join(out, "; ")
}

// Describe says when studies are pulled from a node, in words: its windows
// and the zone they are read in, or that it has none.
func Describe(n *v1.Node) string {
	if len(n.GetPullWindows()) == 0 {
		return "at any time"
	}
	zone := n.GetPullTimeZone()
	if zone == "" {
		zone = "the server's own time zone"
	}
	return ListText(n.GetPullWindows()) + " (" + zone + ")"
}
