// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// The labels of the profile forms that pick a receiver, and of the
// comparison's four pickers.
const (
	lblReceiver    = "Receiver"
	lblFromVersion = "From version"
	lblToProfile   = "To profile"
	lblToVersion   = "To version"
)

// errPick is the refusal of a form submitted before a thing it needs is
// picked.
func errPick(what string) error {
	return fault.New(fault.Invalid, "pick "+what+" first: enter on the field opens the list")
}

// profileName is the name of the profile under the cursor of the profile list.
func profileName(ref any) string {
	p, _ := ref.(*v1.ProfileSummary)
	return p.GetName()
}

// profileLatest is the latest version of the profile under the cursor.
func profileLatest(ref any) int32 {
	p, _ := ref.(*v1.ProfileSummary)
	return p.GetLatestVersion()
}

// profileActions are the keys of the profile list that work on a profile's
// latest version: try it on a sample, explain which rule decides each
// element, compare any two versions, edit its rules or its document into a
// new version; a new profile from a document file; and, for an admin who is
// not a masked key, run a version again over archived data. A trial, an
// explanation and a comparison store nothing.
func profileActions(c *ctx, tenant string) []action {
	var as []action
	if c.acc.onTenant(tenant, v1.Role_ROLE_OPERATOR) {
		as = append(as,
			action{key: "t", help: "try it on a sample", group: "Test", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				return newTryFlow(c, tenant, profileName(ref), profileLatest(ref))
			}},
			action{key: "x", help: "explain a file by it", group: "Test", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				return newProfileExplainFlow(c, tenant, profileName(ref), profileLatest(ref))
			}},
			action{key: "c", help: "compare two versions", group: "Test", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				return newDiffFlow(c, tenant, profileName(ref))
			}})
	}
	if c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN) {
		as = append(as,
			action{key: "e", help: "edit its rules: a new version", group: "Change", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				return openRuleEditor(c, tenant, profileName(ref), profileLatest(ref))
			}},
			action{key: "E", help: "open its document in your editor", group: "Change", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				return openDocumentEditor(c, tenant, profileName(ref), profileLatest(ref))
			}},
			action{key: "a", help: "new profile or version from a document file", group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
				return newProfileVersionFlow(c, tenant, profileName(ref))
			}})
	}
	if c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
		as = append(as, action{key: "r", help: "re-run on archived data", group: "Change", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			return newRerunFlow(c, tenant, profileName(ref))
		}})
	}
	return as
}

// receptionOf is the reception a trial is tried as arriving at: a receiver's
// own checks run when one is named; without one the verdict is
// de-identification's alone.
func receptionOf(receiver, calling, called string) *v1.TrialReception {
	return &v1.TrialReception{Receiver: receiver, CallingAeTitle: calling, CalledAeTitle: called}
}

// diffCommand is the command that makes the same comparison.
func diffCommand(tenant string, from, to profile.Ref) string {
	word := func(r profile.Ref) string {
		w := orWords(clean(r.Name), "NAME")
		if r.Version > 0 {
			w += "@" + itoa(int64(r.Version))
		}
		return w
	}
	if to.Name == "" {
		to.Name = from.Name
	}
	return "nopacs profile diff " + clean(tenant) + " " + word(from) + " " + word(to)
}

// newDiffFlow reads the tenant's profiles, then asks which two versions to
// compare.
func newDiffFlow(c *ctx, tenant, name string) tea.Cmd {
	return withChoicesThen(c, tenant, "Compare profile versions of "+clean(tenant), diffCommand(tenant, profile.Ref{Name: name}, profile.Ref{}),
		choiceWant{profiles: true}, nil, func(c *ctx, set choiceSet) (screen, tea.Cmd) {
			f := newDiffForm(c, tenant, name, set)
			return f.startReads(c)
		})
}

// newDiffForm asks which two versions to compare, each a profile picked and
// one of its versions; the second may be of another profile, and an empty
// version means the latest. The answer says what each version adds, removes
// and changes and what that does to the elements a file holds, rule against
// rule; a trial on files shows it element by element.
func newDiffForm(c *ctx, tenant, name string, set choiceSet) formScreen {
	from, fromV := versionFields(tenant, set, lblTrialProfile, lblFromVersion, name, 0)
	to, toV := versionFields(tenant, set, lblToProfile, lblToVersion, name, 0)
	f := formScreen{
		base:    base{c.newID()},
		heading: "Compare profile versions of " + clean(tenant),
		intro: []string{
			"Shows what changes from the first version to the second: the bases, the rules and their effect. Text lists are shown by their sizes and checksums, never their terms.",
		},
		fields:  []formField{from, fromV, to, toV},
		verb:    "compare",
		refusal: true,
		topic:   topicProfiles,
	}
	refs := func(f formScreen) (profile.Ref, profile.Ref, error) {
		a, err := versionOf(f, lblTrialProfile, lblFromVersion)
		if err != nil {
			return a, profile.Ref{}, err
		}
		b, err := versionOf(f, lblToProfile, lblToVersion)
		return a, b, err
	}
	f.cmdOf = func(f formScreen) string {
		a, b, _ := refs(f)
		return diffCommand(tenant, a, b)
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		a, b, err := refs(f)
		if err != nil {
			return nil, err
		}
		if a.Version == 0 {
			return nil, fault.New(fault.Invalid, "pick the version to compare from")
		}
		return diffProfiles(c, f.id, tenant, a, b), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(profileDiffMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		a, b, _ := refs(f)
		d := newDiffResult(c, tenant, a, b)
		d.ref = m
		return f, push(d, nil), true
	}
	return f
}

// refWord writes a version picked, the latest when it has no number.
func refWord(r profile.Ref) string {
	if r.Version == 0 {
		return r.Name + " (latest)"
	}
	return versionWord(r.Name, r.Version)
}

// newDiffResult is the screen of a comparison of two versions; its reload,
// and its first read when it opens with no answer, make the comparison.
func newDiffResult(c *ctx, tenant string, from, to profile.Ref) detailScreen {
	heading := "Comparison of " + clean(refWord(from)) + " and " + clean(refWord(to))
	d := detailScreen{base: base{c.newID()}, heading: heading, ref: profileDiffMsg{}, panels: profileDiffPanels, topic: topicProfiles,
		cmd: diffCommand(tenant, from, to)}
	d.refetch = func(c *ctx, id int, _ any) tea.Cmd {
		return diffProfilesAs(c, id, tenant, from, to, func(m profileDiffMsg) tea.Msg { return detailMsg{ref: m} })
	}
	return d
}
