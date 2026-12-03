package tui

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// patientsPage asks for one page of a tenant's patients, newest first.
func patientsPage(c *ctx, owner, gen int, token, tenant string, order v1.CatalogOrder) tea.Cmd {
	cl, loc := c.client, c.loc
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "catalog patients", func(ctx context.Context) (*v1.ListPatientsResponse, error) {
			return cl.Catalog.ListPatients(ctx, &v1.ListPatientsRequest{Tenant: tenant, PageSize: pageSize, PageToken: token, Order: order})
		})
		return answer(res, err, func(r *v1.ListPatientsResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetPatients()))
			for _, s := range r.GetPatients() {
				rows = append(rows, row{cells: []string{s.GetLabel(), num(s.GetStudyCount()), num(s.GetInstanceCount()), output.Human(s.GetSizeBytes()), listDate(s.GetArchiveTime(), loc, "-"), listDate(s.GetUpdateTime(), loc, "-")}, ref: s})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// studiesPage asks for one page of a patient's studies, newest first.
func studiesPage(c *ctx, owner, gen int, token, tenant, patient string, order v1.CatalogOrder) tea.Cmd {
	cl, loc := c.client, c.loc
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "catalog studies", func(ctx context.Context) (*v1.ListStudiesResponse, error) {
			return cl.Catalog.ListStudies(ctx, &v1.ListStudiesRequest{Tenant: tenant, PatientLabel: patient, PageSize: pageSize, PageToken: token, Order: order})
		})
		return answer(res, err, func(r *v1.ListStudiesResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetStudies()))
			for _, s := range r.GetStudies() {
				mods := ""
				for i, m := range s.GetModalities() {
					if i > 0 {
						mods += ","
					}
					mods += m
				}
				rows = append(rows, row{cells: []string{s.GetLabel(), output.Value(s.GetValuesWithheld(), s.GetStudyDate()), output.Value(s.GetValuesWithheld(), mods), num(s.GetSeriesCount()), num(s.GetInstanceCount()), output.Human(s.GetSizeBytes()), listDate(s.GetArchiveTime(), loc, "-")}, ref: s})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// seriesPage asks for one page of a study's series, newest first.
func seriesPage(c *ctx, owner, gen int, token, tenant, patient, study string) tea.Cmd {
	cl, loc := c.client, c.loc
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "catalog series", func(ctx context.Context) (*v1.ListSeriesResponse, error) {
			return cl.Catalog.ListSeries(ctx, &v1.ListSeriesRequest{Tenant: tenant, PatientLabel: patient, StudyLabel: study, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListSeriesResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetSeries()))
			for _, s := range r.GetSeries() {
				rows = append(rows, row{cells: []string{s.GetLabel(), output.Value(s.GetValuesWithheld(), s.GetModality()), seriesText(s), output.Value(s.GetValuesWithheld(), s.GetSeriesDescription()), num(s.GetInstanceCount()), output.Human(s.GetSizeBytes()), listDate(s.GetArchiveTime(), loc, "-")}, ref: s})
			}
			if token == "" && r.GetNextPageToken() == "" {
				sortSeries(rows)
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// seriesText is a series' Series Number, or a dash when it has none.
func seriesText(s *v1.Series) string {
	if s.GetValuesWithheld() {
		return output.WithheldText
	}
	if s.SeriesNumber == nil {
		return "-"
	}
	return strconv.Itoa(int(s.GetSeriesNumber()))
}

// getSeries fetches one series again.
func getSeries(c *ctx, owner int, tenant string, s *v1.Series) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "series show", func(ctx context.Context) (*v1.GetSeriesResponse, error) {
			return cl.Catalog.GetSeries(ctx, &v1.GetSeriesRequest{Tenant: tenant, PatientLabel: s.GetPatientLabel(), StudyLabel: s.GetStudyLabel(), SeriesLabel: s.GetLabel()})
		})
		return answer(res, err, func(r *v1.GetSeriesResponse) tea.Msg { return detailMsg{ref: r.GetSeries()} })
	})
}

// metadataPage asks for one page of a series' instance headers, by instance id.
func metadataPage(c *ctx, owner, gen int, token, tenant string, s *v1.Series) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "series show", func(ctx context.Context) (*v1.GetSeriesMetadataResponse, error) {
			return cl.Metadata.GetSeriesMetadata(ctx, &v1.GetSeriesMetadataRequest{
				Tenant: tenant, PatientLabel: s.GetPatientLabel(), StudyLabel: s.GetStudyLabel(), SeriesLabel: s.GetLabel(), PageSize: pageSize, PageToken: token,
			})
		})
		return answer(res, err, func(r *v1.GetSeriesMetadataResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetInstances()))
			for _, in := range r.GetInstances() {
				number, class := instanceFacts(in)
				rows = append(rows, row{cells: []string{number, class, uidName(in.GetTransferSyntaxUid()), headerState(in), sizeText(in.GetSizeBytes()), in.GetInstanceId()}, ref: in})
			}
			if token == "" && r.GetNextPageToken() == "" {
				sortInstances(rows)
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// headerState says in a word whether an instance's header is whole.
func headerState(in *v1.InstanceMetadata) string {
	switch {
	case in.GetJsonTooLarge():
		return "too large"
	case in.GetBulkDataOmitted():
		return "no bulk data"
	}
	return "whole"
}

// downloadDoneMsg is the end of a download: what it did, or why it stopped.
type downloadDoneMsg struct {
	res *download.Result
	err error
}

// dlState is how far a download is, shared between the call that runs it and
// the screen that draws it. The call writes it from its own goroutine, so it
// has its own lock.
type dlState struct {
	mu sync.Mutex
	p  download.Progress
}

// set records the progress.
func (s *dlState) set(p download.Progress) {
	s.mu.Lock()
	s.p = p
	s.mu.Unlock()
}

// get reads the progress.
func (s *dlState) get() download.Progress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.p
}

// runDownload starts a download of one or more targets, one after the other
// into the same directory, in a call the screen follows rather than waits for:
// it may take hours, and leaving the screen stops it, keeping the files that
// are whole. It has no deadline of its own. The counts of the targets done
// stay in the progress, so it reads as one download; a target that stops it
// is named, and the targets after it are not started.
func runDownload(c *ctx, owner int, tenant string, refs [][]string, dir string, st *dlState, failed func(string)) tea.Cmd {
	cl := c.client
	return c.follow(owner, func(ctx context.Context) tea.Msg {
		var total download.Result
		for i, ref := range refs {
			done := total
			res, err := download.Run(ctx, download.Options{Client: cl, Tenant: tenant, Ref: ref, Dir: dir, OnFailure: failed, OnProgress: func(p download.Progress) {
				p.Files += done.Files
				p.Skipped += done.Skipped
				p.Bytes += done.Bytes
				st.set(p)
			}})
			if res != nil {
				total.Files += res.Files
				total.Skipped += res.Skipped
				total.Resumed += res.Resumed
				total.Bytes += res.Bytes
				total.Total += res.Total
				total.Failures = append(total.Failures, res.Failures...)
				total.Elapsed += res.Elapsed
			}
			if err != nil {
				if len(refs) > 1 {
					err = fault.New(fault.KindOf(err), "target "+strconv.Itoa(i+1)+" of "+strconv.Itoa(len(refs))+" ("+strings.Join(ref, "/")+") stopped it: "+fault.Message(err))
				}
				return downloadDoneMsg{res: &total, err: err}
			}
		}
		return downloadDoneMsg{res: &total}
	})
}

// downloadTick is how often a running download is drawn again.
const downloadTick = time.Second
