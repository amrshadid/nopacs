package tui

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file draws the screens of keeping data whole and for as long as it
// must be kept as panels: a correction, a scrub finding, a hold, a retention
// rule, a tenant's retention state and a replica.

// correctionPanels are the panels of a correction: what it changes, why and
// when, what it touched, and what each storage did with the bytes, never
// worded more strongly than the storages said. more are rows a screen adds
// to what it changes.
func correctionPanels(c *ctx, cr *v1.Correction, more ...pair) []panelSpec {
	n := cr.GetCounts()
	rewrite := ""
	if cr.GetIdentityRewriteRefused() != "" {
		rewrite = "refused: " + cr.GetIdentityRewriteRefused() + "; the move stands and the moved instances keep the identity they have"
	}
	what := append([]pair{
		{"Kind", correctionWord(cr.GetKind().String(), correctionKindPrefix)},
		{"State", correctionWord(cr.GetState().String(), correctionStatePrefix)},
		{"Target", targetWord(cr.GetTarget())}, {"New label", cr.GetToLabel()}, {"From file", cr.GetQuarantinedFile()},
		{"Why", cr.GetStateReason()}, {"Identity rewrite", rewrite},
	}, more...)
	retention := ""
	if cr.GetOrigin() == v1.CorrectionOrigin_CORRECTION_ORIGIN_RETENTION {
		retention = "made by rule " + cr.GetRetentionRule()
	}
	overridden := ""
	if cr.GetOverrideRetention() {
		overridden = cr.GetOverrideReason()
	}
	when := append([]pair{{"Reason", cr.GetReason()}, {"Made by", keyWords(cr.GetCreatedByKeyId())}},
		pair{"Made", whenText(c, cr.GetCreateTime())}, pair{"Committed", whenText(c, cr.GetCommitTime())},
		pair{"Purge after", whenText(c, cr.GetPurgeTime())}, pair{"Ended", whenText(c, cr.GetEndTime())},
		pair{"Undo reason", cr.GetUndoReason()}, pair{"Retention", retention}, pair{"Rule lifted", overridden}, pair{"Job", cr.GetJob()})
	touched := []pair{
		{"Instances", countAndBytes(n.GetInstances(), n.GetBytes())},
		{"Removed", num(n.GetObjectsRemoved()) + " objects, " + output.Human(n.GetBytesRemoved())},
	}
	var stores []pair
	for _, d := range cr.GetDispositions() {
		label := "On " + d.GetStorage()
		if d.GetReplicaOf() != "" {
			label += " (replica of " + d.GetReplicaOf() + ")"
		}
		stores = append(stores, pair{label, output.PurgeClaim(d)})
	}
	if len(cr.GetCopiesAbandoned()) > 0 {
		stores = append(stores, pair{"Abandoned", strings.Join(cr.GetCopiesAbandoned(), ", ") +
			": detached before the purge reached them; their objects are unknown and may still hold the bytes"})
	}
	return []panelSpec{
		rowsPanel(c, "What it changes", what),
		rowsPanel(c, "Why and when", when),
		rowsPanel(c, "What it touched", touched),
		rowsPanel(c, "Storages", stores),
	}
}

// findingPanels are the panels of a scrub finding: what was found and where,
// when and by which job, and what the catalog expected beside what was read.
func findingPanels(c *ctx, f *v1.ScrubFinding) []panelSpec {
	size := func(n *int64) string {
		if n == nil {
			return ""
		}
		return output.Human(*n)
	}
	revision := ""
	if r := f.GetRevision(); r > 0 {
		revision = itoa(int64(r))
	}
	sums := rowsPanel(c, "Checksums", []pair{{"Expected", f.GetExpectedSha256()}, {"Found", f.GetFoundSha256()}, {"Object", f.GetKey()}})
	sums.wide = true
	return []panelSpec{
		rowsPanel(c, "Finding", []pair{{"Kind", output.FindingKind(f.GetKind())}, {"Storage", f.GetStorage()}, {"Replica of", f.GetReplicaOf()},
			{"Scan", f.GetSubjectLabel() + "/" + f.GetSessionLabel() + "/" + f.GetScanLabel()}, {"Instance", f.GetInstanceId()}, {"Revision", revision}}),
		rowsPanel(c, "When", []pair{{"Found", whenText(c, f.GetFindTime())}, {"By job", f.GetJob()}, {"Cleared", orWords(whenText(c, f.GetClearTime()), "not yet: it still holds")},
			{"Cleared by", f.GetClearJob()}, {"Repair job", f.GetRepairJob()}}),
		rowsPanel(c, "Size", []pair{{"Expected", size(f.ExpectedSize)}, {"Found", size(f.FoundSize)}}),
		sums,
	}
}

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
// periods, and how many sessions it makes due now.
func rulePanels(c *ctx, r *v1.RetentionRule) []panelSpec {
	held := ""
	if r.GetNoticeUntil() != nil {
		held = "a change that makes data due sooner waits until " + whenText(c, r.GetNoticeUntil())
	}
	return []panelSpec{
		rowsPanel(c, "Rule", []pair{{"Matches", output.RetentionSelector(r.GetSelector())}, {"Action", output.RetentionAction(r.GetAction())}}),
		rowsPanel(c, "Periods", []pair{{"Keep at least", periodWords(r.GetKeepAtLeast())}, {"Due after", periodWords(r.GetDisposeAfter())},
			{"Held back", held}}),
		rowsPanel(c, "Now", append([]pair{{"Due now", num(r.GetSessionsDue()) + " session(s)"}}, madePairs(c, r.GetCreateTime(), r.GetUpdateTime())...)),
	}
}

// retentionPanels are the panels of a tenant's retention state: its clock,
// what is due as bars by what happens to it, and the holds.
func retentionPanels(c *ctx, rs *v1.RetentionStatus) []panelSpec {
	state := "running: sessions become due as their rules say"
	if rs.GetPaused() {
		state = "paused: " + rs.GetPauseReason() + "; nothing becomes due until an admin confirms the time (c)"
	}
	due := func(inner int) []string {
		if rs.GetSessionsDue() == 0 {
			return dotted(c, toneGood, "no session is due", inner)
		}
		// How the sessions due divide: those a person reviews, those a hold
		// keeps, and the rest, each a bar with its count.
		rest := max(rs.GetSessionsDue()-rs.GetSessionsDueReview()-rs.GetSessionsDueHeld(), 0)
		lines := []string{c.st.bold(num(rs.GetSessionsDue()) + " session(s) due")}
		return append(lines, barRows([]barItem{{"to dispose", rest}, {"for review", rs.GetSessionsDueReview()}, {"held", rs.GetSessionsDueHeld()}}, barCells)...)
	}
	// The next pass is when a delete rule's due sessions are queued; without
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
			{"Next due", whenText(c, rs.GetNextDueTime())}, {"Last pass", orWords(whenText(c, rs.GetLastPassTime()), "not yet")},
			{"Next pass", next}}),
		rowsPanel(c, "Due", []pair{{"Rules", num(rs.GetRules())}}, due),
		rowsPanel(c, "Holds", []pair{{"Active", num(rs.GetActiveHolds())}, {"Records owed", num(rs.GetHoldRecordsOwed())}}),
	}
}

// replicaPanels are the panels of a replica: what it copies, how far it is in
// step as a bar, and what risks it carries.
var replicaPanels = splitBy("Copy", replicaPairs, cut{at: "In step", title: "In step"}, cut{at: "Shares a bucket", title: "Risk"})
