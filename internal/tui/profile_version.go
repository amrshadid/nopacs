package tui

import (
	"context"
	"io"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the making of a profile version from a document file: the
// document is checked by the server first, with every problem shown by its
// rule, then stored as the profile's next version, which a try on a file can
// follow at once. A new version runs nowhere until a receiver names it.

// profileSteps are what the form does with the document.
var profileSteps = []string{"check it only", "create the version"}

// readDocument reads a profile document's file form, within the bound of a
// request.
func readDocument(path string) (*v1.ProfileDocument, error) {
	f, err := os.Open(path) // #nosec G304 -- the person names the document to read.
	if err != nil {
		return nil, fault.New(fault.Invalid, "the document cannot be read: "+clean(path))
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, profile.MaxDocumentBytes+1))
	if err != nil {
		return nil, fault.New(fault.Invalid, "the document cannot be read: "+clean(path))
	}
	doc, err := profile.ParseDocument(b)
	if err != nil {
		return nil, fault.New(fault.Invalid, strings.TrimPrefix(err.Error(), "profile: ")+" (in "+clean(path)+")")
	}
	return doc, nil
}

// profileResult is what the server answered a check or a creation, for the
// screen that shows it.
type profileResult struct {
	name     string
	checked  *v1.ValidateProfileResponse
	created  *v1.CreateProfileVersionResponse
	document string
}

// newProfileVersionForm asks for a profile's name, the document file and a
// note, and whether to check it only or to create the version; name is the
// profile selected, empty for a new one.
func newProfileVersionForm(c *ctx, tenant, name string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "New profile version in " + clean(tenant),
		intro: []string{
			"A profile says what de-identification leaves of a file. Its document is a file in the profile language: its bases (such as annex-e/basic:2026d) and its own rules.",
			"Check it first: the server lists every problem by its rule, and nothing is stored. A version created changes nothing until a receiver or a route names it.",
		},
		fields: []formField{
			filled("Profile", "the profile's name: an existing one gets its next version, a new name starts at 1", name),
			{label: "Document", hint: "the path of the document file on this computer"},
			{label: "Note", hint: "optional: what changed, kept with the version"},
			{label: "Do", choices: profileSteps},
		},
		verb:    "go",
		refusal: true,
		cmd:     "nopacs profile validate " + clean(tenant) + " --document FILE   (then: nopacs profile create " + clean(tenant) + " NAME --document FILE)",
		topic:   topicProfiles,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		pname, path := f.value(0), f.value(1)
		if pname == "" || path == "" {
			return nil, fault.New(fault.Invalid, "name the profile and the document file")
		}
		doc, err := readDocument(path)
		if err != nil {
			return nil, err
		}
		create := f.fields[3].sel == 1
		note := f.value(2)
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			if !create {
				res, err := client.Call(ctx, cl, "profile validate", func(ctx context.Context) (*v1.ValidateProfileResponse, error) {
					return cl.Profiles.ValidateProfile(ctx, &v1.ValidateProfileRequest{Tenant: tenant, Document: doc})
				})
				return answer(res, err, func(r *v1.ValidateProfileResponse) tea.Msg {
					return profileResultMsg{profileResult{name: pname, checked: r, document: path}}
				})
			}
			res, err := client.Call(ctx, cl, "profile create", func(ctx context.Context) (*v1.CreateProfileVersionResponse, error) {
				return cl.Profiles.CreateProfileVersion(ctx, &v1.CreateProfileVersionRequest{Tenant: tenant, Name: pname, Document: doc, Note: note})
			})
			return answer(res, err, func(r *v1.CreateProfileVersionResponse) tea.Msg {
				return profileResultMsg{profileResult{name: pname, created: r, document: path}}
			})
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(profileResultMsg)
		if !ok {
			return f, nil, false
		}
		// A check keeps the form under its answer, so esc comes back to
		// create the version; a creation takes the form's place.
		if m.res.checked != nil {
			f.busy = false
			return f, push(newProfileResult(c, tenant, m.res), nil), true
		}
		return f, func() tea.Msg { return replaceMsg{s: newProfileResult(c, tenant, m.res)} }, true
	}
	return f
}

// profileResultMsg is the answer of a check or a creation.
type profileResultMsg struct{ res profileResult }

// newProfileResult makes the screen of a check or a creation: the problems,
// the warnings, and for a version made its number, with a key that tries it.
func newProfileResult(c *ctx, tenant string, res profileResult) screen {
	heading := "Check of " + clean(res.document)
	if res.created != nil {
		heading = "Profile " + clean(res.name) + " version " + itoa(int64(res.created.GetVersion().GetVersion()))
	}
	d := detailScreen{base: base{c.newID()}, heading: heading, ref: res, topic: topicProfiles}
	d.panels = func(c *ctx, ref any) []panelSpec {
		r, _ := ref.(profileResult)
		return profileResultPanels(c, r)
	}
	if res.created != nil {
		ver := res.name + "@" + itoa(int64(res.created.GetVersion().GetVersion()))
		d.cmd = "nopacs profile get " + clean(tenant) + " " + clean(ver)
		if c.acc.onTenant(tenant, v1.Role_ROLE_OPERATOR) {
			d.actions = []action{{key: "t", help: "try it on a file", group: "Next", do: func(c *ctx, _ screen, _ any) tea.Cmd {
				return push(newTryForm(c, tenant, ver), nil)
			}}}
		}
	} else {
		d.cmd = "nopacs profile validate " + clean(tenant) + " --document " + clean(res.document)
	}
	return d
}

// profileResultPanels draws a check or a creation.
func profileResultPanels(c *ctx, r profileResult) []panelSpec {
	var problems, warnings []*v1.ProfileProblem
	var head []pair
	switch {
	case r.checked != nil:
		problems, warnings = r.checked.GetProblems(), r.checked.GetWarnings()
		verdict := "good: the server takes it as a version; set Do to create the version"
		if len(problems) > 0 {
			verdict = "refused: " + plural(len(problems), "problem") + " to fix before it can be a version"
		}
		head = []pair{{"Outcome", verdict}, {"Checksum", r.checked.GetChecksum()}}
	case r.created != nil:
		warnings = r.created.GetWarnings()
		v := r.created.GetVersion()
		made := "created"
		if !r.created.GetCreated() {
			made = "the same document as the latest version: nothing new was stored"
		}
		head = []pair{{"Outcome", made}, {"Version", r.name + "@" + itoa(int64(v.GetVersion()))}, {"Checksum", v.GetChecksum()},
			{"Next", "a receiver or a route runs it once it names it; t tries it on a file now"}}
	}
	panels := []panelSpec{rowsPanel(c, "Result", head)}
	if len(problems) > 0 {
		panels = append(panels, rowsPanel(c, "Problems", problemPairs(problems)))
	}
	if len(warnings) > 0 {
		panels = append(panels, rowsPanel(c, "Warnings", problemPairs(warnings)))
	}
	return panels
}

// problemPairs are a profile's problems, each by the rule it is in.
func problemPairs(ps []*v1.ProfileProblem) []pair {
	out := make([]pair, 0, len(ps))
	for _, p := range ps {
		where := "document"
		switch {
		case p.GetRuleName() != "":
			where = "rule " + p.GetRuleName()
		case p.GetRule() > 0:
			where = "rule " + itoa(int64(p.GetRule()))
		case p.GetPixelRule() > 0:
			where = "pixel rule " + itoa(int64(p.GetPixelRule()))
		}
		text := p.GetMessage()
		if p.GetField() != "" {
			text = p.GetField() + ": " + text
		}
		out = append(out, pair{where, text})
	}
	return out
}
