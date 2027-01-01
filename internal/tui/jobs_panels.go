// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// jobKindWord names what kind of work a job is, in a word or two.
func jobKindWord(j *v1.Job) string {
	switch j.GetKind().(type) {
	case *v1.Job_Send:
		return "send"
	case *v1.Job_Deid:
		return "de-identify"
	case *v1.Job_Scrub:
		return "scrub (read every file back)"
	case *v1.Job_Rebuild:
		return "rebuild the catalog"
	case *v1.Job_ImportJob:
		return "import"
	case *v1.Job_Retrieve:
		return "retrieve studies from a node"
	case *v1.Job_Replicate:
		return "copy to a replica"
	case *v1.Job_Repair:
		return "repair from a replica"
	case *v1.Job_Dispose:
		return "retention disposal"
	case *v1.Job_DeleteBatch:
		return "batch delete"
	case *v1.Job_SearchBackfill:
		return "fill the search index"
	case *v1.Job_TopicsBatch:
		return "change topics by search"
	case *v1.Job_DeidCoverage:
		return "de-identification coverage"
	case *v1.Job_Rejection:
		return "apply a rejection note"
	case *v1.Job_QrMove:
		return "answer a C-MOVE"
	case *v1.Job_QrGet:
		return "answer a C-GET"
	case *v1.Job_Transfer:
		return "transfer to another tenant"
	}
	return ""
}

// jobCountWords are the words of a job's two outcomes: those of the command
// line, and for a retrieve the instances archived (or found already held) and
// the files held in quarantine, which is what its counts are.
func jobCountWords(j *v1.Job) (sent, refused string) {
	if j.GetRetrieve() != nil {
		return "archived", "held in quarantine"
	}
	return output.JobCountWords(j)
}

// countAndBytes words a count of instances with their size.
func countAndBytes(n, bytes int64) string {
	return num(n) + ", " + output.Human(bytes)
}

// jobPanels are the panels of a job.
func jobPanels(c *ctx, tenant string, j *v1.Job) []panelSpec {
	panels := []panelSpec{
		{title: "Progress", lines: jobProgressLines(c, j)},
		rowsPanel(c, "State", append(jobStatePairs(j), pausedNext(c, tenant, j)...)),
		rowsPanel(c, "What it does", jobWhatPairs(c, j)),
		rowsPanel(c, "Timing", jobTimingPairs(c, j)),
	}
	cn := output.JobCountsOf(j)
	failed := cn.GetInstancesRefused() + cn.GetInstancesWarned()
	if failed > 0 || j.GetFailuresNotListed() > 0 {
		_, refused := jobCountWords(j)
		ps := []pair{{output.UpperFirst(refused), num(cn.GetInstancesRefused())}, {"With a warning", num(cn.GetInstancesWarned())}}
		if n := j.GetFailuresNotListed(); n > 0 {
			ps = append(ps, pair{"Not listed", num(n) + " past the number a job keeps"})
		}
		ps = append(ps, pair{"See", "choose failures to list each one with the peer's answer"})
		panels = append(panels, rowsPanel(c, "Failures", ps))
	}
	if len(j.GetTallies()) > 0 {
		items := make([]barItem, 0, len(j.GetTallies()))
		for _, t := range j.GetTallies() {
			items = append(items, barItem{clean(t.GetKey()), t.GetCount()})
		}
		panels = append(panels, panelSpec{title: "Tallies", lines: func(int) []string {
			rows := barRows(items, barCells)
			if len(rows) > maxTallies {
				rows = append(rows[:maxTallies], "and "+strconv.Itoa(len(rows)-maxTallies)+" more")
			}
			return rows
		}})
	}
	// Their own panel: the tallies draw only the largest, and these say what
	// the others do not.
	if notes := output.RerunNotes(j); len(notes) > 0 {
		panels = append(panels, panelSpec{title: "What the re-run left", wide: true, lines: func(inner int) []string {
			var out []string
			for _, p := range notes {
				out = append(out, wrap(clean(p), inner)...)
			}
			return out
		}})
	}
	if n := heldByCorrection(j); n > 0 {
		panels = append(panels, panelSpec{title: "Held by a correction", wide: true, lines: func(inner int) []string {
			var out []string
			for _, p := range []string{
				num(n) + " file(s) were not rewritten: a correction still undoable (such as a relabel) holds them until it is purged.",
				"It is purged when its grace period ends, or at once from the tenant's corrections: choose \"corrections\" below, then the correction, then purge it. Run the re-run again after the purge.",
				"Choose failures to list each file (held_by_correction).",
			} {
				out = append(out, wrap(p, inner)...)
			}
			return out
		}})
	}
	return panels
}

// tallyHeldByCorrection is the tally of a re-run's instances that a
// correction not yet ended holds: a relabel or an edit still undoable keeps its
// target until it is purged, so the job ends partial for them.
const tallyHeldByCorrection = "hold|skipped|correction"

// heldByCorrection counts the files of a job a still-undoable correction held.
func heldByCorrection(j *v1.Job) int64 {
	for _, t := range j.GetTallies() {
		if t.GetKey() == tallyHeldByCorrection {
			return t.GetCount()
		}
	}
	return 0
}

// maxTallies is how many tallies a job's screen draws as bars.
const maxTallies = 8

// jobProgressLines draws a job's progress: a bar of the instances answered
// out of those counted, each outcome with its size, and a bar of the series
// done, the numbers beside every bar.
func jobProgressLines(c *ctx, j *v1.Job) func(inner int) []string {
	return func(inner int) []string {
		cn := output.JobCountsOf(j)
		sent, refused := jobCountWords(j)
		t := toneNone
		if cn.GetInstancesRefused() > 0 {
			t = toneWarn
		}
		unit, sized := output.JobUnit(j)
		warned := "Warned"
		if unit != "instances" {
			warned = "Unchanged"
		}
		words := "none counted yet"
		if unit == "instances" {
			words = "no instance counted yet"
		}
		count := func(n, bytes int64) string {
			if !sized {
				return num(n)
			}
			return countAndBytes(n, bytes)
		}
		switch {
		case cn.GetCountsWithheld():
			// Cleared counts read 0: said withheld, never as none counted.
			words = "counts withheld"
		case cn.GetInstances() > 0:
			words = num(output.JobDone(cn)) + " of " + num(cn.GetInstances()) + " " + unit + " answered"
		}
		meters := []meter{{"Answered", percentBar(output.JobDone(cn), cn.GetInstances(), barCells), words, t}}
		if cn.GetSeries() > 0 && unit != "series" {
			meters = append(meters, meter{"Series", percentBar(cn.GetSeriesDone(), cn.GetSeries(), barCells),
				num(cn.GetSeriesDone()) + " of " + num(cn.GetSeries()) + " series done", toneNone})
		}
		var ps []pair
		if cn.GetInstances() > 0 {
			ps = append(ps, pair{output.UpperFirst(sent), count(cn.GetInstancesSent(), cn.GetBytesSent())})
			if cn.GetInstancesWarned() > 0 {
				ps = append(ps, pair{warned, count(cn.GetInstancesWarned(), cn.GetBytesWarned())})
			}
			ps = append(ps, pair{output.UpperFirst(refused), count(cn.GetInstancesRefused(), cn.GetBytesRefused())})
			if !output.JobEnded(j.GetState()) || cn.GetInstancesRemaining() > 0 {
				ps = append(ps, pair{"Remaining", count(cn.GetInstancesRemaining(), cn.GetBytesRemaining())})
			}
		}
		lines := measureRows(c, meters, ps, inner)
		if !cn.GetListed() && !output.JobEnded(j.GetState()) {
			lines = append(lines, hangLines("", c.st.faint("still listing the series: the total grows"), inner)...)
		}
		return lines
	}
}

// jobStatePairs are where a job stands: its state, why it ended so, and the
// jobs it was retried from or as.
func jobStatePairs(j *v1.Job) []pair {
	state := output.JobState(j.GetState())
	if j.GetPaused() {
		state = "paused (was " + state + ")"
	}
	return []pair{{"State", state}, {"Reason", j.GetReason()}, {"Retry of", j.GetRetryOf()}, {"Retried as", j.GetRetryJob()},
		{"Made by", makerWords(j.GetCreatedByKeyId(), output.ForwardMaker(j.GetSend()))}}
}

// pausedNext says what a person may do with a paused job, from the keys the
// screen offers this caller: resume where it is allowed, cancel, and, when
// resume is not this key's to give, whose it is. A paused job that says
// nothing looks stuck to the operator who cannot resume it.
func pausedNext(c *ctx, tenant string, j *v1.Job) []pair {
	if !j.GetPaused() || output.JobEnded(j.GetState()) {
		return nil
	}
	var resume, cancel bool
	for _, a := range jobActions(c, tenant, j) {
		resume = resume || a.help == "resume"
		cancel = cancel || a.help == "cancel"
	}
	var words string
	switch {
	case resume && cancel:
		words = "choose resume to go on, or cancel to stop it"
	case resume:
		words = "choose resume to go on"
	case cancel && j.GetDeleteBatch() != nil:
		words = "only an administrator resumes a batch delete; choose cancel to stop it"
	case cancel:
		words = "choose cancel to stop it"
	default:
		return nil
	}
	return []pair{{"Next", words}}
}

// makerWords names what made a record: its key, or, when no key did and the
// server's own work made it (system, such as a receiver's forwarding or the
// retention pass), that work by output.MakerOr, as the command line names it.
func makerWords(keyID, system string) string {
	if keyID == "" && system != "" {
		return output.MakerOr(keyID, system)
	}
	return keyWords(keyID)
}

// keyWords names the key that did something, or the server when none did.
func keyWords(id string) string {
	if id == "" {
		return ""
	}
	return "key " + id
}

// importDropped is how many files of an import a discard rule of its
// receiver dropped.
func importDropped(c *v1.ImportCounts) int64 {
	for _, s := range c.GetSkipped() {
		if s.GetCode() == v1.ImportSkipCode_IMPORT_SKIP_CODE_DROPPED_BY_RULE {
			return s.GetCount()
		}
	}
	return 0
}

// jobWhatPairs say what a job works on, by its kind.
func jobWhatPairs(c *ctx, j *v1.Job) []pair {
	ps := []pair{{"Kind", jobKindWord(j)}}
	if s := j.GetSend(); s != nil {
		ps = append(ps, pair{"Sends", output.JobTarget(s)}, pair{"To sender", s.GetSender()})
		if s.GetReception() != "" {
			ps = append(ps, pair{"Forwarded", "from receiver " + s.GetReceiver() + ", reception " + s.GetReception()})
		}
	}
	if ij := j.GetImportJob(); ij != nil {
		ic := ij.GetCounts()
		ps = append(ps, pair{"Imports", ij.GetPath()}, pair{"Receiver", ij.GetReceiver()},
			pair{"Files", num(ic.GetFound()) + " found, " + num(ic.GetHandedIn()) + " handed in, " + num(ic.GetArchived()) + " archived, " +
				num(ic.GetAlreadyHeld()) + " already held, " + num(ic.GetProcessing()) + " in progress" + droppedWords(importDropped(ic))})
	}
	for _, p := range output.ReplicationJobPairs(j) {
		ps = append(ps, pair{p.Label, p.Value})
	}
	if r := j.GetRetrieve(); r != nil {
		ps = append(ps, pair{"Pulls from", "node " + r.GetNode() + " by " + retrieveMethodWord(r.GetMethod())}, pair{"Through", "receiver " + r.GetReceiver()},
			pair{"Studies", num(r.GetStudies())}, pair{"Verifies instances", yesNoWord(r.GetVerifyInstances())}, pair{"Why", r.GetReason()},
			pair{"Report", "choose report to show each study: what the node sent, what arrived, what differs"})
	}
	if u := j.GetRetrieve().GetWaitsUntil(); u != nil {
		ps = append(ps, pair{"Waits until", whenText(c, u) + ", as the node is set now"})
	}
	if sj := j.GetScrub(); sj != nil {
		ps = append(ps, pair{"Scrubs", orWords(sj.GetStorage(), "every storage")},
			pair{"Next", "when it ends, esc, then findings lists each mismatch"})
	}
	if tb := j.GetTopicsBatch(); tb != nil {
		ps = append(ps, pair{"Changes", tb.GetLevel() + " rows"}, pair{"Search", orWords(tb.GetQuery(), "every row of the level")},
			pair{"Adds", orWords(strings.Join(tb.GetAdd(), ", "), "-")}, pair{"Removes", orWords(strings.Join(tb.GetRemove(), ", "), "-")})
	}
	if rj := j.GetRebuild(); rj != nil {
		ps = append(ps, pair{"Mode", strings.ToLower(strings.TrimPrefix(rj.GetMode().String(), "REBUILD_JOB_MODE_"))}, pair{"From storage", rj.GetFromStorage()}, pair{"Next", rebuildNext(rj)})
	}
	return ps
}

// jobTimingPairs are when a job was made, started and ended, and how long it
// took or has run, in words.
func jobTimingPairs(c *ctx, j *v1.Job) []pair {
	ps := []pair{{"Created", whenText(c, j.GetCreateTime())}, {"Started", whenText(c, j.GetStartTime())}, {"Ended", whenText(c, j.GetEndTime())}}
	if j.GetStartTime() != nil {
		end, label := c.now(), "Running for"
		if j.GetEndTime() != nil {
			end, label = j.GetEndTime().AsTime(), "Took"
		}
		took := spanWords(end.Sub(j.GetStartTime().AsTime()))
		if took == "" {
			took = "under a second"
		}
		ps = append(ps, pair{label, took})
	} else if !output.JobEnded(j.GetState()) {
		ps = append(ps, pair{"Started", "not yet: it waits its turn"})
	}
	return ps
}

// failurePanels are the panels of one instance a job did not send, or sent
// with a warning: what it is, why, and the peer's answer.
func failurePanels(c *ctx, f *v1.JobFailure) []panelSpec {
	status := ""
	if f.GetPeerStatus() != 0 {
		if f.GetPeerStatusHttp() {
			status = "HTTP " + strconv.Itoa(int(f.GetPeerStatus()))
		} else {
			status = strings.ToUpper(strconv.FormatInt(int64(f.GetPeerStatus()), 16)) + "H"
		}
	}
	return []panelSpec{
		rowsPanel(c, "Why", []pair{{"Why", output.JobFailureCode(f.GetCode())}, {"Peer status", orWords(status, "no answer from the peer")},
			{"Detail", f.GetDetail()}, {"When", whenText(c, f.GetTime())}}),
		rowsPanel(c, "What", []pair{{"Instance", f.GetInstanceId()}, {"Series", f.GetPatientLabel() + "/" + f.GetStudyLabel() + "/" + f.GetSeriesLabel()},
			{"SOP class", f.GetSopClassUid()}, {"Syntax", f.GetTransferSyntaxUid()}}),
	}
}

// rebuildNext says what follows a rebuild: a compare ends with its tallies on
// this screen and changes nothing, a replace has swapped the catalog in use.
func rebuildNext(rj *v1.RebuildJob) string {
	if rj.GetMode() == v1.RebuildJobMode_REBUILD_JOB_MODE_REPLACE {
		return "when it ends, the tallies count what changed"
	}
	return "when it ends, the tallies count what a replace would change"
}
