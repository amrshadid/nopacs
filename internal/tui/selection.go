// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// selEntry is one reference of a tenant's selection: a patient, a study, a
// series or an instance, written patient[/study[/series[/instance]]], marked
// to be included in what an action takes, or excluded from the branch an
// included reference above it covers. It keeps what the row it was marked on
// said about its size, so the selection screen shows counts without asking
// the server again; the rows themselves are never kept.
type selEntry struct {
	ref       string
	excluded  bool
	instances int64
	bytes     int64
	// known says instances and bytes were read from a row; a reference
	// opened by name has none until a plan counts it.
	known bool
}

// refInfo is what a catalog row says of what it stands for.
type refInfo struct {
	instances, bytes int64
	known            bool
}

// infoOf reads the counts of a catalog or search row: a patient, a study, a
// series or one instance's header. A row whose counts the server withheld
// (counts_withheld, to a key that reads only de-identified data) is not
// known: its zeros are no count, and a total over it would say less than
// the rows hold.
func infoOf(row any) refInfo {
	switch r := row.(type) {
	case *v1.Patient:
		return refInfo{r.GetInstanceCount(), r.GetSizeBytes(), !r.GetCountsWithheld()}
	case *v1.Study:
		return refInfo{r.GetInstanceCount(), r.GetSizeBytes(), !r.GetCountsWithheld()}
	case *v1.Series:
		return refInfo{r.GetInstanceCount(), r.GetSizeBytes(), !r.GetCountsWithheld()}
	case *v1.InstanceMetadata:
		return refInfo{1, r.GetSizeBytes(), true}
	}
	return refInfo{}
}

// selection holds the references a person marked in the catalog or in a
// search's results, one tenant's at a time, for the actions that take a set
// (download, send, transfer, batch delete). Marking inside an included branch
// excludes what is marked from it. It holds references, never rows, so a
// selection of thousands of patients costs what their names cost. It is only
// ever used from the program's one update loop.
type selection struct {
	tenant  string
	entries []selEntry
}

// markResult says what marking a reference did.
type markResult int

// The outcomes of marking a reference.
const (
	// markedNow: the reference joined the selection.
	markedNow markResult = iota
	// unmarkedNow: the reference was in the selection and left it.
	unmarkedNow
	// excludedNow: the reference is inside an included one, so marking it
	// leaves it out of that branch.
	excludedNow
	// includedAgain: the reference was excluded and is taken again.
	includedAgain
	// blocked: the reference is inside an excluded one: the exclusion wins
	// over any inclusion, so it must be included again first.
	blocked
)

// within says whether ref is the same reference as above or lies under it.
func within(ref, above string) bool {
	return ref == above || strings.HasPrefix(ref, above+"/")
}

// mark applies a mark on ref of a tenant and says what happened; for blocked
// it also names the excluded reference that stands in the way. Marking under
// another tenant starts the selection afresh: an action names one tenant's
// data.
func (s *selection) mark(tenant, ref string, info refInfo) (markResult, string) {
	if s.tenant != tenant {
		s.tenant, s.entries = tenant, nil
	}
	if i := slices.IndexFunc(s.entries, func(e selEntry) bool { return e.ref == ref }); i >= 0 {
		was := s.entries[i]
		s.entries = slices.Delete(s.entries, i, i+1)
		s.prune()
		if was.excluded {
			return includedAgain, ""
		}
		return unmarkedNow, ""
	}
	for _, e := range s.entries {
		if e.excluded && within(ref, e.ref) {
			return blocked, e.ref
		}
	}
	e := selEntry{ref: ref, instances: info.instances, bytes: info.bytes, known: info.known}
	for _, above := range s.entries {
		if !above.excluded && within(ref, above.ref) {
			e.excluded = true
			s.entries = append(s.entries, e)
			return excludedNow, above.ref
		}
	}
	s.entries = append(s.entries, e)
	return markedNow, ""
}

// prune drops the exclusions no included reference covers any more.
func (s *selection) prune() {
	s.entries = slices.DeleteFunc(s.entries, func(e selEntry) bool {
		if !e.excluded {
			return false
		}
		return !slices.ContainsFunc(s.entries, func(o selEntry) bool { return !o.excluded && within(e.ref, o.ref) })
	})
}

// marked is the references included for a tenant, in the order they were
// marked.
func (s *selection) marked(tenant string) []string {
	return s.refs(tenant, false)
}

// excluded is the references excluded for a tenant.
func (s *selection) excludedRefs(tenant string) []string {
	return s.refs(tenant, true)
}

// refs is the included or the excluded references of a tenant.
func (s *selection) refs(tenant string, excluded bool) []string {
	if s.tenant != tenant {
		return nil
	}
	var out []string
	for _, e := range s.entries {
		if e.excluded == excluded {
			out = append(out, e.ref)
		}
	}
	return out
}

// unmark removes included references from a tenant's selection; one not
// included is passed over.
func (s *selection) unmark(tenant string, refs ...string) {
	if s.tenant != tenant {
		return
	}
	s.entries = slices.DeleteFunc(s.entries, func(e selEntry) bool { return !e.excluded && slices.Contains(refs, e.ref) })
	s.prune()
}

// drop removes one reference, included or excluded, from a tenant's
// selection: an included one leaves, an excluded one is taken again.
func (s *selection) drop(tenant, ref string) {
	if s.tenant != tenant {
		return
	}
	s.entries = slices.DeleteFunc(s.entries, func(e selEntry) bool { return e.ref == ref })
	s.prune()
}

// clear forgets the marks.
func (s *selection) clear() { s.tenant, s.entries = "", nil }

// count is how many references are included and how many are excluded for a
// tenant.
func (s *selection) count(tenant string) (included, excluded int) {
	return len(s.marked(tenant)), len(s.excludedRefs(tenant))
}

// stateOf says how a reference stands in a tenant's selection: "selected"
// (marked itself), "inside" (under a marked one), "excluded" (it or what is
// above it), "holds" (something under it is marked), or "" for none.
func (s *selection) stateOf(tenant, ref string) string {
	if s.tenant != tenant {
		return ""
	}
	for _, e := range s.entries {
		if e.excluded && within(ref, e.ref) {
			return "excluded"
		}
	}
	inside, holds := false, false
	for _, e := range s.entries {
		switch {
		case e.excluded:
		case e.ref == ref:
			return "selected"
		case within(ref, e.ref):
			inside = true
		case within(e.ref, ref):
			holds = true
		}
	}
	switch {
	case inside:
		return "inside"
	case holds:
		return "holds"
	}
	return ""
}

// markText is the sign a list draws before a row's first cell for its state.
func markText(state string) string {
	switch state {
	case "selected":
		return "[x]"
	case "inside":
		return "(x)"
	case "excluded":
		return "[-]"
	case "holds":
		return "[~]"
	}
	return ""
}

// markOf is the sign for a row of a catalog list, from the references it
// stands for.
func markOf(tenant string, ref func(any) []string) func(c *ctx, r row) string {
	return func(c *ctx, r row) string {
		parts := ref(r.ref)
		if len(parts) == 0 {
			return ""
		}
		return markText(c.marked.stateOf(tenant, strings.Join(parts, "/")))
	}
}

// refsOf is the labels of each reference of a tenant's selection: what a
// download is given, and the exclusions it takes out.
func (s *selection) refsOf(tenant string) (refs, excludes [][]string) {
	for _, r := range s.marked(tenant) {
		refs = append(refs, strings.Split(r, "/"))
	}
	for _, r := range s.excludedRefs(tenant) {
		excludes = append(excludes, strings.Split(r, "/"))
	}
	return refs, excludes
}

// refsFileText writes the selection as the list "dataset download
// --refs-file" reads: one reference a line, and "!" before one that is
// excluded.
func (s *selection) refsFileText(tenant string) string {
	var b strings.Builder
	for _, e := range s.entries {
		if s.tenant != tenant {
			break
		}
		if e.excluded {
			b.WriteString("!")
		}
		b.WriteString(e.ref + "\n")
	}
	return b.String()
}

// withoutInstances says whether no reference of the selection names one
// instance: a send and a transfer take patients, studies and series.
func (s *selection) withoutInstances(tenant string) bool {
	return !slices.ContainsFunc(s.marked(tenant), func(r string) bool { return strings.Count(r, "/") >= 3 })
}

// lblMarkedToo is the label of the choice that takes the rows marked in the
// catalog along with the one a key was pressed on.
const lblMarkedToo = "Marked too"

// othersMarked is how many rows are marked for a tenant besides target.
func othersMarked(c *ctx, tenant, target string) int {
	n := 0
	for _, m := range c.marked.marked(tenant) {
		if m != target {
			n++
		}
	}
	return n
}

// markedChoice is the choice of a form that takes the marked rows along: no,
// or yes with how many more there are and what is done with each.
func markedChoice(others int, each string) formField {
	return formField{label: lblMarkedToo, hint: plural(others, "marked row") + " more: choose yes to take them along (" + each + ")",
		choices: []string{"no", "yes: " + plural(others, "marked row") + " more, " + each}}
}

// markedWanted says the person chose to take the marked rows along.
func markedWanted(f formScreen) bool {
	return strings.HasPrefix(f.valueOf(lblMarkedToo), "yes")
}

// sizeSummary words a count of instances and their bytes.
func sizeSummary(instances, bytes int64) string {
	return plural(int(instances), "instance") + ", " + output.Human(bytes)
}

// selTotals is what a selection holds, counted once: the instances and bytes
// of the references that lie under no other included one, less those of the
// parts left out of them, and how many of each were marked on a row that gave
// no counts.
type selTotals struct {
	instances, bytes int64
	// unknown are included references with no counts; leftUnknown are the
	// parts left out with none.
	unknown, leftUnknown int
}

// totals counts a tenant's selection as a union: a series marked and then
// its study is the study's files once, not twice, and a part left out is
// taken off once even when marks lie inside it.
func (s *selection) totals(tenant string) selTotals {
	var t selTotals
	if s.tenant != tenant {
		return t
	}
	top := func(e selEntry) bool {
		return !slices.ContainsFunc(s.entries, func(o selEntry) bool {
			return o.excluded == e.excluded && o.ref != e.ref && within(e.ref, o.ref)
		})
	}
	for _, e := range s.entries {
		if !top(e) {
			continue
		}
		sign := int64(1)
		if e.excluded {
			sign = -1
		}
		switch {
		case !e.known && e.excluded:
			t.leftUnknown++
		case !e.known:
			t.unknown++
		default:
			t.instances += sign * e.instances
			t.bytes += sign * e.bytes
		}
	}
	return t
}
