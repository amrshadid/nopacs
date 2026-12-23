// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the way a download starts: a form asks for the directory, the
// listing of what the set holds is read (no file's bytes), a plan says what
// will be fetched, and only the person's choice there starts the bytes. The
// same download package the command uses does both, so the plan the program
// shows is the plan "nopacs dataset download --plan" prints.

// maxInlineRefs is how many references the command shown on a download lists
// before it names a file of them instead, which the plan offers to write: a
// longer command is no longer one a person can read or paste.
const maxInlineRefs = 6

// downloadSet is what a download is asked for: the references, and the
// exclusions that take parts out of them, each as its labels.
type downloadSet struct {
	tenant         string
	refs, excludes [][]string
}

// options are the download package's options for the set, into a directory.
func (s downloadSet) options(c *ctx, dir string) download.Options {
	return download.Options{Client: c.client, Tenant: s.tenant, Refs: s.refs, Exclude: s.excludes, Dir: dir, SelectionPath: selectionFile(dir)}
}

// selectionFile is the file beside a download's directory that records which
// files are whole, so a second download into the same directory skips them
// without reading them again.
func selectionFile(dir string) string { return filepath.Clean(dir) + ".selection.json" }

// refText writes a reference as patient[/study[/series[/instance]]].
func refText(ref []string) string { return strings.Join(ref, "/") }

// downloadCommand is the command of the command line that does the same: the
// references, each exclusion, the directory, and --plan at the plan's step.
// Past maxInlineRefs references it names a file of them, which is what the
// plan offers to write, rather than a line nobody could paste.
func downloadCommand(set downloadSet, dir string, plan bool, selection bool) string {
	var b strings.Builder
	b.WriteString("nopacs dataset download " + clean(set.tenant))
	if len(set.refs)+len(set.excludes) > maxInlineRefs {
		b.WriteString(" --refs-file REFS")
	} else {
		for _, r := range set.refs {
			b.WriteString(" " + clean(refText(r)))
		}
		for _, r := range set.excludes {
			b.WriteString(" --exclude " + clean(refText(r)))
		}
	}
	if dir == "" {
		dir = "DIR"
	}
	b.WriteString(" --out " + clean(dir))
	if plan {
		b.WriteString(" --plan")
	}
	if selection {
		b.WriteString(" --selection " + clean(selectionFile(dir)))
	}
	return b.String()
}

// checkRefs refuses a reference whose parts are not labels, before anything
// is asked of the server.
func checkRefs(refs ...[]string) error {
	for _, r := range refs {
		for _, p := range r {
			if err := label.Check(p); err != nil {
				return fault.New(fault.Invalid, "not a label: "+p)
			}
		}
	}
	return nil
}

// downloadForm is the form that asks for a directory and goes on to the plan
// of the set setOf makes from what the form holds.
func downloadForm(c *ctx, heading string, fields []formField, setOf func(c *ctx, f formScreen) downloadSet) formScreen {
	f := formScreen{
		base:    base{c.newID()},
		heading: heading,
		intro: []string{
			"The files are written to <directory>/<patient>/<study>/<series>/<instance>.dcm, each checked against its SHA-256 as it arrives.",
			downloadWhat(c) + " The next screen says how many files and bytes that is, and nothing is fetched until you choose it there.",
		},
		fields:  fields,
		verb:    "plan",
		refusal: true,
		topic:   topicDownload,
	}
	f.cmdOf = func(f formScreen) string {
		return downloadCommand(setOf(c, f), f.value(0), false, false)
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		dir := f.value(0)
		if dir == "" {
			return nil, fault.New(fault.Invalid, "say which directory to download into")
		}
		set := setOf(c, f)
		if len(set.refs) == 0 {
			return nil, fault.New(fault.Invalid, "name what to download: mark rows with space, or open the download from a row")
		}
		if err := checkRefs(append(append([][]string{}, set.refs...), set.excludes...)...); err != nil {
			return nil, err
		}
		return planDownload(c, f.id, set, dir), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(downloadPlanMsg)
		if !ok {
			return nil, nil, false
		}
		return newDownloadPlan(c, m), nil, true
	}
	return f
}

// downloadWhat says what the files hold for this caller: the archive keeps
// each file as its receiver left it, de-identified or as the sender sent it,
// and a masked key is given only what is de-identified.
func downloadWhat(c *ctx) string {
	if c.acc.maskedKey() {
		return "Your key is masked: you receive the de-identified files, and a series archived as received, which holds what the sender sent, is refused."
	}
	return "They hold what the archive keeps: de-identified where the receiver de-identified them, and as the sender sent them, identifying data included, where it archived as received."
}

// directoryField is the form's first field: where the files go.
func directoryField() formField {
	return formField{label: "Directory", hint: "where the files go; made when missing", in: field{}.set("./nopacs-download")}
}

// newDownloadForm asks for the directory to download what a row stands for
// into; ref says the patient, then the study, series and instance when they
// apply. The rows marked elsewhere may go along, with the exclusions marked
// inside them.
func newDownloadForm(c *ctx, tenant string, ref []string) screen {
	target := refText(ref)
	fields := []formField{directoryField()}
	if others := othersMarked(c, tenant, target); others > 0 {
		fields = append(fields, markedChoice(others, "downloaded in the same run, a file named twice fetched once"))
	}
	setOf := func(c *ctx, f formScreen) downloadSet {
		set := downloadSet{tenant: tenant, refs: [][]string{ref}}
		if f.index(lblMarkedToo) >= 0 && markedWanted(f) {
			refs, excludes := c.marked.refsOf(tenant)
			for _, r := range refs {
				if refText(r) != target {
					set.refs = append(set.refs, r)
				}
			}
			// An exclusion that overlaps the row asked for is the selection's
			// business, not this row's: the row is downloaded whole.
			for _, ex := range excludes {
				if t := refText(ex); !within(t, target) && !within(target, t) {
					set.excludes = append(set.excludes, ex)
				}
			}
		}
		return set
	}
	return downloadForm(c, "Download "+clean(target), fields, setOf)
}

// newSelectionDownloadForm asks for the directory to download the tenant's
// selection into: its references, less its exclusions.
func newSelectionDownloadForm(c *ctx, tenant string) screen {
	setOf := func(c *ctx, _ formScreen) downloadSet {
		refs, excludes := c.marked.refsOf(tenant)
		return downloadSet{tenant: tenant, refs: refs, excludes: excludes}
	}
	return downloadForm(c, "Download the selection of "+clean(tenant), []formField{directoryField()}, setOf)
}

// downloadPlanMsg is the answer of the listing a download plans from: what
// the set holds, with the set and the directory it was made for.
type downloadPlanMsg struct {
	set  downloadSet
	dir  string
	plan download.Plan
}

// planDownload reads the listing of the set (announcements only: the server
// sends no file's bytes) and answers what it holds. It makes no directory and
// writes nothing.
func planDownload(c *ctx, owner int, set downloadSet, dir string) tea.Cmd {
	opts := set.options(c, dir)
	opts.PlanOnly = true
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := download.Run(ctx, opts)
		if err != nil {
			return failMsg{err}
		}
		return downloadPlanMsg{set: set, dir: dir, plan: res.Plan}
	})
}

// downloadPlanView is the plan as the plan panel draws it.
func downloadPlanView(m downloadPlanMsg) planView {
	p := m.plan
	v := planView{
		heading: "Download to " + m.dir,
		counts:  []planCount{{"Patients", p.Patients, ""}, {"Studies", p.Studies, ""}, {"Series", p.Series, ""}, {"Files", p.Files, "files"}},
		bytes:   p.Bytes, hasBytes: true,
	}
	if p.ExcludedFiles > 0 {
		v.counts = append(v.counts, planCount{"Excluded", p.ExcludedFiles, "files"})
	}
	if p.WholeFiles > 0 {
		v.counts = append(v.counts, planCount{"Already whole", p.WholeFiles, "files"})
	}
	v.counts = append(v.counts, planCount{"To fetch", p.Files - p.WholeFiles, "files"})
	if p.ExcludedFiles > 0 {
		v.notes = append(v.notes, plural(int(p.ExcludedFiles), "file")+" ("+output.Human(p.ExcludedBytes)+") are named by the references and left out by an exclusion.")
	}
	for _, ex := range p.Unmatched {
		v.notes = append(v.notes, "The exclusion "+clean(ex)+" took nothing out of the set: check its labels.")
	}
	if p.WholeFiles > 0 {
		v.notes = append(v.notes, plural(int(p.WholeFiles), "file")+" ("+output.Human(p.WholeBytes)+") are already whole in "+clean(m.dir)+" and are not fetched again: the download continues where an earlier one stopped, through "+clean(selectionFile(m.dir))+".")
	}
	v.notes = append(v.notes, "The files are written to "+clean(m.dir)+"/<patient>/<study>/<series>/<instance>.dcm, each checked against its SHA-256 as it arrives.")
	return v
}

// newDownloadPlan shows what a download will fetch and asks what to do: go
// on, change the selection, write the references to a file, or leave (esc),
// which has fetched nothing.
func newDownloadPlan(c *ctx, m downloadPlanMsg) screen {
	tenant := m.set.tenant
	d := detailScreen{
		base:      base{c.newID()},
		heading:   "Download plan for " + clean(tenant),
		ref:       m,
		crumbText: "plan",
		cmd:       downloadCommand(m.set, m.dir, true, false),
		topic:     topicDownload,
		purpose:   "What the download will fetch, counted from the server's listing. Nothing has been fetched yet: choose download below to fetch it, change the selection, or write the references to a file; esc leaves with nothing fetched.",
	}
	d.panels = func(c *ctx, ref any) []panelSpec {
		m, _ := ref.(downloadPlanMsg)
		return []panelSpec{{title: "What will be fetched", wide: true, lines: func(inner int) []string {
			return planLines(c.st, downloadPlanView(m), inner)
		}}}
	}
	d.actions = []action{
		{key: "D", help: "download", group: "Data out", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newDownloadRun(c, m.set, m.dir)
			return func() tea.Msg { return replaceMsg{s: s, cmd: cmd} }
		}},
		{key: "s", help: "change the selection", group: "Open", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			ns, cmd := newSelectionScreen(c, tenant)
			return push(ns, cmd)
		}},
		{key: "w", help: "write the references to a file", group: "Open", plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newRefsFileForm(c, m.set), nil)
		}},
	}
	return d
}

// newRefsFileForm asks for a file to write the set's references to, one a
// line and "!" before an exclusion: what "dataset download --refs-file" reads.
// It never replaces a file, and a masked key is given no list that names
// instances.
func newRefsFileForm(c *ctx, set downloadSet) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Write the references of the download",
		intro: []string{
			"One reference a line, patient[/study[/series[/instance]]], and a line that starts with ! takes that part out. The command reads it with --refs-file, so a long selection is one line to run again.",
			"The file is made for you alone (readable by you only) and is never written over a file that exists.",
		},
		fields:  []formField{{label: "File", hint: "a path that does not exist yet", in: field{}.set("./nopacs-refs.txt")}},
		verb:    "write",
		refusal: true,
		topic:   topicDownload,
	}
	f.cmdOf = func(f formScreen) string {
		return "nopacs dataset download " + clean(set.tenant) + " --refs-file " + clean(orWords(f.value(0), "FILE")) + " --out DIR --plan"
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		path := f.value(0)
		if path == "" {
			return nil, fault.New(fault.Invalid, "say which file to write")
		}
		if c.acc.maskedKey() {
			for _, r := range set.refs {
				if len(r) > 3 {
					return nil, fault.New(fault.Denied, "a key that sees no original values is given no list that names instances: download by series")
				}
			}
		}
		var b strings.Builder
		for _, r := range set.refs {
			b.WriteString(refText(r) + "\n")
		}
		for _, r := range set.excludes {
			b.WriteString("!" + refText(r) + "\n")
		}
		if err := writeNewFile(path, b.String()); err != nil {
			return nil, err
		}
		// The note that only its owner reads the file comes first and the path is
		// shortened in its middle, so the status line, which cuts at its end,
		// keeps what matters.
		head := "wrote " + plural(len(set.refs)+len(set.excludes), "reference") + " (readable by you only) to "
		tail := ": nopacs dataset download " + clean(set.tenant) + " --refs-file " + clean(path) + " --out DIR"
		note := head + midTrunc(clean(path), max(c.w/2-width(head), 16)) + tail
		return func() tea.Msg { return backMsg{note: note} }, nil
	}
	return f
}

// writeNewFile writes text to a file only the caller can read (on Windows
// too: newfile sets the file's access list itself) and only when the file
// does not exist yet.
func writeNewFile(path, text string) error {
	if _, err := os.Lstat(path); err == nil {
		return fault.New(fault.Conflict, clean(path)+" exists: name a file that does not, so nothing is written over")
	}
	return newfile.Write(path, "list", func(w io.Writer) error {
		_, err := io.WriteString(w, text)
		return err
	})
}

// downloadTitle is a set's title: the first, and how many
// more.
func downloadTitle(set downloadSet) string {
	t := "Download " + clean(refText(set.refs[0]))
	if n := len(set.refs) - 1; n > 0 {
		t += " and " + plural(n, "more target")
	}
	return t
}
