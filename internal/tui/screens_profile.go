package tui

import (
	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// profileName is the name of the profile under the cursor of the profile list.
func profileName(ref any) string {
	p, _ := ref.(*v1.ProfileSummary)
	return p.GetName()
}

// profileActions are the keys of the profile list that work on a profile: try
// it over a file, explain which rule decides each element, compare two
// versions, and, for an admin who is not a masked key, run a version again over
// archived data. A trial, an explanation and a comparison store nothing.
func profileActions(c *ctx, tenant string) []action {
	var as []action
	if c.acc.onTenant(tenant, v1.Role_ROLE_OPERATOR) {
		as = append(as,
			action{key: "t", help: "try on a file", do: func(c *ctx, _ screen, ref any) tea.Cmd { return push(newTryForm(c, tenant, profileName(ref)), nil) }},
			action{key: "x", help: "explain on a file", do: func(c *ctx, _ screen, ref any) tea.Cmd {
				return push(newExplainProfileForm(c, tenant, profileName(ref)), nil)
			}},
			action{key: "d", help: "diff two versions", do: func(c *ctx, _ screen, ref any) tea.Cmd { return push(newDiffForm(c, tenant, profileName(ref)), nil) }})
	}
	if c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
		as = append(as, action{key: "u", help: "re-run on archived data", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			return push(newRerunForm(c, tenant, profileName(ref)), nil)
		}})
	}
	if c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN) {
		as = append(as, action{key: "n", help: "new version", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			name := ""
			if p, ok := ref.(*v1.ProfileSummary); ok {
				name = p.GetName()
			}
			return push(newProfileVersionForm(c, tenant, name), nil)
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

// trialFields are the fields the trial and the explanation share: the profile
// version, the file on this machine, and the reception it is tried as.
func trialFields(name string) []formField {
	return []formField{
		filled("Profile", "NAME or NAME@VERSION; without @VERSION the latest", name),
		{label: "File", hint: "the path of one DICOM file on this machine, 1 byte to 3 MiB"},
		{label: "Receiver", hint: "optional: try the file as arriving at it, its receiving checks included"},
		{label: "Calling AE", hint: "optional: the sender's AE title the file is tried as coming from"},
		{label: "Called AE", hint: "optional: the AE title the file is tried as sent to"},
	}
}

// newTryForm asks which profile version to try and over which file. Its answer
// is what the version would do to each element, and whether the file would be
// archived or held and why. Nothing is stored, and values are hidden unless
// they are asked for, which the server records and refuses to a masked key.
func newTryForm(c *ctx, tenant, name string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Try a profile of " + clean(tenant),
		intro: []string{
			"The file is de-identified in memory exactly as a receiver naming the profile would, then checked for every value the profile removed. Nothing is stored.",
			"Keys made for the run are used, never the tenant's, so a remapped UID or a shifted date never equals the archive's.",
		},
		fields:  append(trialFields(name), formField{label: "Show values", choices: valuesChoices(c), hint: "yes: the values before and after; recorded in the audit log, refused to a masked key"}),
		verb:    "try",
		pop:     1,
		refusal: true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		ref, err := profileRef(f.value(0))
		if err != nil {
			return nil, err
		}
		if f.value(1) == "" {
			return nil, fault.New(fault.Invalid, "give the path of a file to try")
		}
		return tryProfile(c, f.id, tenant, ref, f.value(1), receptionOf(f.value(2), f.value(3), f.value(4)), f.value(5) == "yes"), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(trialMsg)
		if !ok {
			return nil, nil, false
		}
		d := detailScreen{base: base{c.newID()}, heading: "Trial of " + clean(f.value(0)), ref: m, panels: trialPanels}
		return d, nil, true
	}
	return f
}

// newExplainProfileForm asks which profile version to explain over which file.
// The answer says, for each element, the rule that decides it and every other
// rule that matches it and why that one does not. No value of the file is
// shown.
func newExplainProfileForm(c *ctx, tenant, name string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Explain a profile of " + clean(tenant),
		intro: []string{
			"For one file, each element is shown with the rule that decides it, how the rule selects it, and the rules that match it and do not decide.",
			"No value of the file is shown. Nothing is stored.",
		},
		fields:  trialFields(name),
		verb:    "explain",
		pop:     1,
		refusal: true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		ref, err := profileRef(f.value(0))
		if err != nil {
			return nil, err
		}
		if f.value(1) == "" {
			return nil, fault.New(fault.Invalid, "give the path of a file to explain")
		}
		return explainProfile(c, f.id, tenant, ref, f.value(1), receptionOf(f.value(2), f.value(3), f.value(4))), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(profileExplainMsg)
		if !ok {
			return nil, nil, false
		}
		d := detailScreen{base: base{c.newID()}, heading: "Explanation of " + clean(f.value(0)), ref: m, panels: profileExplainPanels}
		return d, nil, true
	}
	return f
}

// newDiffForm asks which two versions to compare. Either may be of another
// profile; without @VERSION the latest is meant. The answer says what each
// version adds, removes and changes and what that does to the elements a file
// holds, rule against rule; a trial over files shows it element by element.
func newDiffForm(c *ctx, tenant, name string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Compare profile versions of " + clean(tenant),
		intro: []string{
			"Shows what changes from the first version to the second: the bases, the rules and their effect. Text lists are shown by their sizes and checksums, never their terms.",
		},
		fields: []formField{
			filled("From", "NAME or NAME@VERSION", name+"@1"),
			filled("To", "NAME or NAME@VERSION; without @VERSION the latest", name),
		},
		verb:    "compare",
		pop:     1,
		refusal: true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		from, err := profileRef(f.value(0))
		if err != nil {
			return nil, err
		}
		to, err := profileRef(f.value(1))
		if err != nil {
			return nil, err
		}
		return diffProfiles(c, f.id, tenant, from, to), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(profileDiffMsg)
		if !ok {
			return nil, nil, false
		}
		heading := "Comparison of " + clean(f.value(0)) + " and " + clean(f.value(1))
		d := detailScreen{base: base{c.newID()}, heading: heading, ref: m, panels: profileDiffPanels}
		return d, nil, true
	}
	return f
}
