package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
)

// This file is what a form that makes one thing per target (send jobs,
// holds, transfers) shows when the server refused a target after others were
// done. The form is not left armed with every target: submitting it again
// would make the done ones a second time (a second send, hold or transfer of
// the same data). The form is closed, a screen lists what was done and what
// was not, and the done targets are unmarked, so the marked rows are the
// ones still to do.

// partialMsg is the answer of a batch the server stopped part way: what each
// done target became, the target it refused and why, and the targets after
// it, never tried.
type partialMsg struct {
	// tenant is whose rows the targets are.
	tenant string
	// what is the batch in words, such as "send jobs to pacs1".
	what string
	// done are the targets done, in order, each with what it made (a job's
	// or a hold's id).
	done []pair
	// doneRefs are the done targets as marked, uncleaned.
	doneRefs []string
	// refused is the target refused and reason the server's words.
	refused, reason string
	// untried are the targets after the refused one.
	untried []string
}

// partialOf builds the answer of a batch stopped at targets[at], after the
// targets before it made made[i].
func partialOf(tenant, what string, targets []string, made []string, at int, reason string) partialMsg {
	m := partialMsg{tenant: tenant, what: what, refused: targets[at], reason: reason, untried: slices.Clone(targets[at+1:]), doneRefs: slices.Clone(targets[:at])}
	for i, id := range made {
		m.done = append(m.done, pair{clean(targets[i]), clean(id)})
	}
	return m
}

// partialResult closes a form whose batch stopped part way and opens the
// screen of what was done: the screens the form would have gone back over
// are left too, so no preview or form of the batch stays to be confirmed
// again. The done targets are unmarked on the tenant.
func partialResult(c *ctx, f formScreen, m partialMsg) tea.Cmd {
	c.marked.unmark(m.tenant, m.doneRefs...)
	return backThen(max(f.pop, 1), "stopped part way: "+plural(len(m.done), "target")+" done, the rest not", push(newPartialScreen(c, m), nil))
}

// newPartialScreen is the screen of a batch stopped part way.
func newPartialScreen(c *ctx, m partialMsg) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Stopped part way: " + m.what, ref: m}
	d.crumbText = "stopped part way"
	d.panels = func(c *ctx, ref any) []panelSpec {
		m, _ := ref.(partialMsg)
		notDone := []pair{{clean(m.refused), "refused: " + m.reason}}
		for _, t := range m.untried {
			notDone = append(notDone, pair{clean(t), "not tried: the batch stops at the first refusal"})
		}
		done := rowsPanel(c, "Done", m.done)
		done.wide = true
		left := rowsPanel(c, "Not done", notDone)
		left.wide = true
		return []panelSpec{
			rowsPanel(c, "Batch", []pair{
				{"Outcome", "partial: " + plural(len(m.done), "target") + " done, " + plural(len(notDone), "target") + " not"},
				{"Marks", "the done targets are unmarked; the others stay marked, so the same key on the catalog does only what is left once the refusal is dealt with"},
			}),
			done, left,
		}
	}
	return d
}

// unmark removes references from a tenant's marks; one not marked is
// passed over.
func (b *basket) unmark(tenant string, refs ...string) {
	if b.tenant != tenant {
		return
	}
	b.refs = slices.DeleteFunc(b.refs, func(r string) bool { return slices.Contains(refs, r) })
}
