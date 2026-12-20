// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the import jobs: starting one from an import receiver, and
// the two lists an ended or running import job answers, its files that did not
// reach the archive and its units, each folder with its counts.

// The labels of the import form's fields.
const (
	lblImportReceiver = "Receiver"
	lblImportPath     = "Folder"
	lblImportMap      = "Map file"
	lblImportRetain   = "Retention start"
)

// importJobCommand is the command that makes the same job.
func importJobCommand(tenant, receiver string) string {
	return "nopacs job import " + clean(tenant) + " " + orWords(clean(receiver), "RECEIVER") + " [PATH] [--map-file PATH] [--retention-start DATE]"
}

// newImportFlow reads the tenant's import receivers, then opens the form that
// starts an import job. first, when not empty, is the receiver the person came
// from.
func newImportFlow(c *ctx, tenant, first string) tea.Cmd {
	return withChoices(c, tenant, "Import files into "+clean(tenant), importJobCommand(tenant, first), choiceWant{importReceivers: true},
		func(c *ctx, set choiceSet) screen { return newImportForm(c, tenant, first, set) })
}

// newImportForm asks which import receiver reads which folder under its root.
// The server reads nothing it is not allowed to: the root is one the
// installation names and allots to the tenant, the folder is opened under it
// without following a link, and a folder another queued or running job of the
// receiver overlaps is refused; its words show on the form.
func newImportForm(c *ctx, tenant, first string, set choiceSet) screen {
	items := make([]pickItem, 0, len(set.importReceivers))
	for _, ic := range set.importReceivers {
		items = append(items, pickItem{word: ic.name, desc: "root " + ic.root})
	}
	receiver := pickerField(lblImportReceiver, "the import receiver that reads the folder", "import receiver", items, first)
	if len(items) == 0 {
		receiver = emptyChoice(lblImportReceiver, "the tenant has no import receiver: add one first (a on the nodes, then an import)")
	}
	fields := []formField{
		receiver,
		{label: lblImportPath, hint: "the folder to read, under the receiver's root, such as proj1/sess-0017; empty: the whole root"},
		{label: lblImportMap, hint: "optional: a CSV under the root that maps source labels, by its path under the root"},
	}
	// The time retention counts from decides when studies fall due: an admin's.
	if c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN) {
		fields = append(fields, formField{label: lblImportRetain, hint: "optional, admin only: the date the old archive archived it, such as 2019-03-01", kind: kindDayOrTime})
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Import files into " + clean(tenant),
		intro: []string{
			"The server reads the folder under the receiver's root and hands each DICOM file in it to the receiver, which archives it as any receiver does. Nothing in the folder is written, moved or deleted. A file that is not DICOM, or outside the receiver's layout, is skipped and listed.",
			"A folder can name a person, so only an operator on the tenant sees it. A receiver that is switched off keeps the job waiting until it is switched on.",
			"The folder is on the server's machine. Files on your own computer go in by \"upload files\" on the tenant's screen (nopacs upload).",
		},
		fields:  fields,
		verb:    "import",
		refusal: true,
		cmd:     importJobCommand(tenant, first),
		topic:   topicJobs,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if len(set.importReceivers) == 0 {
			return nil, fault.New(fault.Precondition, "the tenant has no import receiver: add one first")
		}
		if f.valueOf(lblImportReceiver) == "" {
			return nil, fault.New(fault.Invalid, "pick the import receiver")
		}
		ij := &v1.ImportJob{Receiver: f.valueOf(lblImportReceiver), Path: f.valueOf(lblImportPath), MapFile: f.valueOf(lblImportMap)}
		if v := f.valueOf(lblImportRetain); v != "" {
			t, err := retentionStartTime(v, c.loc)
			if err != nil {
				return nil, err
			}
			ij.RetentionStart = timestamppb.New(t)
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "job import", func(ctx context.Context) (*v1.CreateJobResponse, error) {
				return cl.Jobs.CreateJob(ctx, &v1.CreateJobRequest{Tenant: tenant, Kind: &v1.CreateJobRequest_ImportJob{ImportJob: ij}})
			})
			return answer(res, err, func(r *v1.CreateJobResponse) tea.Msg {
				return importStartedMsg{job: r.GetJob().GetId(), receiver: ij.GetReceiver()}
			})
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(importStartedMsg)
		if !ok {
			return f, nil, false
		}
		js, cmd := newJobDetail(c, tenant, m.job)
		return f, tea.Batch(func() tea.Msg { return replaceMsg{s: js, cmd: cmd} }, say("job "+m.job+" imports into receiver "+clean(m.receiver))), true
	}
	return f
}

// importStartedMsg is the answer of an import job made.
type importStartedMsg struct{ job, receiver string }

// retentionStartTime reads a retention start typed in a form: a date, in the
// zone times are shown in, or a time with its offset.
func retentionStartTime(text string, loc *time.Location) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, text); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", text, loc); err == nil {
		return t, nil
	}
	return time.Time{}, fault.New(fault.Invalid, "the retention start is a date such as 2019-03-01, or a time with its offset such as 2019-03-01T09:30:00+03:00")
}

// importActions are the keys of an import job's screen: its files and its
// units. They show folders and paths, which can name a person, so they are the
// operator's, as the server asks, and never a masked key's: a path is an
// original value.
func importActions(tenant string) []action {
	return []action{
		{key: "i", help: "files", group: "Open", need: v1.Role_ROLE_OPERATOR, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			j, _ := ref.(*v1.Job)
			s, cmd := newImportFiles(c, tenant, j.GetId(), "")
			return push(s, cmd)
		}},
		{key: "n", help: "units", group: "Open", need: v1.Role_ROLE_OPERATOR, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			j, _ := ref.(*v1.Job)
			s, cmd := newImportUnits(c, tenant, j.GetId())
			return push(s, cmd)
		}},
	}
}

// importFileWhy words why a file is listed: its kind and, for a skip or a hold,
// the code or the reason.
func importFileWhy(f *v1.ImportFile) string {
	why := correctionWord(f.GetKind().String(), "IMPORT_FILE_KIND_")
	switch f.GetKind() {
	case v1.ImportFileKind_IMPORT_FILE_KIND_SKIPPED:
		why += ": " + correctionWord(f.GetSkipCode().String(), "IMPORT_SKIP_CODE_")
	case v1.ImportFileKind_IMPORT_FILE_KIND_QUARANTINED:
		why += ": " + correctionWord(f.GetQuarantineReason().String(), "QUARANTINE_REASON_")
	}
	return why
}

// newImportFiles makes the list of the files of an import job that did not
// reach the archive, in the order of the walk, of one unit when one is named.
func newImportFiles(c *ctx, tenant, id, unit string) (screen, tea.Cmd) {
	heading := "Files of import " + clean(id)
	if unit != "" {
		heading += " in unit " + clean(unit)
	}
	l := newList(c, topicJobs, heading, []column{{"PATH", 10, 60}, {"WHY", 8, 34}, {"DETAIL", 8, 40}, {"RECORD", 6, 26}, {"UNIT", 4, 26}, {"SIZE", 4, 10}, {"TIME", 8, 19}},
		"no file was left out: every file found reached the archive or is still being handed in")
	l.crumbText = "files"
	l.cmd = "nopacs job files " + clean(tenant) + " " + clean(id) + " [--kind KIND] [--unit ID]"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return importFilesPage(c, l.id, l.gen, token, tenant, id, unit)
	}
	l.paneRows, l.pane = 5, importFilePane
	nl, cmd := l.start(c)
	return nl, cmd
}

// importFilesPage asks for one page of an import job's files.
func importFilesPage(c *ctx, owner, gen int, token, tenant, id, unit string) tea.Cmd {
	cl, loc := c.client, c.loc
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "job files", func(ctx context.Context) (*v1.ListImportFilesResponse, error) {
			return cl.Jobs.ListImportFiles(ctx, &v1.ListImportFilesRequest{Tenant: tenant, Id: id, Unit: unit, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListImportFilesResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetFiles()))
			for _, f := range r.GetFiles() {
				record := f.GetQuarantinedFile()
				if record == "" {
					record = f.GetReception()
				}
				rows = append(rows, row{cells: []string{f.GetPath(), importFileWhy(f), output.Dash(f.GetDetail()), output.Dash(record), f.GetUnit(),
					output.Human(f.GetSizeBytes()), listTime(f.GetTime(), loc)}, ref: f})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// importFilePane says under the table what the selected file's record is and
// where to go on with it.
func importFilePane(c *ctx, l listScreen, sel *row) []string {
	if sel == nil {
		return nil
	}
	f, _ := sel.ref.(*v1.ImportFile)
	ps := []pair{{"Path", f.GetPath()}, {"Why", importFileWhy(f)}, {"Detail", f.GetDetail()}}
	switch {
	case f.GetQuarantinedFile() != "":
		ps = append(ps, pair{"Next", "the file is held as " + f.GetQuarantinedFile() + ": choose quarantine on the tenant to open it"})
	case f.GetReception() != "":
		ps = append(ps, pair{"Next", "its reception is " + f.GetReception() + ": a failed one is retried from the receptions"})
	}
	return paneCard(c, l.paneRoom(c), "File", ps)
}

// newImportUnits makes the list of an import job's units, in the order of the
// walk: the listing unit and one per folder at the receiver's unit depth, with
// what became of the files of each, so the job's counts can be checked folder
// by folder.
func newImportUnits(c *ctx, tenant, id string) (screen, tea.Cmd) {
	l := newList(c, topicJobs, "Units of import "+clean(id), []column{{"UNIT", 6, 26}, {"FOLDER", 8, 44}, {"STATE", 5, 10}, {"FOUND", 5, 8},
		{"SKIPPED", 7, 8}, {"HANDED IN", 9, 9}, {"ARCHIVED", 8, 9}, {"HELD", 4, 6}, {"PROCESSING", 10, 10}, {"REASON", 6, 40}},
		"the job has no unit yet: its walk has not started")
	l.crumbText = "units"
	l.cmd = "nopacs job units " + clean(tenant) + " " + clean(id) + " [--state STATE]"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return importUnitsPage(c, l.id, l.gen, token, tenant, id)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		u, _ := r.ref.(*v1.ImportUnit)
		s, cmd := newImportFiles(c, tenant, id, u.GetId())
		return push(s, cmd)
	}
	l.openWhat = "its files"
	nl, cmd := l.start(c)
	return nl, cmd
}

// importUnitsPage asks for one page of an import job's units.
func importUnitsPage(c *ctx, owner, gen int, token, tenant, id string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "job units", func(ctx context.Context) (*v1.ListImportUnitsResponse, error) {
			return cl.Jobs.ListImportUnits(ctx, &v1.ListImportUnitsRequest{Tenant: tenant, Id: id, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListImportUnitsResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetUnits()))
			for _, u := range r.GetUnits() {
				cn := u.GetCounts()
				var skipped, held int64
				for _, s := range cn.GetSkipped() {
					skipped += s.GetCount()
				}
				for _, q := range cn.GetQuarantined() {
					held += q.GetCount()
				}
				folder := strings.TrimSpace(u.GetFolder())
				if folder == "" {
					folder = "(root)"
				}
				rows = append(rows, row{cells: []string{u.GetId(), folder, correctionWord(u.GetState().String(), "IMPORT_UNIT_STATE_"),
					strconv.FormatInt(cn.GetFound(), 10), strconv.FormatInt(skipped, 10), strconv.FormatInt(cn.GetHandedIn(), 10),
					strconv.FormatInt(cn.GetArchived()+cn.GetAlreadyHeld(), 10), strconv.FormatInt(held, 10), strconv.FormatInt(cn.GetProcessing(), 10),
					output.Dash(u.GetReason())}, ref: u})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}
