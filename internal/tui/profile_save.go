// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/profiledoc"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the end of both editors, the rules editor and the editor of
// the document: what the edit changes, line by line against the version it
// came from, and the server's warnings; then a note; then the next version,
// stored only while the profile's latest version is still the one the edit
// began with (expected_latest_version), so two people who each opened
// version 3 never both store a version 4 unaware of each other. A version
// made meanwhile is said, with the way to start again from it.

// storeDraft is an edit ready to be stored: the document, its file form and
// the form of the version it came from, the warnings of its check, and what
// the screens of the flow need.
type storeDraft struct {
	tenant, name string
	// from is the version the edit came from; latest the profile's latest
	// version when the edit began.
	from, latest  int32
	doc           *v1.ProfileDocument
	before, after []byte
	warnings      []*v1.ProfileProblem
	// cmd is the command that does the same edit.
	cmd string
	// pop is how many screens of the editor lie under the comparison, which
	// are left once the version is stored.
	pop int
	// startOver opens the editor again on the profile's latest version.
	startOver func(c *ctx) tea.Cmd
}

// newStoreScreen shows what an edit changes and its warnings, with the key
// that asks for the note and stores the version.
func newStoreScreen(c *ctx, d storeDraft) screen {
	diff := profiledoc.DiffLines(d.before, d.after)
	s := detailScreen{base: base{c.newID()}, heading: "Store " + clean(d.name) + " as its next version", ref: d, topic: topicProfiles, cmd: d.cmd}
	s.panels = func(c *ctx, ref any) []panelSpec {
		d, _ := ref.(storeDraft)
		from := versionWord(d.name, d.from)
		if d.from == 0 {
			from = "nothing: a new profile"
		}
		panels := []panelSpec{rowsPanel(c, "Version", []pair{{"From", from}, {"Stored as", versionWord(d.name, d.latest+1) + ", if no other version is made first"},
			{"Next", "enter, then store it with a note, asks for a note and stores it; esc goes back to the edit"}})}
		panels = append(panels, panelSpec{title: "Changes from " + clean(from), wide: true, lines: func(inner int) []string {
			out := make([]string, 0, len(diff))
			for _, l := range diff {
				line := trunc(l, inner)
				switch {
				case strings.HasPrefix(l, "+ "):
					line = c.st.good(line)
				case strings.HasPrefix(l, "- "):
					line = c.st.bad(line)
				}
				out = append(out, line)
			}
			return out
		}})
		if len(d.warnings) > 0 {
			panels = append(panels, rowsPanel(c, "Warnings", problemPairs(d.warnings)))
		}
		return panels
	}
	s.actions = []action{{key: "s", help: "store it with a note", group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
		d, _ := ref.(storeDraft)
		return push(newNoteForm(c, d), nil)
	}}}
	return s
}

// newNoteForm asks why the version is made, then stores it.
func newNoteForm(c *ctx, d storeDraft) screen {
	f := formScreen{base: base{c.newID()}, heading: "Note for " + versionWord(clean(d.name), d.latest+1), topic: topicProfiles, verb: "store", refusal: true,
		intro:  []string{"Why this version is made: kept with it and shown in its list. " + storedOnlyIf(d)},
		fields: []formField{{label: "Note", hint: "required, at most 1024 bytes, one line; never a value of a file"}},
		cmd:    d.cmd + " --note TEXT",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		note := f.value(0)
		switch {
		case note == "":
			return nil, fault.New(fault.Invalid, "a version needs a note: why it is made")
		case len(note) > 1024:
			return nil, fault.New(fault.Invalid, "a note is at most 1024 bytes")
		}
		cl, latest := c.client, d.latest
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "profile create", func(ctx context.Context) (*v1.CreateProfileVersionResponse, error) {
				return cl.Profiles.CreateProfileVersion(ctx, &v1.CreateProfileVersionRequest{Tenant: d.tenant, Name: d.name, Document: d.doc, Note: note,
					ExpectedLatestVersion: &latest})
			})
			return answer(res, err, func(r *v1.CreateProfileVersionResponse) tea.Msg {
				return profileResultMsg{profileResult{name: d.name, created: r}}
			})
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		switch m := msg.(type) {
		case profileResultMsg:
			v := m.res.created.GetVersion()
			note := "stored " + versionWord(d.name, v.GetVersion()) + "; it runs nowhere until a receiver or an archive rule names it (put it in force, from the version's actions)"
			if !m.res.created.GetCreated() {
				note = "the document equals the latest version: nothing new was stored"
			}
			result := newProfileResult(c, d.tenant, m.res)
			// The note form, the comparison and the editor under them are
			// left; the version's result opens over the screen the edit was
			// started from.
			return f, func() tea.Msg {
				return backMsg{n: 2 + d.pop, reload: true, note: note, then: push(result, nil)}
			}, true
		case failMsg:
			if fault.KindOf(m.err) != fault.Precondition {
				return nil, nil, false
			}
			return f, func() tea.Msg { return replaceMsg{s: newNewerScreen(c, d, refusalLine(m.err))} }, true
		}
		return nil, nil, false
	}
	return f
}

// storedOnlyIf says the condition the version is stored under: the latest
// version is still the one the edit began with.
func storedOnlyIf(d storeDraft) string {
	if d.latest == 0 {
		return "The profile is made only if no version of it is made first."
	}
	return "The version is stored only if " + versionWord(clean(d.name), d.latest) + " is still the latest."
}

// newNewerScreen says a version was made since the edit began, so nothing was
// stored, and offers to start again from the newer version; esc goes back to
// the comparison, the edit kept.
func newNewerScreen(c *ctx, d storeDraft, why string) screen {
	s := detailScreen{base: base{c.newID()}, heading: "Not stored: " + clean(d.name) + " has a newer version", ref: d, topic: topicProfiles, cmd: d.cmd}
	s.panels = func(c *ctx, _ any) []panelSpec {
		return []panelSpec{rowsPanel(c, "Not stored", []pair{{"Why", why},
			{"Began from", versionWord(d.name, d.from) + ", with " + versionWord(d.name, d.latest) + " the latest"},
			{"Next", "enter, then start again from the newer version: read what it changed first (its list, then compare); esc goes back to your edit, kept"}})}
	}
	s.actions = []action{{key: "n", help: "start again from the newer version", group: "Change", do: func(c *ctx, _ screen, _ any) tea.Cmd {
		return d.startOver(c)
	}}}
	return s
}
