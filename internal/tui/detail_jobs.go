package tui

import (
	"strconv"
	"strings"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file draws the screens of work the server does as panels: a job (its
// progress as bars, its state, what it does, its timing and its failures), one
// failure of a job, and the steps of a sender's test.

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
	case *v1.Job_DeidCoverage:
		return "de-identification coverage"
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

// upperFirst puts the first letter of s in upper case, for a label made of a
// job's count word.
func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// countAndBytes words a count of instances with their size.
func countAndBytes(n, bytes int64) string {
	return num(n) + ", " + output.Human(bytes)
}

// jobPanels are the panels of a job.
func jobPanels(c *ctx, j *v1.Job) []panelSpec {
	panels := []panelSpec{
		{title: "Progress", lines: jobProgressLines(c, j)},
		rowsPanel(c, "State", jobStatePairs(j)),
		rowsPanel(c, "What it does", jobWhatPairs(j)),
		rowsPanel(c, "Timing", jobTimingPairs(c, j)),
	}
	cn := j.GetCounts()
	failed := cn.GetInstancesRefused() + cn.GetInstancesWarned()
	if failed > 0 || j.GetFailuresNotListed() > 0 {
		_, refused := jobCountWords(j)
		ps := []pair{{upperFirst(refused), num(cn.GetInstancesRefused())}, {"With a warning", num(cn.GetInstancesWarned())}}
		if n := j.GetFailuresNotListed(); n > 0 {
			ps = append(ps, pair{"Not listed", num(n) + " past the number a job keeps"})
		}
		ps = append(ps, pair{"See", "f lists each one with the peer's answer"})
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
	return panels
}

// maxTallies is how many tallies a job's screen draws as bars.
const maxTallies = 8

// jobProgressLines draws a job's progress: a bar of the instances answered
// out of those counted, each outcome with its size, and a bar of the series
// done, the numbers beside every bar.
func jobProgressLines(c *ctx, j *v1.Job) func(inner int) []string {
	return func(inner int) []string {
		cn := j.GetCounts()
		sent, refused := jobCountWords(j)
		t := toneNone
		if cn.GetInstancesRefused() > 0 {
			t = toneWarn
		}
		words := "no instance counted yet"
		if cn.GetInstances() > 0 {
			words = num(output.JobDone(cn)) + " of " + num(cn.GetInstances()) + " instances answered"
		}
		meters := []meter{{"Answered", percentBar(output.JobDone(cn), cn.GetInstances(), barCells), words, t}}
		if cn.GetSeries() > 0 {
			meters = append(meters, meter{"Series", percentBar(cn.GetSeriesDone(), cn.GetSeries(), barCells),
				num(cn.GetSeriesDone()) + " of " + num(cn.GetSeries()) + " series done", toneNone})
		}
		var ps []pair
		if cn.GetInstances() > 0 {
			ps = append(ps, pair{upperFirst(sent), countAndBytes(cn.GetInstancesSent(), cn.GetBytesSent())})
			if cn.GetInstancesWarned() > 0 {
				ps = append(ps, pair{"Warned", countAndBytes(cn.GetInstancesWarned(), cn.GetBytesWarned())})
			}
			ps = append(ps, pair{upperFirst(refused), countAndBytes(cn.GetInstancesRefused(), cn.GetBytesRefused())})
			if !output.JobEnded(j.GetState()) || cn.GetInstancesRemaining() > 0 {
				ps = append(ps, pair{"Remaining", countAndBytes(cn.GetInstancesRemaining(), cn.GetBytesRemaining())})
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
		{"Made by", keyWords(j.GetCreatedByKeyId())}}
}

// keyWords names the key that did something, or the server when none did.
func keyWords(id string) string {
	if id == "" {
		return ""
	}
	return "key " + id
}

// jobWhatPairs say what a job works on, by its kind.
func jobWhatPairs(j *v1.Job) []pair {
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
				num(ic.GetAlreadyHeld()) + " already held, " + num(ic.GetProcessing()) + " in progress"})
	}
	for _, p := range output.ReplicationJobPairs(j) {
		ps = append(ps, pair{p.Label, p.Value})
	}
	if r := j.GetRetrieve(); r != nil {
		ps = append(ps, pair{"Pulls from", "node " + r.GetNode() + " by " + retrieveMethodWord(r.GetMethod())}, pair{"Through", "receiver " + r.GetReceiver()},
			pair{"Studies", num(r.GetStudies())}, pair{"Verifies instances", yesNoWord(r.GetVerifyInstances())}, pair{"Why", r.GetReason()},
			pair{"Report", "R shows each study: what the node sent, what arrived, what differs"})
	}
	if sj := j.GetScrub(); sj != nil {
		ps = append(ps, pair{"Scrubs", orWords(sj.GetStorage(), "every storage")})
	}
	if rj := j.GetRebuild(); rj != nil {
		ps = append(ps, pair{"Mode", strings.ToLower(strings.TrimPrefix(rj.GetMode().String(), "REBUILD_JOB_MODE_"))}, pair{"From storage", rj.GetFromStorage()})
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

// senderTestPanels are the steps of a sender's test, each with its outcome and
// how long it took, then what was found in a sentence.
func senderTestPanels(c *ctx, t senderTest) []panelSpec {
	var ps []pair
	for _, r := range t.res.GetResults() {
		v := output.SenderTestOutcome(r.GetOutcome())
		if r.GetDuration() != nil {
			v += ", " + r.GetDuration().AsDuration().Round(time.Millisecond).String()
		}
		if r.GetFault() != v1.SenderFault_SENDER_FAULT_UNSPECIFIED {
			v += ", " + output.SenderFault(r.GetFault())
		}
		if r.GetDetail() != "" {
			v += ": " + r.GetDetail()
		}
		ps = append(ps, pair{upperFirst(output.SenderTestStep(r.GetStep())), withDot(v)})
	}
	if len(ps) == 0 {
		return []panelSpec{rowsPanel(c, "Steps", []pair{{"Test", "waiting for the peer"}})}
	}
	return []panelSpec{
		rowsPanel(c, "Steps", ps),
		rowsPanel(c, "Found", []pair{{"Found", output.SenderTestSummary(t.res.GetResults(), t.dimse)}}),
	}
}
