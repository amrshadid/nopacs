// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// withTemplate finds the template a place names (by its manufacturer, and its
// model when a second name is given), then runs what with it: the screens
// that change or remove a template need the template as the server holds it.
func withTemplate(c *ctx, a placeArgs, what func(c *ctx, t *v1.PixelTemplate) tea.Cmd) tea.Cmd {
	return readThen(c, "Pixel template of "+clean(a.name), "nopacs deid template list "+clean(a.tenant), topicTemplates,
		func(ctx context.Context, cl *client.Client) (any, error) {
			all, _, err := listTemplates(ctx, cl, a.tenant)
			return all, err
		}, func(c *ctx, v any) (screen, tea.Cmd) {
			all, _ := v.([]*v1.PixelTemplate)
			for _, t := range all {
				if strings.EqualFold(t.GetManufacturer(), a.name) && (a.other == "" || strings.EqualFold(t.GetModel(), a.other)) {
					return nil, what(c, t)
				}
			}
			return nil, say("the tenant has no pixel template of " + clean(a.name))
		})
}

// templatePlaces are the places of a tenant's pixel templates, the coverage
// report, the re-run of a profile version, the lookup tables and the codes of
// a value.
func templatePlaces() []Place {
	adminPlain := need{role: v1.Role_ROLE_ADMIN, plain: true}
	operatorPlain := need{role: v1.Role_ROLE_OPERATOR, plain: true}
	tryMethods := []string{"ProfileService.ListProfiles", "ProfileService.ListProfileVersions", "ProfileService.TryProfile", "QuarantineService.ListQuarantinedFiles", "DataService.ReadFiles"}
	return []Place{
		{ID: "tenant/templates", Parent: "tenant", Words: "pixel templates", Title: "Pixel templates of {tenant}", Group: "De-identify", Key: "z", Command: "nopacs deid template list {tenant}",
			Topic: string(topicTemplates), need: operatorNeed, jump: true, rows: "template", Methods: []string{"DeidService.ListPixelTemplates"},
			open: byTenant(newTemplateList)},
		{ID: "tenant/template", Parent: "tenant/templates", Words: "pixel template", Title: "Pixel template of {name}", Command: "nopacs deid template list {tenant}",
			Topic: string(topicTemplates), need: operatorNeed, thing: "template",
			Methods: []string{"DeidService.ListPixelTemplates", "QuarantineService.ListQuarantinedFiles"},
			open:    rowOf(newTemplateList)},
		{ID: "tenant/templates/add", Parent: "tenant/templates", Words: "add pixel templates", Title: "Add pixel templates to {tenant}", Command: "nopacs deid template create {tenant}",
			Topic: string(topicTemplates), need: adminPlain, jump: true, Undo: "nopacs deid template delete TENANT --manufacturer M --model M --rows N --columns N",
			Methods: append([]string{"DeidService.ListPixelTemplates", "DeidService.CreatePixelTemplates", "QuarantineService.GetQuarantinedFile"}, tryMethods...),
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return nil, newAddTemplateFlow(c, a.tenant, a.name) }},
		{ID: "tenant/template/change", Parent: "tenant/template", Words: "change pixel template", Title: "Rectangles of {name}", Command: "nopacs deid template update {tenant}",
			Topic: string(topicTemplates), need: adminPlain, Undo: "nopacs deid template update TENANT with the rectangles it had",
			Methods: append([]string{"DeidService.ListPixelTemplates", "DeidService.UpdatePixelTemplate"}, tryMethods...),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, withTemplate(c, a, func(c *ctx, t *v1.PixelTemplate) tea.Cmd { return newChangeTemplateFlow(c, a.tenant, t) })
			}},
		{ID: "tenant/template/remove", Parent: "tenant/template", Words: "remove pixel template", Title: "Delete the template of {name}", Command: "nopacs deid template delete {tenant}",
			Topic: string(topicTemplates), need: adminPlain, Undo: "nopacs deid template create TENANT with the device, size and rectangles it had",
			Methods: []string{"DeidService.ListPixelTemplates", "DeidService.DeletePixelTemplate"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, withTemplate(c, a, func(c *ctx, t *v1.PixelTemplate) tea.Cmd { return newRemoveTemplateFlow(c, a.tenant, t, 1) })
			}},
		{ID: "tenant/template/preview", Parent: "tenant/template", Words: "preview pixel template", Title: "Preview {name}", Command: "nopacs profile try {tenant} --profile P@N FILE",
			Topic: string(topicTemplates), need: operatorPlain,
			Methods: append([]string{"DeidService.ListPixelTemplates"}, tryMethods...),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, withTemplate(c, a, func(c *ctx, t *v1.PixelTemplate) tea.Cmd {
					return newPreviewFlow(c, &templateDraft{tenant: a.tenant, t: t, orig: t, readOnly: true, depth: 2})
				})
			}},
		{ID: "tenant/template/held", Parent: "tenant/template", Words: "release held files of device", Title: "Decide the held files of this device", Command: "nopacs quarantine release {tenant} --all --cause no_pixel_template",
			Topic: string(topicQuarantine), need: need{role: v1.Role_ROLE_OPERATOR, plain: true}, Undo: "cannot be undone: a released file is archived",
			Methods: []string{"DeidService.ListPixelTemplates", "QuarantineService.DecideQuarantinedFiles"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, withTemplate(c, a, func(c *ctx, t *v1.PixelTemplate) tea.Cmd {
					return push(newDecideFiltered(c, a.tenant, deviceFilter(a.tenant, t), "the held files of this device"), nil)
				})
			}},

		{ID: "tenant/coverage", Parent: "tenant", Words: "coverage", Title: "De-identification coverage of {tenant}", Group: "Care", Key: "C", Command: "nopacs deid coverage {tenant}",
			Topic: string(topicCoverage), need: operatorNeed, jump: true, Methods: []string{"DeidService.GetCoverage", "MonitorService.Watch"},
			open: byTenant(newCoverage)},
		{ID: "tenant/coverage/refresh", Parent: "tenant/coverage", Words: "refresh coverage", Title: "Build the coverage report of {tenant}", Command: "nopacs deid coverage {tenant} --refresh",
			Topic: string(topicCoverage), need: operatorNeed, Undo: "cannot be undone: the report before it stands until the job ends", Methods: []string{"DeidService.RefreshCoverage"},
			open: formOf(newRefreshCoverage)},

		{ID: "tenant/profile/rerun", Parent: "tenant/profiles", Words: "rerun profile", Title: "Re-run a profile over {tenant}", Command: "nopacs deid rerun {tenant} --profile {name} --preview",
			Topic: string(topicProfiles), need: adminPlain, Undo: "nopacs deid rerun TENANT --profile NAME@N with the version it had: each run keeps the revision before it",
			Methods: []string{"JobService.CreateJob", "ProfileService.ListProfiles", "ProfileService.ListProfileVersions", "CatalogService.GetPatient", "CatalogService.GetStudy", "CatalogService.GetSeries"},
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return nil, newRerunFlow(c, a.tenant, a.name) }},

		{ID: "tenant/lookup", Parent: "tenant", Words: "lookups", Title: "Lookup tables of {tenant}", Group: "De-identify", Key: "L", Command: "nopacs profile lookup list {tenant}",
			Topic: string(topicLookup), need: operatorNeed, jump: true, rows: "lookup table", Methods: []string{"DeidService.ListLookupTables"},
			open: byTenant(newLookupList)},
		{ID: "tenant/lookup/add", Parent: "tenant/lookup", Words: "add lookup codes", Title: "Add codes to a lookup table of {tenant}", Command: "nopacs profile lookup import {tenant} TABLE FILE",
			Topic: string(topicLookup), need: adminPlain, Undo: "cannot be undone: a code stays in its table; a wrong one is corrected by a file the server accepts for it",
			Methods: []string{"DeidService.ListLookupTables", "DeidService.ImportLookupCodes"},
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return nil, newLookupImportFlow(c, a.tenant, a.name) }},
		{ID: "tenant/deid/code", Parent: "tenant", Words: "codes", Title: "Find the codes of a value in {tenant}", Group: "De-identify", Key: "K", Command: "nopacs deid code {tenant} --attribute NAME --value -",
			Topic: string(topicLookup), need: adminPlain, jump: true, Methods: []string{"DeidService.Code"},
			open: formOf(newCodeForm)},
	}
}
