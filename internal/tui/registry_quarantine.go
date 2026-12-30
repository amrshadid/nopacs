// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// quarantinePlaces are the places of the files a tenant holds back: the list,
// one held file, and the decisions on it.
func quarantinePlaces() []Place {
	operatorPlain := need{role: v1.Role_ROLE_OPERATOR, plain: true}
	return append(templatePlaces(), []Place{
		{ID: "tenant/quarantine", Parent: "tenant", Words: "quarantine", also: "held files", Title: "Quarantine of {tenant}", Group: "Data in", Key: "h", Command: "nopacs quarantine list {tenant}",
			Topic: string(topicQuarantine), need: readerNeed, jump: true, rows: "held", Methods: []string{"QuarantineService.ListQuarantinedFiles"},
			open: byTenant(newQuarantineList)},
		{ID: "tenant/held", Parent: "tenant/quarantine", Words: "held file", Title: "Quarantined file {name}", Command: "nopacs quarantine show {tenant} {name}",
			Topic: string(topicQuarantine), need: readerNeed, thing: "held", Methods: choiceMethods,
			open: rowOf(newQuarantineList)},
		{ID: "tenant/quarantine/decide", Parent: "tenant/quarantine", Words: "decide all held", Title: "Decide every held file of {tenant}", Command: "nopacs quarantine release {tenant} --all",
			Topic: string(topicQuarantine), need: operatorNeed, Undo: "cannot be undone: a released file is archived, a rejected one removed",
			Methods: []string{"QuarantineService.DecideQuarantinedFiles"},
			open:    formOf(newDecideAll)},
		{ID: "tenant/held/release", Parent: "tenant/held", Words: "release held file", Title: "Release {name}", Command: "nopacs quarantine release {tenant} {name}",
			Topic: string(topicQuarantine), need: operatorNeed, Undo: "nopacs correction delete TENANT SERIES for a file released by mistake",
			Methods: with(choiceMethods, "QuarantineService.ReleaseQuarantinedFile"),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, newReleaseFlow(c, a.tenant, &v1.QuarantinedFile{Id: a.name})
			}},
		{ID: "tenant/held/reject", Parent: "tenant/held", Words: "reject held file", Title: "Reject {name}", Command: "nopacs quarantine reject {tenant} {name}",
			Topic: string(topicQuarantine), need: operatorNeed, Undo: "cannot be undone: a rejected file is removed",
			Methods: []string{"QuarantineService.RejectQuarantinedFile"},
			open:    formByName(newRejectFile)},
		{ID: "tenant/held/replace", Parent: "tenant/held", Words: "replace archived with held", Title: "Replace with {name}", Command: "nopacs correction replace {tenant} {name} --reason TEXT",
			Topic: string(topicQuarantine), need: need{role: v1.Role_ROLE_ADMIN, plain: true}, Undo: "nopacs correction undo TENANT ID",
			Methods: []string{"CorrectionService.Replace"},
			open:    formByName(newReplaceHeld)},
		{ID: "tenant/held/try", Parent: "tenant/held", Words: "try profile on held file", Title: "Try a profile on {name}", Command: "nopacs profile try {tenant} --record {name}",
			Topic: string(topicQuarantine), need: operatorPlain, Methods: with(choiceMethods, "ProfileService.TryProfile"),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, withChoices(c, a.tenant, "Try a profile on "+clean(a.name), "nopacs profile try "+clean(a.tenant)+" --record "+clean(a.name),
					choiceWant{profiles: true}, func(c *ctx, set choiceSet) screen { return newTryHeldForm(c, a.tenant, a.name, set) })
			}},
		{ID: "tenant/held/header", Parent: "tenant/held", Words: "header of held file", Title: "Header of {name}", Command: "nopacs quarantine show {tenant} {name} --header",
			Topic: string(topicQuarantine), need: operatorPlain, Methods: []string{"QuarantineService.GetQuarantinedFile"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newHeldHeader(c, a.tenant, a.name, false) }},
	}...)
}
