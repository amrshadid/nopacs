// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/profiledoc"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the editing of a version's document in the person's own
// editor ($VISUAL, else $EDITOR), as `nopacs profile edit` does it: the
// document is written to a file readable by its owner alone, in a directory
// made for it, the terminal is handed to the editor and given back when it
// ends, and the file is read within a document's bound and removed at once.
// What was written is checked by the server; problems are shown with the
// way to edit again, and a document the server takes goes to the comparison
// and the note the rules editor ends with.

// noEditorWords say how to set an editor when none is set.
const noEditorWords = "no editor is set: set VISUAL or EDITOR to the editor to open, such as EDITOR=vi or EDITOR=\"code --wait\", then start nopacs again; e edits the rules here instead"

// editorOf is the editor the environment names: VISUAL first, as a full
// screen editor, then EDITOR; empty when neither is set.
func editorOf(c *ctx) []string {
	for _, name := range []string{"VISUAL", "EDITOR"} {
		if words := strings.Fields(c.getenv(name)); len(words) > 0 {
			return words
		}
	}
	return nil
}

// The messages of the document's editor.
type (
	// docLoadMsg is the version the edit starts from and the profile's
	// latest version.
	docLoadMsg struct {
		v      *v1.ProfileVersion
		latest int32
	}
	// docEditedMsg is what the editor left in the file, or why it could not
	// be read.
	docEditedMsg struct {
		text []byte
		err  error
	}
	// docCheckMsg is the server's check of the edited document.
	docCheckMsg struct {
		doc *v1.ProfileDocument
		res *v1.ValidateProfileResponse
	}
)

// docEditor is the screen that stands under the person's editor: it reads
// the version, hands the document to the editor, and says what the server
// found in what came back.
type docEditor struct {
	base
	tenant, name string
	editor       []string
	from, latest int32
	// before is the version's canonical file form, which an edit is compared
	// with; text is what the editor opens next: the version's document at
	// first, then what the last edit left, so "edit again" keeps the work.
	before, text []byte
	loaded       bool
	checking     bool
	// start opens the editor as soon as the version is read.
	start    bool
	problems []pair
	msg      string
}

// openDocumentEditor opens the person's editor on a version's document (0:
// the latest) as soon as the version is read. With no editor set the screen
// shows the version read and says how to set one.
func openDocumentEditor(c *ctx, tenant, name string, version int32) tea.Cmd {
	return push(newDocEditor(c, tenant, name, version, editorOf(c), true))
}

// newDocEditor makes the screen and the read it opens with; start opens the
// editor once the version is read, else the screen waits for e. Opened by
// its name from the bar, it waits: the terminal is handed over only on a
// key the person pressed on a profile.
func newDocEditor(c *ctx, tenant, name string, version int32, editor []string, start bool) (screen, tea.Cmd) {
	e := docEditor{base: base{c.newID()}, tenant: tenant, name: name, editor: editor, from: version, start: start && len(editor) > 0}
	if len(editor) == 0 {
		e.msg = noEditorWords
	}
	cl := c.client
	return e, c.call(e.id, func(ctx context.Context) tea.Msg {
		got, err := client.Call(ctx, cl, "profile get", func(ctx context.Context) (*v1.GetProfileVersionResponse, error) {
			return cl.Profiles.GetProfileVersion(ctx, &v1.GetProfileVersionRequest{Tenant: tenant, Name: name, Version: version, View: v1.ProfileView_PROFILE_VIEW_DOCUMENT})
		})
		if err != nil {
			return failMsg{err}
		}
		m := docLoadMsg{v: got.GetVersion(), latest: got.GetVersion().GetVersion()}
		if version != 0 {
			latest, err := client.Call(ctx, cl, "profile get", func(ctx context.Context) (*v1.GetProfileVersionResponse, error) {
				return cl.Profiles.GetProfileVersion(ctx, &v1.GetProfileVersionRequest{Tenant: tenant, Name: name})
			})
			if err != nil {
				return failMsg{err}
			}
			m.latest = latest.GetVersion().GetVersion()
		}
		return m
	})
}

// title names the profile and the version the edit came from.
func (e docEditor) title(*ctx) string {
	if !e.loaded {
		return "Edit the document of " + clean(e.name)
	}
	return "Edit the document of " + clean(e.name) + " from " + versionWord(clean(e.name), e.from)
}

// command is the command that does the same edit.
func (e docEditor) command(*ctx) string {
	return "nopacs profile edit " + clean(e.tenant) + " " + clean(e.name)
}

// helpTopic is the profiles' page.
func (docEditor) helpTopic() topic { return topicProfiles }

// editing is false: the screen takes letters as keys.
func (docEditor) editing() bool { return false }

// keys lists the screen's keys.
func (docEditor) keys() []keyHelp {
	return []keyHelp{{"e", "edit the document again, as you left it"}, {"esc", "back; nothing is stored"}}
}

// update applies a message.
func (e docEditor) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case docLoadMsg:
		if msg.v.GetTermsWithheld() {
			e.msg = "this key is masked and the version has text lists, whose terms it is never answered: edit it with a key that is not masked"
			return e, nil
		}
		before, shown, err := profiledoc.ForEditing(msg.v.GetDocument())
		if err != nil {
			e.msg = "the document cannot be written for editing: " + fault.Message(err)
			return e, nil
		}
		e.loaded, e.from, e.latest, e.before, e.text = true, msg.v.GetVersion(), msg.latest, before, shown
		if !e.start {
			return e, nil
		}
		return e, e.run(c)
	case docEditedMsg:
		// The editor had the whole terminal: everything is drawn again.
		return e.edited(c, msg)
	case docCheckMsg:
		e.checking = false
		return e.checked(c, msg)
	case failMsg:
		e.checking = false
		e.msg = refusalLine(msg.err)
	case tea.KeyPressMsg:
		switch msg.String() {
		case "esc":
			return e, back(false, "")
		case "e":
			if len(e.editor) == 0 {
				e.msg = noEditorWords
				return e, nil
			}
			if e.loaded && !e.checking {
				e.msg, e.problems, e.start = "", nil, true
				return e, e.run(c)
			}
		}
	}
	return e, nil
}

// run writes the text to a private file and hands the terminal to the
// editor; when it ends, the file is read within a document's bound and
// removed, whatever the editor did.
func (e docEditor) run(c *ctx) tea.Cmd {
	path, remove, err := profiledoc.PrivateFile(e.name, e.text)
	if err != nil {
		return func() tea.Msg { return deliverMsg{to: e.id, msg: docEditedMsg{err: err}} }
	}
	// The directory's time says when the edit began; a sweep at a later start
	// leaves a directory that is in use.
	now := time.Now()
	_ = os.Chtimes(filepath.Dir(path), now, now)
	args := append(append([]string{}, e.editor[1:]...), path)
	cmd := exec.Command(e.editor[0], args...) // #nosec G204 -- the person's own editor, named by their environment.
	id := e.id
	exit := c.exit
	if exit == nil {
		exit = os.Exit
	}
	done := func(runErr error) tea.Msg {
		defer remove()
		if runErr != nil {
			return deliverMsg{to: id, msg: docEditedMsg{err: fault.Wrap(fault.Invalid, runErr, "the editor "+clean(e.editor[0])+" failed")}}
		}
		text, err := profiledoc.ReadEdited(path, profile.MaxDocumentBytes)
		return deliverMsg{to: id, msg: docEditedMsg{text: text, err: err}}
	}
	runner := c.runEditor
	if runner == nil {
		// The guard against a termination is live exactly while the editor
		// process runs.
		runner = func(cmd *exec.Cmd, done tea.ExecCallback) tea.Cmd {
			return tea.Exec(&editorCommand{cmd: cmd, remove: remove, exit: exit}, done)
		}
	}
	return runner(cmd, done)
}

// edited takes what the editor left: a refusal to read it, no change, a
// document that does not parse, or one to check with the server.
func (e docEditor) edited(c *ctx, m docEditedMsg) (screen, tea.Cmd) {
	redraw := tea.ClearScreen
	if m.err != nil {
		e.msg = fault.Message(m.err) + "; e opens the editor again"
		return e, redraw
	}
	e.text = m.text
	after := profiledoc.Canonical(m.text)
	if bytes.Equal(after, e.before) {
		e.msg = "the document is as it was: nothing to store; e opens the editor again"
		return e, redraw
	}
	doc, err := profiledoc.Parse(m.text)
	if err != nil {
		e.problems = []pair{{"document", profiledoc.Problem(m.text, err)}}
		e.msg = "not stored: the document does not read; e opens it again as you left it (" + profiledoc.Guide + " says what a rule holds)"
		return e, redraw
	}
	e.checking = true
	cl, tenant := c.client, e.tenant
	return e, tea.Batch(redraw, c.call(e.id, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "profile validate", func(ctx context.Context) (*v1.ValidateProfileResponse, error) {
			return cl.Profiles.ValidateProfile(ctx, &v1.ValidateProfileRequest{Tenant: tenant, Document: doc})
		})
		return answer(res, err, func(r *v1.ValidateProfileResponse) tea.Msg { return docCheckMsg{doc: doc, res: r} })
	}))
}

// checked shows the server's problems, or goes on to the comparison and the
// note when it takes the document.
func (e docEditor) checked(c *ctx, m docCheckMsg) (screen, tea.Cmd) {
	if ps := m.res.GetProblems(); len(ps) > 0 {
		e.problems = problemPairs(ps)
		e.msg = "not stored: " + plural(len(ps), "problem") + "; e opens the document again as you left it"
		return e, nil
	}
	e.problems = nil
	after := profiledoc.Canonical(e.text)
	tenant, name := e.tenant, e.name
	d := storeDraft{tenant: tenant, name: name, from: e.from, latest: e.latest, doc: m.doc, before: e.before, after: after,
		warnings: m.res.GetWarnings(), pop: 1, cmd: e.command(c),
		startOver: func(c *ctx) tea.Cmd { return openDocumentEditor(c, tenant, name, 0) }}
	return e, push(newStoreScreen(c, d), nil)
}

// view says where the edit stands: reading, in the editor, checked with
// problems, or why it stopped.
func (e docEditor) view(c *ctx) []string {
	w := c.w
	var lines []string
	switch {
	case !e.loaded && e.msg == "":
		lines = append(lines, c.st.faint("reading the version"))
	case e.checking:
		lines = append(lines, c.st.faint("checking the document with the server…"))
	case e.loaded && e.msg == "" && len(e.problems) == 0 && !e.start:
		lines = append(lines, trunc("e opens the document in "+clean(strings.Join(e.editor, " "))+"; save and quit it to go on.", w))
	case e.loaded && e.msg == "" && len(e.problems) == 0:
		lines = append(lines, trunc("The document is open in "+clean(strings.Join(e.editor, " "))+": save and quit it to go on.", w))
	}
	if e.loaded {
		lines = append(lines, trunc("Edited in a file readable by you alone, removed as soon as it is read; stored only after the comparison and a note.", w))
	}
	if len(e.problems) > 0 {
		lines = append(lines, "", c.st.bold("Problems"))
		for _, p := range e.problems {
			lines = append(lines, wrapIndent(c.st.bad, "  "+clean(p.label)+": "+clean(p.value), w)...)
		}
	}
	if e.msg != "" {
		lines = append(lines, "")
		lines = append(lines, wrap(clean(e.msg), w)...)
	}
	return lines
}

// wrapIndent wraps a line to the width, styling each piece.
func wrapIndent(style func(string) string, text string, w int) []string {
	out := wrap(text, w)
	for i := range out {
		out[i] = style(out[i])
	}
	return out
}
