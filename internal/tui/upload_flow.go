// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/upload"
)

// This file is the way an upload starts: a form asks for the folder, the
// scan reads each file's header on this machine (nothing is sent), a plan
// says which studies go and which files are left out and why, and a choice
// of the receiver confirms it. The upload package does the work, the same
// the command runs, so the plan here is the one "nopacs upload --dry-run"
// prints.

// maxPlanRows bounds the rows of studies and of left-out files the plan
// draws: a folder of thousands of studies is counted whole, and the rest
// are named by their count.
const maxPlanRows = 200

// uploadPlaces are the places of an upload: the flow that sends a folder,
// and the list of the uploads that came in, each opening its review.
func uploadPlaces() []Place {
	writer := need{role: v1.Role_ROLE_WRITER}
	return []Place{
		{ID: "tenant/upload", Parent: "tenant", Words: "upload files", Title: "Upload files to {tenant}", Group: "Data in", Key: "U", Command: "nopacs upload {tenant} PATH",
			Topic: string(topicUpload), need: writer, jump: true,
			Methods: []string{"AccessService.WhoAmI", "ReceiverService.ListReceivers", "ReceptionService.ListReceptions", "QuarantineService.ListQuarantinedFiles",
				"QuarantineService.GetQuarantinedFile", "ReceptionService.GetReception"},
			Undo:  "cannot be undone here: what was archived is removed by a correction (nopacs correction delete TENANT SERIES)",
			about: "send DICOM files from a folder on this computer",
			open:  formOf(newUploadForm)},
		{ID: "tenant/uploads", Parent: "tenant", Words: "recent uploads", Title: "Recent uploads to {tenant}", Group: "Data in", Key: "V", Command: "nopacs reception list {tenant} --receiver RECEIVER",
			Topic: string(topicUpload), need: readerNeed, jump: true,
			Methods: []string{"ReceiverService.ListReceivers", "ReceptionService.ListReceptions", "ReceptionService.GetReception", "QuarantineService.ListQuarantinedFiles",
				"QuarantineService.GetQuarantinedFile"},
			about: "the receptions of the STOW-RS receivers, newest first",
			open:  byTenant(newRecentUploads)},
	}
}

// uploadVia makes the STOW-RS client an upload sends through and says who
// the caller is, by the program's own client unless a test set c.uploadVia.
func uploadVia(c *ctx, ctx context.Context, tenant string) (upload.Store, upload.Caller, error) {
	if c.uploadVia != nil {
		return c.uploadVia(ctx, tenant)
	}
	who, err := upload.Who(ctx, c.client)
	if err != nil {
		return nil, upload.Caller{}, err
	}
	store, err := upload.NewSTOW(c.client, tenant, upload.Labels{})
	if err != nil {
		return nil, upload.Caller{}, err
	}
	return store, who, nil
}

// uploadCommand is the command of the command line that does the same.
func uploadCommand(tenant, dir, receiver string, dry bool) string {
	cmd := "nopacs upload " + clean(tenant) + " " + clean(orWords(dir, "PATH"))
	if receiver != "" {
		cmd += " --receiver " + clean(receiver)
	}
	if dry {
		cmd += " --dry-run"
	}
	return cmd
}

// newUploadForm asks for the folder (or file) to upload, and checks it as
// it is typed.
func newUploadForm(c *ctx, tenant string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Upload files to " + clean(tenant),
		intro: []string{
			"An upload sends DICOM files from this computer to the tenant through a STOW-RS receiver that lists your key. The receiver de-identifies them, or archives them as they are, as it is set up to.",
			"First each file's header is read here and nothing is sent: the next screen shows the studies found and every file left out with its reason, and you choose the receiver there.",
		},
		fields:  []formField{{label: "Folder", hint: "a folder (read with its subfolders) or one file", in: field{}.set(".")}},
		verb:    "scan",
		refusal: true,
		topic:   topicUpload,
	}
	f.cmdOf = func(f formScreen) string { return uploadCommand(tenant, f.value(0), "", true) }
	f.typed = func(f formScreen) string { return pathWords(f.value(0)) }
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		dir := f.value(0)
		if dir == "" {
			return nil, fault.New(fault.Invalid, "say which folder to upload")
		}
		if _, err := os.Stat(dir); err != nil {
			return nil, fault.New(fault.Invalid, pathWords(dir))
		}
		return scanUpload(c, f.id, tenant, dir), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(uploadPlanMsg)
		if !ok {
			return nil, nil, false
		}
		return newUploadPlan(c, m), nil, true
	}
	return f
}

// pathWords says what a typed path is on this machine, the line under the
// form: a folder, a file and its size, or why it cannot be read.
func pathWords(p string) string {
	if p == "" {
		return ""
	}
	info, err := os.Stat(p)
	switch {
	case os.IsNotExist(err):
		return "nothing is at " + clean(p)
	case err != nil:
		return "cannot read " + clean(p) + ": " + clean(err.Error())
	case info.IsDir():
		return "a folder: every file in it and its subfolders is read"
	case info.Mode().IsRegular():
		return "one file of " + output.Human(info.Size())
	}
	return clean(p) + " is not a folder or a regular file"
}

// uploadPlanMsg is the scan's answer: the plan, the tenant's STOW-RS
// receivers, who the caller is and the client that sends.
type uploadPlanMsg struct {
	tenant, dir string
	plan        *upload.Plan
	receivers   []upload.Receiver
	who         upload.Caller
	store       upload.Store
}

// listed are the receivers that list the caller's key.
func (m uploadPlanMsg) listed() []upload.Receiver {
	var out []upload.Receiver
	for _, r := range m.receivers {
		if r.Listed {
			out = append(out, r)
		}
	}
	return out
}

// scanUpload asks who the caller is and the tenant's STOW-RS receivers, and
// scans the folder: headers only, nothing sent.
func scanUpload(c *ctx, owner int, tenant, dir string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		store, who, err := uploadVia(c, ctx, tenant)
		if err != nil {
			return failMsg{err}
		}
		receivers, err := upload.Receivers(ctx, cl, tenant, who.KeyID)
		if err != nil {
			return failMsg{err}
		}
		plan, err := upload.Scan(ctx, []string{dir}, upload.ScanOptions{})
		if err != nil {
			return failMsg{err}
		}
		return uploadPlanMsg{tenant: tenant, dir: dir, plan: plan, receivers: receivers, who: who, store: store}
	})
}

// studyRows are the plan's studies as table rows, the header first; never a
// patient's name or id.
func studyRows(studies []upload.Study) [][]string {
	rows := [][]string{{"DATE", "MODALITY", "DESCRIPTION", "SERIES", "FILES", "SIZE"}}
	for i, s := range studies {
		if i == maxPlanRows {
			break
		}
		rows = append(rows, []string{upload.StudyDate(s.Date), orWords(strings.Join(s.Modalities, ","), "-"), orWords(s.Description, "-"),
			itoa(int64(s.Series)), itoa(int64(len(s.Files))), output.Human(s.Bytes)})
	}
	return rows
}

// skippedLines are the files the scan left out, each with its reason.
func skippedLines(skipped []upload.Skip, inner int) []string {
	var out []string
	for i, k := range skipped {
		if i == maxPlanRows {
			out = append(out, fmt.Sprintf("and %d more", len(skipped)-i))
			break
		}
		words := k.Reason.Words()
		if k.Other != "" {
			words += " (" + clean(k.Other) + ")"
		}
		out = append(out, hangLines("- ", clean(k.Path)+": "+words, inner)...)
	}
	return out
}

// receiverLines say which receivers take the caller's key and what each
// does, or what an admin runs when none does.
func receiverLines(m uploadPlanMsg, inner int) []string {
	listed := m.listed()
	if m.who.KeyID == "" {
		return hangLines("", "This program is connected by the local socket, with no key, and a STOW-RS receiver takes requests by key only: connect with a key (nopacs context), then upload.", inner)
	}
	if len(listed) == 0 {
		return hangLines("", "No STOW-RS receiver of "+clean(m.tenant)+" lists your key "+clean(m.who.KeyID)+". An admin of the tenant makes one: "+upload.SetUpCommand(m.tenant, m.who.KeyID), inner)
	}
	var out []string
	for _, r := range listed {
		state := "takes requests"
		if !r.Enabled {
			state = "disabled"
		} else if !r.Up {
			state = "not up"
		}
		out = append(out, hangLines("- ", clean(r.Name)+": "+r.Deidentification()+", into "+clean(r.Storage)+"; "+state, inner)...)
	}
	return out
}

// newUploadPlan shows what the scan found and offers the upload: the
// studies, the files left out, and the receivers that take the key.
func newUploadPlan(c *ctx, m uploadPlanMsg) screen {
	d := detailScreen{
		base:      base{c.newID()},
		heading:   "Upload plan for " + clean(m.tenant),
		ref:       m,
		crumbText: "plan",
		cmd:       uploadCommand(m.tenant, m.dir, "", true),
		topic:     topicUpload,
	}
	d.panels = func(c *ctx, ref any) []panelSpec {
		m, _ := ref.(uploadPlanMsg)
		p := m.plan
		v := planView{
			heading: "What will be sent from " + m.dir,
			counts:  []planCount{{"Studies", int64(len(p.Studies)), ""}, {"Files", int64(p.Files()), "files"}, {"Left out", int64(len(p.Skipped)), "files"}},
			bytes:   p.Bytes(), hasBytes: true,
		}
		if len(p.Studies) > 0 {
			v.sample = studyRows(p.Studies)
		}
		if n := len(p.Studies) - maxPlanRows; n > 0 {
			v.notes = append(v.notes, plural(n, "more study")+" are sent and not listed here.")
		}
		v.notes = append(v.notes, "Patient names and ids are never shown here: a study is named by its date, modality and description.")
		specs := []panelSpec{{title: "What will be sent", wide: true, lines: func(inner int) []string { return planLines(c.st, v, inner) }}}
		specs = append(specs, panelSpec{title: "Receivers that take your key", wide: true, lines: func(inner int) []string { return receiverLines(m, inner) }})
		if len(p.Skipped) > 0 {
			specs = append(specs, panelSpec{title: "Left out (not sent)", wide: true, lines: func(inner int) []string { return skippedLines(p.Skipped, inner) }})
		}
		return specs
	}
	d.actions = []action{{key: "U", help: "upload", group: "Data in", need: v1.Role_ROLE_WRITER, do: func(c *ctx, self screen, ref any) tea.Cmd {
		m, _ := ref.(uploadPlanMsg)
		if m.plan.Files() == 0 {
			return say("no DICOM file to upload in " + clean(m.dir))
		}
		if len(m.listed()) == 0 {
			// The refusal goes to the bottom line as a call's error does.
			_, err := upload.Choose(m.receivers, "", m.tenant, m.who)
			return c.call(self.sid(), func(context.Context) tea.Msg { return failMsg{err} })
		}
		return push(newUploadConfirm(c, m), nil)
	}}}
	if m.who.KeyID == "" {
		// No receiver takes the local socket's requests, as the panel says:
		// offering the upload would only refuse it.
		d.actions = nil
	}
	d.actions = allowed(c, m.tenant, d.actions)
	return d
}

// newUploadConfirm asks which receiver the upload goes through, the only
// one picked already, and starts it: the plan's files are then sent.
func newUploadConfirm(c *ctx, m uploadPlanMsg) screen {
	listed := m.listed()
	items := make([]pickItem, len(listed))
	for i, r := range listed {
		items[i] = pickItem{word: r.Name, desc: r.Deidentification() + ", into the storage " + r.Storage}
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Upload " + plural(m.plan.Files(), "file") + " to " + clean(m.tenant),
		intro: []string{
			fmt.Sprintf("%s in %s (%s) go to the receiver chosen below, two requests at a time. The next screen follows each study until the archive has decided about it.", plural(m.plan.Files(), "file"), plural(len(m.plan.Studies), "study"), output.Human(m.plan.Bytes())),
			"Leaving that screen stops the upload: the request in flight finishes, what was sent stays, and the same upload again sends only what is missing (the rest comes back as duplicates).",
		},
		fields: []formField{pickerField("Receiver", "the receivers that list your key", "receiver", items, "")},
		verb:   "upload",
		topic:  topicUpload,
	}
	for _, r := range listed {
		f.intro = append(f.intro, r.Name+": "+r.Deidentification()+", into the storage "+r.Storage+".")
	}
	f.cmdOf = func(f formScreen) string {
		name := ""
		if len(listed) > 1 {
			name = f.value(0)
		}
		return uploadCommand(m.tenant, m.dir, name, false)
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		rc, err := upload.Choose(m.receivers, f.value(0), m.tenant, m.who)
		if err != nil {
			return nil, err
		}
		// The plan screen keeps the scan's plan: the receiver's cut is made
		// on a copy, so going back to choose another starts from it whole.
		fitted := m
		fitted.plan = m.plan.Clone()
		fitted.plan.Fit(rc.FileBound())
		if fitted.plan.Files() == 0 {
			return nil, fault.New(fault.Invalid, "every file is larger than the receiver "+rc.Name+" takes")
		}
		s, cmd := newUploadLive(c, fitted, rc)
		return func() tea.Msg { return replaceMsg{s: s, cmd: cmd} }, nil
	}
	return f
}
