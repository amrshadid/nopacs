// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file draws the screens of keeping data for as long as it must be kept
// as panels: a hold, a retention rule and a tenant's retention state.

// holdPanels are the panels of a hold: what it covers and why, who placed and
// released it, and on how many storages its record is written, as a bar.
func holdPanels(c *ctx, h *v1.Hold) []panelSpec {
	done, owed := h.GetStorages(), h.GetStoragesPending()
	record := func(inner int) []string {
		total := int64(len(done) + len(owed))
		if total == 0 {
			return nil
		}
		return measureRows(c, []meter{{"Written", percentBar(int64(len(done)), total, barCells),
			num(int64(len(done))) + " of " + num(total) + " storages hold its record", toneNone}},
			[]pair{{"On", strings.Join(done, ", ")}, {"Owed to", strings.Join(owed, ", ")}}, inner)
	}
	panels := []panelSpec{
		rowsPanel(c, "Hold", []pair{{"Covers", output.HoldTarget(h.GetTarget())}, {"State", output.HoldState(h.GetState())}, {"Reason", h.GetReason()}}),
		rowsPanel(c, "Placed", []pair{{"By", keyWords(h.GetPlacedByKeyId())}, {"When", whenText(c, h.GetPlaceTime())}}),
	}
	if h.GetState() == v1.HoldState_HOLD_STATE_RELEASED {
		panels = append(panels, rowsPanel(c, "Released", []pair{{"By", keyWords(h.GetReleasedByKeyId())}, {"When", whenText(c, h.GetReleaseTime())},
			{"Why", h.GetReleaseReason()}}))
	}
	return append(panels, rowsPanel(c, "Record on the storages", nil, record))
}

// periodWords words a retention period, "none" when the rule sets none.
func periodWords(p *v1.RetentionPeriod) string {
	return orWords(output.RetentionPeriod(p), "none")
}

// rulePanels are the panels of a retention rule: what it matches and does, its
// periods, and how many studies it makes due now.
func rulePanels(c *ctx, r *v1.RetentionRule) []panelSpec {
	held := ""
	if r.GetNoticeUntil() != nil {
		held = "a change that makes data due sooner waits until " + whenText(c, r.GetNoticeUntil())
	}
	return []panelSpec{
		rowsPanel(c, "Rule", []pair{{"Matches", output.RetentionSelector(r.GetSelector())}, {"Action", output.RetentionAction(r.GetAction())}}),
		rowsPanel(c, "Periods", []pair{{"Keep at least", periodWords(r.GetKeepAtLeast())}, {"Due after", periodWords(r.GetDisposeAfter())},
			{"Held back", held}}),
		rowsPanel(c, "Now", append([]pair{{"Due now", output.Count(r.GetStudiesDue(), r.GetCountsWithheld()) + " studies"}}, madePairs(c, r.GetCreateTime(), r.GetUpdateTime())...)),
	}
}

// retentionPanels are the panels of a tenant's retention state: its clock,
// what is due as bars by what happens to it, and the holds.
func retentionPanels(c *ctx, rs *v1.RetentionStatus) []panelSpec {
	state := "running: studies become due as their rules say"
	if rs.GetPaused() {
		state = "paused: " + rs.GetPauseReason() + "; nothing becomes due until an admin confirms the time (choose confirm clock)"
	}
	due := func(inner int) []string {
		if rs.GetCountsWithheld() {
			return hangLines("", output.CountsWithheld, inner)
		}
		if rs.GetStudiesDue() == 0 {
			return dotted(c, toneGood, "no study is due", inner)
		}
		// How the studies due divide: those a person reviews, those a hold
		// keeps, and the rest, each a bar with its count.
		rest := max(rs.GetStudiesDue()-rs.GetStudiesDueReview()-rs.GetStudiesDueHeld(), 0)
		lines := []string{c.st.bold(num(rs.GetStudiesDue()) + " studies due")}
		return append(lines, barRows([]barItem{{"to dispose", rest}, {"for review", rs.GetStudiesDueReview()}, {"held", rs.GetStudiesDueHeld()}}, barCells)...)
	}
	// The next pass is when a delete rule's due studies are queued; without
	// one a person cannot tell when that happens.
	next := "at the next hourly check"
	switch {
	case rs.GetNextPassTime() != nil:
		// The pass runs at the first hourly check at or after this time.
		next = whenText(c, rs.GetNextPassTime())
	case rs.GetPaused():
		next = "none while paused"
	}
	return []panelSpec{
		rowsPanel(c, "Clock", []pair{{"State", state}, {"Clock step", durationWords(rs.GetClockStep())},
			{"Next due", nextDueWords(c, rs)}, {"Last pass", orWords(whenText(c, rs.GetLastPassTime()), "not yet")},
			{"Next pass", next}}),
		rowsPanel(c, "Due", []pair{{"Rules", num(rs.GetRules())}}, due),
		rowsPanel(c, "Holds", []pair{{"Active", num(rs.GetActiveHolds())}, {"Records owed", num(rs.GetHoldRecordsOwed())}}),
	}
}

// nextDueWords is when the next study becomes due, or that it is withheld.
func nextDueWords(c *ctx, rs *v1.RetentionStatus) string {
	if rs.GetCountsWithheld() {
		return output.Withheld
	}
	return whenText(c, rs.GetNextDueTime())
}
