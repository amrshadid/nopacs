package tui

import (
	"context"
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/cli/pixeltemplate"
)

// This file holds the calls of the de-identification screens: the coverage
// report, the pixel templates and the re-run of a profile version. The names
// given to client.Call are the commands' own.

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
		return text + "No coverage report yet; r builds one."
	}
	made := "complete"
	if rep.GetSeriesSkipped() > 0 {
		made = "partial: " + itoa(rep.GetSeriesSkipped()) + " series could not be read"
	}
	when := listTime(rep.GetEndTime(), c.loc)
	if len(when) > 16 {
		when = when[:16]
	}
	text += "Made " + when + ", " + made + "; " + itoa(rep.GetSeriesRead()) + " series read, " +
		itoa(rep.GetInstances()) + " instances (" + itoa(rep.GetInstancesRecorded()) + " with a record), " + itoa(rep.GetDistinctElements()) + " elements"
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
		return append(ps, pair{"Report", "none yet; r builds one"})
	}
	made := "complete"
	if rep.GetSeriesSkipped() > 0 {
		made = "partial: " + num(rep.GetSeriesSkipped()) + " series could not be read"
	}
	seriesList := num(rep.GetSeriesRead()) + " read"
	if total := rep.GetSeriesRead() + rep.GetSeriesSkipped(); total > 0 {
		seriesList = percentBar(rep.GetSeriesRead(), total, barCells) + "  " + num(rep.GetSeriesRead()) + " of " + num(total) + " read"
	}
	elements := num(rep.GetDistinctElements()) + " without a rule"
	if rep.GetInstancesCapped() > 0 || rep.GetElementsNotListed() > 0 {
		elements += ", " + num(rep.GetElementsNotListed()) + " occurrences not listed"
	}
	return append(ps,
		pair{"Report", "made " + listTime(rep.GetEndTime(), c.loc) + ", " + made},
		pair{"Series", seriesList},
		pair{"Instances", num(rep.GetInstances()) + " (" + num(rep.GetInstancesRecorded()) + " with a record)"},
		pair{"Elements", elements})
}

// templateRow is a pixel template as the cells of a row.
func templateRow(t *v1.PixelTemplate) row {
	class := t.GetSopClass()
	if class == "" {
		class = "any"
	}
	return row{cells: []string{t.GetManufacturer(), t.GetModel(), strconv.Itoa(int(t.GetRows())) + "x" + strconv.Itoa(int(t.GetColumns())), class,
		rectsText(t.GetRectangles())}, ref: t}
}

// rectsText writes rectangles as "deid template create --rect" takes them, joined
// by spaces.
func rectsText(rs []*v1.PixelRectangle) string {
	out := ""
	for i, r := range rs {
		if i > 0 {
			out += " "
		}
		out += itoa(int64(r.GetX())) + "," + itoa(int64(r.GetY())) + "," + itoa(int64(r.GetWidth())) + "," + itoa(int64(r.GetHeight()))
		if r.GetFromRight() {
			out += ",from-right"
		}
		if r.GetFromBottom() {
			out += ",from-bottom"
		}
	}
	return out
}

// templatesPage asks for one page of a tenant's pixel templates.
func templatesPage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "deid template list", func(ctx context.Context) (*v1.ListPixelTemplatesResponse, error) {
			return cl.Deid.ListPixelTemplates(ctx, &v1.ListPixelTemplatesRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListPixelTemplatesResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetTemplates()))
			for _, t := range r.GetTemplates() {
				rows = append(rows, templateRow(t))
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// addTemplates reads a file of templates, in the command and never in the
// screen's update, and sends them all or none, as the command line does.
func addTemplates(c *ctx, owner int, tenant, path string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		templates, err := pixeltemplate.ReadFile(path)
		if err != nil {
			return failMsg{err}
		}
		res, err := client.Call(ctx, cl, "deid template import", func(ctx context.Context) (*v1.CreatePixelTemplatesResponse, error) {
			return cl.Deid.CreatePixelTemplates(ctx, &v1.CreatePixelTemplatesRequest{Tenant: tenant, Templates: templates})
		})
		return answer(res, err, func(r *v1.CreatePixelTemplatesResponse) tea.Msg {
			return actionDoneMsg{note: itoa(int64(r.GetAdded())) + " pixel templates added to tenant " + tenant}
		})
	})
}

// removeTemplate takes one device's template away, named as it was added.
func removeTemplate(c *ctx, owner int, tenant string, t *v1.PixelTemplate) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		_, err := client.Call(ctx, cl, "deid template delete", func(ctx context.Context) (*v1.DeletePixelTemplateResponse, error) {
			return cl.Deid.DeletePixelTemplate(ctx, &v1.DeletePixelTemplateRequest{Tenant: tenant, Manufacturer: t.GetManufacturer(), Model: t.GetModel(),
				Rows: t.GetRows(), Columns: t.GetColumns(), SopClass: t.GetSopClass()})
		})
		if err != nil {
			return failMsg{err}
		}
		return actionDoneMsg{note: "the pixel template of " + t.GetManufacturer() + " " + t.GetModel() + " removed from tenant " + tenant}
	})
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
			return actionDoneMsg{note: what + r.GetJob().GetId() + " queued"}
		})
	})
}
