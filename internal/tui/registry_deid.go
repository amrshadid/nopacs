// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"

	tea "charm.land/bubbletea/v2"
)

// profileUndo is what undoes a stored profile version: nothing removes one,
// and a receiver keeps running the version it names until it is changed.
const profileUndo = "cannot be undone: a version stays; a receiver keeps the version it names until it is changed back"

// placeVersion is the profile version a place is opened on, from its other
// argument; 0, the latest, when it names none.
func placeVersion(a placeArgs) int32 {
	n, err := strconv.Atoi(a.other)
	if err != nil || n < 1 || n > 1<<20 {
		return 0
	}
	return int32(n) //nolint:gosec // G115: bounded above.
}

// deidPlaces are the places of a tenant's profiles and their versions; the
// pixel templates, the coverage and the re-run are in registry_templates.go.
func deidPlaces() []Place {
	return []Place{
		{ID: "tenant/profiles", Parent: "tenant", Words: "profiles", also: "anonymize de-identification", Title: "Profiles of {tenant}", Group: "De-identify", Key: "p", Command: "nopacs profile list {tenant}",
			Topic: string(topicProfiles), need: operatorNeed, jump: true, rows: "profile", Methods: []string{"ProfileService.ListProfiles"},
			open: byTenant(newProfileList)},
		{ID: "tenant/profile", Parent: "tenant/profiles", Words: "profile versions", Title: "Profile {name} of {tenant}", Command: "nopacs profile versions {tenant} {name}",
			Topic: string(topicProfiles), need: operatorNeed, jump: true, thing: "profile",
			Methods: []string{"ProfileService.ListProfileVersions", "ReceiverService.ListReceivers", "RouteService.GetRuleSet"},
			open:    listByName(newProfileVersions)},
		{ID: "tenant/profile/version", Parent: "tenant/profile", Words: "profile version", Title: "Profile {name}", Command: "nopacs profile describe {tenant} {name}",
			Topic: string(topicProfiles), need: operatorNeed,
			Methods: []string{"ProfileService.GetProfileVersion", "ProfileService.DescribeProfile", "ProfileService.ListProfileBases", "ReceiverService.ListReceivers", "RouteService.GetRuleSet"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newVersionView(c, a.tenant, a.name, placeVersion(a))
			}},
		{ID: "tenant/profile/effective", Parent: "tenant/profiles", Words: "effective profile", Title: "Effective profile in {tenant}", Command: "nopacs profile describe --effective {tenant} RECEIVER",
			Topic: string(topicProfiles), need: operatorNeed, Methods: with(choiceMethods, "ProfileService.DescribeProfile"),
			open: flowOf(newEffectiveFlow)},
		{ID: "tenant/profile/new", Parent: "tenant/profiles", Words: "new profile version", Title: "New profile version in {tenant}", Command: "nopacs profile validate {tenant} --document FILE",
			Topic: string(topicProfiles), need: adminNeed, jump: true, Undo: profileUndo,
			Methods: with(choiceMethods, "ProfileService.ValidateProfile", "ProfileService.GetProfileVersion", "ProfileService.CreateProfileVersion"),
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return nil, newProfileVersionFlow(c, a.tenant, a.name) }},
		{ID: "tenant/profile/edit", Parent: "tenant/profile", Words: "edit profile rules", Title: "New version of {name}", Command: "nopacs profile edit {tenant} {name}",
			Topic: string(topicProfiles), need: adminNeed, Undo: profileUndo,
			Methods: []string{"ProfileService.GetProfileVersion", "ProfileService.ListProfileBases", "ProfileService.ValidateProfile", "ProfileService.CreateProfileVersion"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newRuleEditor(c, a.tenant, a.name, placeVersion(a))
			}},
		{ID: "tenant/profile/document", Parent: "tenant/profile", Words: "edit profile document", Title: "Edit the document of {name}", Command: "nopacs profile edit {tenant} {name}",
			Topic: string(topicProfiles), need: adminNeed, Undo: profileUndo,
			Methods: []string{"ProfileService.GetProfileVersion", "ProfileService.ValidateProfile", "ProfileService.CreateProfileVersion"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newDocEditor(c, a.tenant, a.name, placeVersion(a), editorOf(c), false)
			}},
		{ID: "tenant/profile/inforce", Parent: "tenant/profile", Words: "put profile in force", Title: "Put {name} in force", Command: "nopacs receiver update {tenant} RECEIVER --profile {name} --test-only",
			Topic: string(topicProfiles), need: adminNeed, Methods: with(choiceMethods),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				ver := a.name
				if v := placeVersion(a); v > 0 {
					ver = versionWord(a.name, v)
				}
				return nil, newInForceFlow(c, a.tenant, ver)
			}},
		{ID: "tenant/profile/try", Parent: "tenant/profiles", Words: "try profile", Title: "Try a profile of {tenant}", Command: "nopacs profile try {tenant} --profile {name}",
			Topic: string(topicProfiles), need: operatorNeed, jump: true,
			Methods: with(choiceMethods, "QuarantineService.ListQuarantinedFiles", "ProfileService.ListProfileVersions", "DataService.ReadFiles", "ProfileService.TryProfile"),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, newTryFlow(c, a.tenant, a.name, placeVersion(a))
			}},
		{ID: "tenant/profile/explain", Parent: "tenant/profiles", Words: "explain profile", Title: "Explain a profile of {tenant}", Command: "nopacs profile explain {tenant} --profile {name}",
			Topic: string(topicProfiles), need: operatorNeed,
			Methods: with(choiceMethods, "QuarantineService.ListQuarantinedFiles", "ProfileService.ListProfileVersions", "DataService.ReadFiles", "ProfileService.ExplainProfile"),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, newProfileExplainFlow(c, a.tenant, a.name, placeVersion(a))
			}},
		{ID: "tenant/profile/diff", Parent: "tenant/profiles", Words: "compare profile versions", Title: "Compare profile versions of {tenant}", Command: "nopacs profile diff {tenant} {name}",
			Topic: string(topicProfiles), need: operatorNeed, Methods: with(choiceMethods, "ProfileService.ListProfileVersions", "ProfileService.DiffProfileVersions"),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) { return nil, newDiffFlow(c, a.tenant, a.name) }},
	}
}
