package tui

import (
	"slices"
	"strings"
)

// basket holds the catalog rows a person marked, one tenant's at a time, for a
// batch delete to take as its targets. It is only ever used from the program's
// one update loop.
type basket struct {
	tenant string
	refs   []string
}

// toggle marks a reference (subject, subject/session or subject/session/scan)
// of a tenant, or unmarks it when it is marked, and says whether it is marked
// now. Marking under another tenant starts the basket afresh: a batch names
// one tenant's targets.
func (b *basket) toggle(tenant, ref string) bool {
	if b.tenant != tenant {
		b.tenant, b.refs = tenant, nil
	}
	if i := slices.Index(b.refs, ref); i >= 0 {
		b.refs = slices.Delete(b.refs, i, i+1)
		return false
	}
	b.refs = append(b.refs, ref)
	return true
}

// marked is the references marked for a tenant, in the order they were marked.
func (b *basket) marked(tenant string) []string {
	if b.tenant != tenant {
		return nil
	}
	return slices.Clone(b.refs)
}

// clear forgets the marks.
func (b *basket) clear() { b.tenant, b.refs = "", nil }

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
	return formField{label: lblMarkedToo, choices: []string{"no", "yes: " + plural(others, "marked row") + " more, " + each}}
}

// markedWanted says the person chose to take the marked rows along.
func markedWanted(f formScreen) bool {
	return strings.HasPrefix(f.valueOf(lblMarkedToo), "yes")
}
