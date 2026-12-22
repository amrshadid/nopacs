// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file holds the calls of the coverage report and the re-run of a
// profile version; the pixel templates' calls are in calls_templates.go. The
// names given to client.Call are the commands' own.

// coveragePageMsg is a page of the coverage report. The first page also carries
// the report's summary and the refresh job running, if any; the pages after it
// carry the elements only.
type coveragePageMsg struct {
	page       pageMsg
	first      bool
	report     *v1.CoverageReport
	refreshing *v1.Job
}

// coverageRow is one element no rule named, as the cells of a row. A private
// creator the server withheld is shown as such, never guessed.
func coverageRow(e *v1.CoverageElement) row {
	creator := "-"
	switch {
	case e.GetCreatorWithheld():
		creator = "(withheld)"
	case e.GetPrivateCreator() != "":
		creator = e.GetPrivateCreator()
	}
	return row{cells: []string{e.GetTag(), e.GetVr(), creator, itoa(e.GetInstances()), itoa(e.GetOccurrences())}, ref: e}
}

// coveragePage asks for one page of a tenant's coverage report.
func coveragePage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "deid coverage", func(ctx context.Context) (*v1.GetCoverageResponse, error) {
			return cl.Deid.GetCoverage(ctx, &v1.GetCoverageRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.GetCoverageResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetElements()))
			for _, e := range r.GetElements() {
				rows = append(rows, coverageRow(e))
			}
			return coveragePageMsg{page: pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}, first: token == "",
				report: r.GetReport(), refreshing: r.GetRefreshing()}
		})
	})
}

// refreshCoverage makes the job that builds the report again. The screen does
// not wait for it: it follows the report as the job ends.
func refreshCoverage(c *ctx, owner int, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "deid coverage", func(ctx context.Context) (*v1.RefreshCoverageResponse, error) {
			return cl.Deid.RefreshCoverage(ctx, &v1.RefreshCoverageRequest{Tenant: tenant})
		})
		return answer(res, err, func(r *v1.RefreshCoverageResponse) tea.Msg {
			return actionDoneMsg{note: "coverage job " + r.GetJob().GetId() + " queued; the report follows it"}
		})
	})
}

// coverageSummary words the report's header for the line under the table.
func coverageSummary(c *ctx, m coveragePageMsg) string {
	text := ""
	if j := m.refreshing; j != nil {
		text = "A refresh is running: job " + j.GetId() + " (" + output.JobProgressOf(j) + "). "
	}
	rep := m.report
	if rep == nil {
		return text + "No coverage report yet; tab, then refresh, builds one."
	}
	withheld := rep.GetCountsWithheld()
	made := "complete"
	switch {
	case withheld:
		made = "its counts of series and instances withheld"
	case rep.GetSeriesSkipped() > 0:
		made = "partial: " + itoa(rep.GetSeriesSkipped()) + " series could not be read"
	}
	when := listTime(rep.GetEndTime(), c.loc)
	if len(when) > 16 {
		when = when[:16]
	}
	text += "Made " + when + ", " + made + "; " + output.Count(rep.GetSeriesRead(), withheld) + " series read, " +
		output.Count(rep.GetInstances(), withheld) + " instances (" + itoa(rep.GetInstancesRecorded()) + " with a record), " + itoa(rep.GetDistinctElements()) + " elements"
	if rep.GetInstancesCapped() > 0 || rep.GetElementsNotListed() > 0 {
		text += "; " + itoa(rep.GetElementsNotListed()) + " occurrences not listed"
	}
	return text
}

// coveragePairs are the lines of the coverage report's card: when it was
// made and whether it is whole, the series it read as a bar of those it could
// read, the instances and elements it counted, and a refresh running.
func coveragePairs(c *ctx, m coveragePageMsg) []pair {
	var ps []pair
	if j := m.refreshing; j != nil {
		ps = append(ps, pair{"Refresh", "running: job " + j.GetId() + ", " + output.JobProgressOf(j)})
	}
	rep := m.report
	if rep == nil {
		return append(ps, pair{"Report", "none yet; tab, then refresh, builds one"})
	}
	withheld := rep.GetCountsWithheld()
	made := "complete"
	switch {
	case withheld:
		made = "its counts of series and instances withheld"
	case rep.GetSeriesSkipped() > 0:
		made = "partial: " + num(rep.GetSeriesSkipped()) + " series could not be read"
	}
	seriesList := num(rep.GetSeriesRead()) + " read"
	if withheld {
		seriesList = output.Withheld
	} else if total := rep.GetSeriesRead() + rep.GetSeriesSkipped(); total > 0 {
		seriesList = percentBar(rep.GetSeriesRead(), total, barCells) + "  " + num(rep.GetSeriesRead()) + " of " + num(total) + " read"
	}
	elements := num(rep.GetDistinctElements()) + " without a rule"
	if rep.GetInstancesCapped() > 0 || rep.GetElementsNotListed() > 0 {
		elements += ", " + num(rep.GetElementsNotListed()) + " occurrences not listed"
	}
	return append(ps,
		pair{"Report", "made " + listTime(rep.GetEndTime(), c.loc) + ", " + made},
		pair{"Series", seriesList},
		pair{"Instances", output.Count(rep.GetInstances(), withheld) + " (" + num(rep.GetInstancesRecorded()) + " with a record)"},
		pair{"Elements", elements})
}

// rerunDeid makes the de-identification job that runs a newer profile version
// over archived data, as "deid rerun" sends it. A preview counts what would
// change and writes nothing, so it carries no reason.
func rerunDeid(c *ctx, owner int, tenant string, dj *v1.DeidJob) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "deid rerun", func(ctx context.Context) (*v1.CreateJobResponse, error) {
			return cl.Jobs.CreateJob(ctx, &v1.CreateJobRequest{Tenant: tenant, Kind: &v1.CreateJobRequest_Deid{Deid: dj}})
		})
		return answer(res, err, func(r *v1.CreateJobResponse) tea.Msg {
			what := "re-run job "
			if dj.GetMode() == v1.DeidJobMode_DEID_JOB_MODE_RERUN_PREVIEW {
				what = "re-run preview job "
			}
			return jobQueuedMsg{job: r.GetJob().GetId(), note: what + r.GetJob().GetId() + " queued"}
		})
	})
}
