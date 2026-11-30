package tui

import (
	"sort"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file draws the screens of where data arrives and rests as panels: a
// storage (where it is, its space, how it is cared for), a reception (its files
// as a bar, its step, its timing, where it came from) and a quarantined file
// (why it is held, what it is, and the two decisions).

// storagePanels are the panels of a storage. Its use comes from the tenant's
// status and is nil when that could not be read.
func storagePanels(c *ctx, sr storageRef) []panelSpec {
	st, use := sr.storage, sr.use
	capacity := "no limit: it may fill its disk or bucket"
	if st.GetCapacityBytes() > 0 {
		capacity = output.Human(st.GetCapacityBytes())
	}
	space := func(inner int) []string {
		if use == nil {
			return append(dotted(c, toneNone, "use not known: the tenant's status could not be read", inner),
				labeledLines(c, []pair{{"Capacity", capacity}}, inner)...)
		}
		bar := ""
		if total := spaceTotal(use); total > 0 {
			bar = percentBar(use.GetUsedBytes(), total, barCells)
		}
		t := toneNone
		if use.GetNearlyFull() {
			t = toneWarn
		}
		return measureRows(c, []meter{{"Used", bar, spaceWords(use), t}}, []pair{{"Capacity", capacity}}, inner)
	}
	care := madePairs(c, st.GetCreateTime(), st.GetUpdateTime())
	var meters []meter
	if use != nil {
		care = append([]pair{{"Encrypted", output.Encryption(use.GetEncryptionAtRest(), use.GetEncryptionAlgorithm())}}, care...)
		if use.GetSwitching() {
			care = append(care, pair{"Switching", "its receivers refuse new data until the switch ends"})
		}
		if cv := use.GetCoverage(); cv != nil {
			meters = append(meters, meter{"Scrubbed", percentBar(cv.GetVerified(), cv.GetObjects(), barCells), coverageWords(cv), toneNone})
		}
	}
	return []panelSpec{
		rowsPanel(c, "Where", []pair{{"Type", output.StorageType(st)}, {"Location", output.StorageWhere(st)},
			{"Tier", output.StorageTier(st.GetTier())}, {"Replica of", st.GetReplicaOf()}}),
		rowsPanel(c, "Space", nil, space),
		rowsPanel(c, "Care", nil, func(inner int) []string { return measureRows(c, meters, care, inner) }),
	}
}

// coverageWords says how far the scrub keeps up with a storage in counts:
// the objects read whole within the scrub interval of all it holds, with those
// only checked to be present and those overdue. The bar beside it carries the
// share, so the words do not say it again.
func coverageWords(cv *v1.ScrubCoverage) string {
	v := num(cv.GetVerified()) + " of " + num(cv.GetObjects()) + " objects read whole within the interval"
	if n := cv.GetPresenceOnly(); n > 0 {
		v += ", " + num(n) + " checked by presence only"
	}
	if n := cv.GetOverdue(); n > 0 {
		v += ", " + num(n) + " overdue, the oldest unread for " + orWords(durationWords(cv.GetOldestUnverified()), "a moment")
	}
	return v
}

// receptionPanels are the panels of a reception.
func receptionPanels(c *ctx, rc *v1.Reception) []panelSpec {
	n := rc.GetCounts()
	bar := meter{"Progress", percentBar(n.GetFilesArchived(), n.GetFilesReceived(), barCells),
		num(n.GetFilesArchived()) + " of " + num(n.GetFilesReceived()) + " files archived", toneNone}
	counts := []pair{{"Received", countAndBytes(n.GetFilesReceived(), n.GetBytesReceived())}, {"Archived", countAndBytes(n.GetFilesArchived(), n.GetBytesArchived())}}
	if n.GetFilesDuplicate() > 0 {
		counts = append(counts, pair{"Duplicate", countAndBytes(n.GetFilesDuplicate(), n.GetBytesDuplicate())})
	}
	if n.GetFilesQuarantined() > 0 {
		counts = append(counts, pair{"Quarantined", countAndBytes(n.GetFilesQuarantined(), n.GetBytesQuarantined())})
	}
	if n.GetFilesReleased() > 0 {
		counts = append(counts, pair{"Released", num(n.GetFilesReleased())})
	}
	discarded := ""
	if rc.GetDiscardReason() != "" {
		discarded = rc.GetDiscardReason()
		if w := whenText(c, rc.GetDiscardTime()); w != "" {
			discarded += ", " + w
		}
	}
	timing := []pair{{"Started", whenText(c, rc.GetStartTime())}, {"Last file", whenText(c, rc.GetLastFileTime())}, {"Ended", whenText(c, rc.GetEndTime())}}
	if rc.GetStartTime() != nil {
		end, label := c.now(), "Open for"
		if rc.GetEndTime() != nil {
			end, label = rc.GetEndTime().AsTime(), "Took"
		}
		timing = append(timing, pair{label, orWords(spanWords(end.Sub(rc.GetStartTime().AsTime())), "under a second")})
	}
	callers := ""
	if len(rc.GetCallingAeTitles()) > 0 {
		callers = joinWords(rc.GetCallingAeTitles())
		if rc.GetCallingAeTitlesTruncated() {
			callers += " and more"
		}
	}
	assoc := ""
	if a := rc.GetAssociations(); a > 0 {
		assoc = num(a)
	}
	return []panelSpec{
		rowsPanel(c, "Files", nil, func(inner int) []string { return measureRows(c, []meter{bar}, counts, inner) }),
		rowsPanel(c, "Steps", []pair{{"Step", output.ReceptionStep(rc.GetStep())}, {"Since", whenText(c, rc.GetStepTime())},
			{"Failure", rc.GetFailure()}, {"Discarded", discarded}, {"Retry of", rc.GetRetryOf()}, {"Retried as", rc.GetRetryReception()}}),
		rowsPanel(c, "Timing", timing),
		rowsPanel(c, "Source", []pair{{"Receiver", rc.GetReceiver()}, {"Calling AE", callers}, {"Associations", assoc},
			{"Subject", rc.GetSubjectLabel()}, {"Session", rc.GetSessionLabel()}, {"Storage", rc.GetStorage()}}),
	}
}

// joinWords joins names with commas, each cleaned.
func joinWords(items []string) string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = clean(it)
	}
	return strings.Join(out, ", ")
}

// quarantinePanels are the panels of a quarantined file: why it is held, what
// it is, when, and while it is held what each decision does.
func quarantinePanels(c *ctx, f *v1.QuarantinedFile) []panelSpec {
	why := []pair{{"Reason", output.QuarantineReason(f.GetReason())}, {"Means", quarantineWhy(f.GetReason())}}
	keys := make([]string, 0, len(f.GetDetails()))
	for k := range f.GetDetails() {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		why = append(why, pair{k, f.GetDetails()[k]})
	}
	kept := "yes: the bytes are kept, so it can be released"
	if !f.GetContentKept() {
		kept = "no: only its record is held"
	}
	caller := ""
	if cl := f.GetCaller(); cl != nil {
		caller = cl.GetCallingAeTitle()
		if cl.GetAddress() != "" {
			caller = orWords(caller, "a caller") + " from " + cl.GetAddress()
		}
	}
	panels := []panelSpec{
		rowsPanel(c, "Why", why),
		rowsPanel(c, "What", []pair{{"State", output.QuarantineState(f.GetState())}, {"Receiver", f.GetReceiver()}, {"Reception", f.GetReception()},
			{"Caller", caller}, {"Import job", f.GetImportJob()}, {"Size", output.Human(f.GetSizeBytes())}, {"Bytes kept", kept}}),
		rowsPanel(c, "When", []pair{{"Held", whenText(c, f.GetQuarantineTime())}, {"Decided", whenText(c, f.GetDecideTime())},
			{"Release why", f.GetReleaseReason()}, {"Released to", f.GetReleaseReception()}, {"Reject why", f.GetRejectReason()}}),
	}
	if f.GetState() == v1.QuarantineState_QUARANTINE_STATE_HELD {
		release, reject := decisionLines(f)
		panels = append(panels, rowsPanel(c, "The two decisions", []pair{{"r release", strings.TrimPrefix(release, "r: ")}, {"d reject", strings.TrimPrefix(reject, "d: ")}}))
	}
	// The UIDs and the checksum do not break, so their panel takes the whole
	// width, last, where scrolling reaches it.
	file := rowsPanel(c, "File", []pair{{"SOP class", f.GetSopClassUid()}, {"Instance", f.GetSopInstanceUid()}, {"Study", f.GetStudyInstanceUid()},
		{"Series", f.GetSeriesInstanceUid()}, {"Syntax", f.GetTransferSyntaxUid()}, {"SHA-256", f.GetSha256()}})
	file.wide = true
	return append(panels, file)
}
