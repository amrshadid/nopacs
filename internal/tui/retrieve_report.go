// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file is the report of a retrieve job: each study it pulls, what the
// node said it holds and sent, what arrived and what differs, and one study's
// detail. A report names studies by the UID the tenant archives them under and
// patients and studies by label, never by an original identifier.

// reportRow is what a row of the report stands for: the study and the job it
// belongs to, which the line under the table says.
type reportRow struct {
	studyUID *v1.RetrieveStudyReport
	job      *v1.Job
}

// retrieveStateWord is a study's state in a word; a study that ended but
// differs from what was expected says so first, which is what a person acts on.
func retrieveStateWord(s *v1.RetrieveStudyReport) string {
	if s.GetState() == v1.RetrieveStudyState_RETRIEVE_STUDY_STATE_DONE && s.GetDiffers() {
		return "differs"
	}
	return correctionWord(s.GetState().String(), "RETRIEVE_STUDY_STATE_")
}

// expectedWord is how many instances the node said the study holds, or a
// question mark when it did not say.
func expectedWord(s *v1.RetrieveStudyReport) string {
	if s.GetExpected() < 0 {
		return "?"
	}
	return num(s.GetExpected())
}

// filedAs is the patient and study labels a study was archived under.
func filedAs(s *v1.RetrieveStudyReport) string {
	if s.GetPatientLabel() == "" {
		return "-"
	}
	return s.GetPatientLabel() + "/" + s.GetStudyLabel()
}

// missingCount is how many instances the catalog lacks, listed or not.
func missingCount(s *v1.RetrieveStudyReport) int64 {
	return int64(len(s.GetMissingInstanceUids())) + s.GetMissingNotListed()
}

// nodeSaid words what the node said of its sub-operations: how many completed,
// failed and completed with a warning.
func nodeSaid(s *v1.RetrieveStudyReport) string {
	return num(s.GetNodeCompleted()) + " sent, " + num(s.GetNodeFailed()) + " failed, " + num(s.GetNodeWarning()) + " warned"
}

// droppedWords adds how many files a discard rule dropped to a line of
// counts, and nothing when none was.
func droppedWords(n int64) string {
	if n == 0 {
		return ""
	}
	return ", " + num(n) + " dropped by a discard rule"
}

// reportCells are the cells of one study of the report, the ones a person
// compares first leftmost so a narrow terminal keeps them.
func reportCells(s *v1.RetrieveStudyReport) []string {
	return []string{retrieveStateWord(s), filedAs(s), expectedWord(s), num(s.GetReceived()), num(s.GetArchived()), num(s.GetDuplicate()),
		num(s.GetQuarantined()), num(missingCount(s)),
		num(s.GetNodeCompleted()) + "/" + num(s.GetNodeFailed()) + "/" + num(s.GetNodeWarning()), output.Dash(s.GetArchivedStudyInstanceUid()), output.Dash(s.GetDetail())}
}

// retrieveReportCommand is the command that shows the same.
func retrieveReportCommand(tenant, id string) string {
	return "nopacs job report " + clean(tenant) + " " + clean(id)
}

// newRetrieveReport makes the list of the studies of a retrieve job. It
// follows the job while it runs, on the program's timer.
func newRetrieveReport(c *ctx, tenant, id string) (screen, tea.Cmd) {
	l := newList(c, topicRetrieve, "Report of retrieve "+clean(id), []column{{"STATE", 7, 10}, {"FILED AS", 14, 30}, {"EXPECTED", 8, 8}, {"RECEIVED", 8, 8},
		{"ARCHIVED FILES", 14, 14}, {"DUPLICATE", 9, 9}, {"QUARANTINED", 11, 11}, {"MISSING", 7, 7}, {"NODE S/F/W", 10, 14},
		{"ARCHIVED STUDY UID", 18, 64}, {"WHY IT DIFFERS", 14, 60}},
		"the job has no study yet: it makes its report as it asks the node")
	l.live = true
	l.crumbText = "report"
	l.cmd = retrieveReportCommand(tenant, id)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return reportPage(c, l.id, l.gen, token, tenant, id) }
	l.openWhat = "study"
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		rr, _ := r.ref.(reportRow)
		return push(newStudyReport(c, tenant, rr), nil)
	}
	l.note = func(r row) string {
		rr, ok := r.ref.(reportRow)
		if !ok || rr.job == nil {
			return ""
		}
		s := "job " + rr.job.GetId() + " is " + output.JobState(rr.job.GetState())
		if rr.job.GetReason() != "" {
			s += ": " + rr.job.GetReason()
		}
		return s
	}
	l.paneRows, l.pane = 9, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		rr, _ := sel.ref.(reportRow)
		return paneCard(c, l.paneRoom(c), "Study "+num(int64(rr.studyUID.GetUnit())), present([]pair{
			{"Archived UID", rr.studyUID.GetArchivedStudyInstanceUid()},
			{"Filed as", filedAs(rr.studyUID)},
			{"State", retrieveStateWord(rr.studyUID)},
			{"Node said", nodeSaid(rr.studyUID)},
			{"Arrived", num(rr.studyUID.GetReceived()) + " received, " + num(rr.studyUID.GetArchived()) + " archived, " + num(rr.studyUID.GetDuplicate()) +
				" duplicate, " + num(rr.studyUID.GetQuarantined()) + " quarantined" + droppedWords(rr.studyUID.GetDropped())},
			{"Why", rr.studyUID.GetDetail()},
		}))
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// reportPage asks for one page of a retrieve job's report. A page may hold
// fewer studies than asked, or none, and only an empty token ends the report.
func reportPage(c *ctx, owner, gen int, token, tenant, id string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "job report", func(ctx context.Context) (*v1.GetJobReportResponse, error) {
			return cl.Jobs.GetJobReport(ctx, &v1.GetJobReportRequest{Tenant: tenant, Id: id, PageSize: 50, PageToken: token})
		})
		return answer(res, err, func(r *v1.GetJobReportResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetRetrieve().GetStudies()))
			for _, s := range r.GetRetrieve().GetStudies() {
				rows = append(rows, row{cells: reportCells(s), ref: reportRow{studyUID: s, job: r.GetJob()}})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// newStudyReport is the screen of one study of the report: what it is, what
// the node said, what arrived, why it differs, the files held in quarantine by
// reason, and the archived UIDs of the instances the catalog lacks.
func newStudyReport(c *ctx, tenant string, rr reportRow) screen {
	s := rr.studyUID
	d := detailScreen{base: base{c.newID()}, heading: "Study " + num(int64(s.GetUnit())) + " of retrieve " + clean(rr.job.GetId()), ref: rr, topic: topicRetrieve}
	d.crumbText = "study"
	d.cmd = retrieveReportCommand(tenant, rr.job.GetId())
	d.panels = func(c *ctx, ref any) []panelSpec {
		rr, _ := ref.(reportRow)
		return studyReportPanels(c, rr.studyUID)
	}
	return d
}

// studyReportPanels are the panels of a study of a retrieve report.
func studyReportPanels(c *ctx, s *v1.RetrieveStudyReport) []panelSpec {
	uid := rowsPanel(c, "Study", []pair{
		{"Archived UID", s.GetArchivedStudyInstanceUid()},
		{"Filed as", filedAs(s)},
		{"State", retrieveStateWord(s)},
		{"Expected", expectedWord(s) + " instances (what the node said it holds)"},
	})
	uid.wide = true
	status := ""
	if s.GetNodeStatus() != 0 {
		status = strconv.Itoa(int(s.GetNodeStatus())) + " (a DICOM status, or an HTTP one for DICOMweb)"
	}
	panels := []panelSpec{uid,
		rowsPanel(c, "The node said", []pair{
			{"Sent", num(s.GetNodeCompleted())}, {"Failed", num(s.GetNodeFailed())}, {"With a warning", num(s.GetNodeWarning())},
			{"Failed UIDs", num(s.GetNodeFailedUids()) + " named (not kept)"}, {"Status code", status},
		}),
		rowsPanel(c, "What arrived", []pair{
			{"Received", num(s.GetReceived())}, {"Archived", num(s.GetArchived())}, {"Duplicate", num(s.GetDuplicate()) + " (already held)"},
			{"Quarantined", num(s.GetQuarantined())}, {"Dropped", num(s.GetDropped()) + " (by a discard rule of the receiver, not archived)"},
			{"Receptions", num(s.GetReceptions())},
		}),
	}
	if s.GetDetail() != "" {
		why := rowsPanel(c, "Why it differs", []pair{{"Why", s.GetDetail()}})
		why.wide = true
		panels = append(panels, why)
	}
	if len(s.GetQuarantinedByReason()) > 0 {
		items := make([]string, 0, len(s.GetQuarantinedByReason()))
		for _, q := range s.GetQuarantinedByReason() {
			items = append(items, plural(int(q.GetFiles()), "file")+" held as "+correctionWord(q.GetReason().String(), "QUARANTINE_REASON_"))
		}
		panels = append(panels, rowsPanel(c, "Quarantined, by reason", nil, listRows(c, "Open the quarantine (choose quarantine on the tenant) to decide on them", items, "")))
	}
	if n := missingCount(s); n > 0 {
		missing := rowsPanel(c, "Missing archived UIDs", nil, func(inner int) []string {
			lines := listRows(c, plural(int(n), "instance")+" the node holds and the catalog does not", s.GetMissingInstanceUids(), "")(inner)
			if more := s.GetMissingNotListed(); more > 0 {
				lines = append(lines, hangLines("  ", "and "+num(more)+" more, not listed", inner)...)
			}
			return lines
		})
		missing.wide = true
		panels = append(panels, missing)
	}
	return panels
}

// retrieveActions are the keys a retrieve job's screen adds: its report.
func retrieveActions(tenant string) []action {
	return []action{{key: "R", help: "report", group: "Open", need: v1.Role_ROLE_READER, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		j, _ := ref.(*v1.Job)
		s, cmd := newRetrieveReport(c, tenant, j.GetId())
		return push(s, cmd)
	}}}
}
