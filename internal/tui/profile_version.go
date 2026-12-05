// SPDX-License-Identifier: Apache-2.0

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
// rule, then compared with the profile's latest version and stored with a
// note as its next version, which a trial can follow at once. A new version
// runs nowhere until a receiver names it.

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

// docFileMsg is a document file read and checked, with the profile's latest
// version it would follow (nil for a new profile).
type docFileMsg struct {
	name, path string
	doc        *v1.ProfileDocument
	res        *v1.ValidateProfileResponse
	latest     *v1.ProfileVersion
}

// lblDocProfile and lblDocument label the document file form's fields.
const (
	lblDocProfile = "Profile"
	lblDocument   = "Document"
)

// newProfileVersionFlow reads the tenant's profiles, then asks for the
// profile and the document file.
func newProfileVersionFlow(c *ctx, tenant, name string) tea.Cmd {
	return withChoices(c, tenant, "New profile version in "+clean(tenant), "nopacs profile validate "+clean(tenant)+" --document FILE",
		choiceWant{profiles: true}, func(c *ctx, set choiceSet) screen { return newProfileVersionForm(c, tenant, name, set) })
}

// newProfileVersionForm asks for a profile, picked or a new name typed, and
// the document file. The server checks the document first, with every
// problem shown by its rule; a document it takes goes to the comparison
// with the latest version and a note before it is stored.
func newProfileVersionForm(c *ctx, tenant, name string, set choiceSet) screen {
	pf := pickerField(lblDocProfile, "a profile gets its next version; type a new name to start one at version 1", "profile", set.picks[pickProfile], name)
	pf.pick.typed = func(text string) error {
		if !profile.ValidName(text) {
			return fault.New(fault.Invalid, "a profile's name is 1 to 63 of a-z, 0-9 and -, starting with a letter")
		}
		return nil
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "New profile version in " + clean(tenant),
		intro: []string{
			"A profile says what de-identification leaves of a file. Its document is a file in the profile language: its bases (such as annex-e/basic:2026d) and its own rules.",
			"The server checks it first and lists every problem by its rule; nothing is stored until you have read the comparison and written a note. A version changes nothing until a receiver or a route names it.",
		},
		fields: []formField{
			pf,
			{label: lblDocument, hint: "the path of the document file on this computer"},
		},
		verb:    "check",
		refusal: true,
		cmd:     "nopacs profile validate " + clean(tenant) + " --document FILE   (then: nopacs profile create " + clean(tenant) + " NAME --document FILE)",
		topic:   topicProfiles,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		pname, path := f.valueOf(lblDocProfile), f.valueOf(lblDocument)
		switch {
		case pname == "":
			return nil, errPick("a profile, or type a new name,")
		case path == "":
			return nil, fault.New(fault.Invalid, "give the path of the document file")
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			doc, err := readDocument(path)
			if err != nil {
				return failMsg{err}
			}
			res, err := client.Call(ctx, cl, "profile validate", func(ctx context.Context) (*v1.ValidateProfileResponse, error) {
				return cl.Profiles.ValidateProfile(ctx, &v1.ValidateProfileRequest{Tenant: tenant, Document: doc})
			})
			if err != nil {
				return failMsg{err}
			}
			m := docFileMsg{name: pname, path: path, doc: doc, res: res}
			latest, err := client.Call(ctx, cl, "profile get", func(ctx context.Context) (*v1.GetProfileVersionResponse, error) {
				return cl.Profiles.GetProfileVersion(ctx, &v1.GetProfileVersionRequest{Tenant: tenant, Name: pname, View: v1.ProfileView_PROFILE_VIEW_DOCUMENT})
			})
			switch {
			case err == nil:
				m.latest = latest.GetVersion()
			case fault.KindOf(err) != fault.NotFound:
				return failMsg{err}
			}
			return m
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(docFileMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		if len(m.res.GetProblems()) > 0 || m.latest.GetTermsWithheld() {
			// The form stays under the check, so esc comes back to fix the
			// file and check again.
			return f, push(newProfileResult(c, tenant, profileResult{name: m.name, checked: m.res, document: m.path}), nil), true
		}
		var before []byte
		if m.latest != nil {
			before, _ = profile.FormatDocument(m.latest.GetDocument())
		}
		after, _ := profile.FormatDocument(m.doc)
		d := storeDraft{tenant: tenant, name: m.name, from: m.latest.GetVersion(), latest: m.latest.GetVersion(), doc: m.doc, before: before, after: after,
			warnings: m.res.GetWarnings(), pop: 1, cmd: "nopacs profile create " + clean(tenant) + " " + clean(m.name) + " --document " + clean(m.path),
			startOver: func(c *ctx) tea.Cmd { return newProfileVersionFlow(c, tenant, m.name) }}
		return f, push(newStoreScreen(c, d), nil), true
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
		name, version := res.name, res.created.GetVersion().GetVersion()
		if c.acc.onTenant(tenant, v1.Role_ROLE_OPERATOR) {
			d.actions = []action{{key: "t", help: "try it on a sample", group: "Next", do: func(c *ctx, _ screen, _ any) tea.Cmd {
				return newTryFlow(c, tenant, name, version)
			}}}
		}
		if c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN) {
			d.actions = append(d.actions, action{key: "f", help: "put it in force on a receiver", group: "Next", do: func(c *ctx, _ screen, _ any) tea.Cmd {
				return newInForceFlow(c, tenant, ver)
			}})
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
		verdict := "good: the server takes it as a version"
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
			{"Next", "a receiver or a route runs it once it names it; t tries it on a sample now; enter, then put it in force, does that"}}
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
