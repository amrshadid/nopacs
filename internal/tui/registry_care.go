// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// carePlaces are the places of keeping a tenant's archive whole and right:
// retention and its holds, the corrections made to the catalog and the
// findings of the scrub that checks every file.
func carePlaces() []Place {
	adminPlain := need{role: v1.Role_ROLE_ADMIN, plain: true}
	return []Place{
		{ID: "tenant/retention", Parent: "tenant", Words: "retention", Title: "Retention of {tenant}", Group: "Care", Key: "i", Command: "nopacs retention clock {tenant}",
			Topic: string(topicRetention), need: readerNeed, jump: true,
			Methods: []string{"MonitorService.GetStatus", "RetentionService.ListRetentionRules", "RetentionService.ListDueStudies"},
			open:    byTenant(newRetentionSummary)},
		{ID: "tenant/retention/rules", Parent: "tenant/retention", Words: "retention rules", Title: "Retention rules of {tenant}", Command: "nopacs retention rule list {tenant}",
			Topic: string(topicRetention), need: readerNeed, jump: true, rows: "rule", Methods: []string{"RetentionService.ListRetentionRules"},
			open: byTenant(newRuleList)},
		{ID: "tenant/retention/rule", Parent: "tenant/retention/rules", Words: "retention rule", Title: "Rule {name}", Command: "nopacs retention rule show {tenant} {name}",
			Topic: string(topicRetention), need: readerNeed, thing: "rule", Methods: []string{"RetentionService.GetRetentionRule"},
			open: rowOf(newRuleList)},
		{ID: "tenant/retention/add", Parent: "tenant/retention/rules", Words: "add retention rule", Title: "Create a retention rule", Command: "nopacs retention rule create {tenant}",
			Topic: string(topicRetention), need: adminNeed, jump: true, Undo: "nopacs retention rule delete TENANT NAME",
			Methods: []string{"RetentionService.CreateRetentionRule", "RetentionService.UpdateRetentionRule", "ReceiverService.ListReceivers", "StorageService.ListStorages", "RouteService.ListRuleSets"},
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return nil, newRuleFlow(c, a.tenant, nil, false) }},
		{ID: "tenant/retention/change", Parent: "tenant/retention/rule", Words: "change retention rule", Title: "Change rule {name}", Command: "nopacs retention rule update {tenant} {name}",
			Topic: string(topicRetention), need: adminNeed, Undo: "nopacs retention rule update TENANT NAME with the values it had",
			Methods: []string{"RetentionService.UpdateRetentionRule", "ReceiverService.ListReceivers", "StorageService.ListStorages", "RouteService.ListRuleSets"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, newRuleFlow(c, a.tenant, &v1.RetentionRule{Name: a.name}, false)
			}},
		{ID: "tenant/retention/remove", Parent: "tenant/retention/rule", Words: "remove retention rule", Title: "Remove rule {name}", Command: "nopacs retention rule delete {tenant} {name}",
			Topic: string(topicRetention), need: adminNeed, Undo: "nopacs retention rule create TENANT NAME with the values it had",
			Methods: []string{"RetentionService.DeleteRetentionRule"},
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newRemoveRule(c, a.tenant, a.name, 0) }},
		{ID: "tenant/retention/due", Parent: "tenant/retention", Words: "due studies", Title: "Studies due in {tenant}", Command: "nopacs retention due {tenant}",
			Topic: string(topicRetention), need: readerNeed, jump: true, Methods: []string{"RetentionService.ListDueStudies"},
			open: listByName(newDueList)},
		{ID: "tenant/retention/dispose", Parent: "tenant/retention/due", Words: "dispose", Title: "Dispose of what is due under {name}", Command: "nopacs retention dispose {tenant} --rule {name}",
			Topic: string(topicRetention), need: adminPlain, Undo: "cannot be undone: a disposed study is gone from every storage",
			Methods: []string{"RetentionService.Dispose"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newDisposeReason(c, a.tenant, a.name, nil), nil
			}},
		{ID: "tenant/retention/clock", Parent: "tenant/retention", Words: "confirm clock", Title: "Confirm the time for {tenant}", Command: "nopacs retention clock {tenant} --confirm",
			Topic: string(topicClocks), need: instNeed, Undo: "cannot be undone: retention runs again from the time confirmed",
			Methods: []string{"RetentionService.ConfirmClock"},
			open:    formOf(newConfirmClock)},

		{ID: "tenant/holds", Parent: "tenant", Words: "holds", Title: "Holds of {tenant}", Group: "Care", Key: "l", Command: "nopacs hold list {tenant}",
			Topic: string(topicHolds), need: operatorNeed, jump: true, rows: "hold", Methods: []string{"RetentionService.ListHolds"},
			open: byTenant(newHoldList)},
		{ID: "tenant/hold", Parent: "tenant/holds", Words: "hold", Title: "Hold {name}", Command: "nopacs hold show {tenant} {name}",
			Topic: string(topicHolds), need: operatorNeed, thing: "hold", Methods: []string{"RetentionService.GetHold"},
			open: rowOf(newHoldList)},
		{ID: "tenant/hold/place", Parent: "tenant/holds", Words: "place hold", Title: "Place a hold in {tenant}", Command: "nopacs hold place {tenant}",
			Topic: string(topicHolds), need: adminNeed, jump: true, Undo: "nopacs hold release TENANT ID",
			Methods: []string{"RetentionService.PlaceHold", "CatalogService.GetPatient", "CatalogService.GetStudy", "CatalogService.GetSeries"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				if a.name != "" {
					return newHoldRowsForm(c, a.tenant, a.name), nil
				}
				return newPlaceHold(c, a.tenant), nil
			}},
		{ID: "tenant/hold/release", Parent: "tenant/hold", Words: "release hold", Title: "Release hold {name}", Command: "nopacs hold release {tenant} {name}",
			Topic: string(topicHolds), need: adminNeed, Undo: "nopacs hold place TENANT with the same studies and reason",
			Methods: []string{"RetentionService.ReleaseHold"},
			open:    formByName(newReleaseHold)},

		{ID: "tenant/corrections", Parent: "tenant", Words: "corrections", Title: "Corrections of {tenant}", Group: "Care", Key: "x", Command: "nopacs correction list {tenant}",
			Topic: string(topicCorrections), need: operatorNeed, jump: true, rows: "correction", Methods: []string{"CorrectionService.ListCorrections"},
			open: byTenant(newCorrectionList)},
		{ID: "tenant/correction", Parent: "tenant/corrections", Words: "correction", Title: "Correction {name}", Command: "nopacs correction show {tenant} {name}",
			Topic: string(topicCorrections), need: operatorNeed, thing: "correction", Methods: []string{"CorrectionService.GetCorrection"},
			open: rowOf(newCorrectionList)},
		{ID: "tenant/rejections", Parent: "tenant/corrections", Words: "rejections rejection notes iocm", Title: "Rejection notes of {tenant}", Command: "nopacs rejection list {tenant}",
			Topic: string(topicCorrections), need: readerNeed, rows: "rejection", Methods: []string{"RejectionService.ListRejections"},
			open: byTenant(newRejectionList)},
		{ID: "tenant/rejection", Parent: "tenant/rejections", Words: "rejection", Title: "Rejection {name}", Command: "nopacs rejection show {tenant} {name}",
			Topic: string(topicCorrections), need: readerNeed, thing: "rejection", Methods: []string{"RejectionService.GetRejection"},
			open: rowOf(newRejectionList)},
		{ID: "tenant/rejection/undo", Parent: "tenant/rejection", Words: "undo rejection", Title: "Undo rejection {name}", Command: "nopacs rejection undo {tenant} {name}",
			Topic: string(topicCorrections), need: writerNeed, Undo: "the sender sends the rejection note again", Methods: []string{"RejectionService.UndoRejection"},
			open: formByName(newRejectionUndoForm)},
		{ID: "tenant/correction/delete", Parent: "tenant/corrections", Words: "delete study series", Title: "Delete data in {tenant}", Command: "nopacs correction delete {tenant}",
			Topic: string(topicCorrections), need: adminPlain, jump: true, Undo: "nopacs correction undo TENANT ID, until it is purged",
			Methods: []string{"CorrectionService.Delete"},
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newDeleteFormOf(c, a.tenant, a.name), nil }},
		{ID: "tenant/correction/relabel", Parent: "tenant/corrections", Words: "relabel", Title: "Relabel data in {tenant}", Command: "nopacs correction relabel {tenant}",
			Topic: string(topicCorrections), need: adminPlain, jump: true, Undo: "nopacs correction undo TENANT ID",
			Methods: []string{"CorrectionService.Relabel", "CatalogService.GetPatient", "CatalogService.GetStudy", "CatalogService.GetSeries"},
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newRelabelForm(c, a.tenant, a.name), nil }},
		{ID: "tenant/correction/replace", Parent: "tenant/corrections", Words: "replace file", Title: "Replace an instance in {tenant}", Command: "nopacs correction replace {tenant}",
			Topic: string(topicCorrections), need: adminPlain, jump: true, Undo: "nopacs correction undo TENANT ID",
			Methods: []string{"CorrectionService.Replace", "QuarantineService.ListQuarantinedFiles"},
			open:    flowOf(newReplaceFlow)},
		{ID: "tenant/correction/undo", Parent: "tenant/correction", Words: "undo correction", Title: "Undo correction {name}", Command: "nopacs correction undo {tenant} {name}",
			Topic: string(topicCorrections), need: adminPlain, Undo: "the correction made again", Methods: []string{"CorrectionService.UndoCorrection"},
			open: formByName(newUndoForm)},
		{ID: "tenant/correction/purge", Parent: "tenant/correction", Words: "purge correction", Title: "Purge correction {name}", Command: "nopacs correction purge {tenant} {name}",
			Topic: string(topicCorrections), need: adminPlain, Undo: "cannot be undone: the files kept for an undo are removed",
			Methods: []string{"CorrectionService.PurgeCorrection"},
			open:    formByName(newPurgeForm)},
		{ID: "tenant/correction/allow", Parent: "tenant/correction", Words: "allow arrivals", Title: "Allow arrivals of {name}", Command: "nopacs correction allow {tenant} {name}",
			Topic: string(topicCorrections), need: adminNeed, Undo: "cannot be undone: files that arrived meanwhile are archived",
			Methods: []string{"CorrectionService.AllowArrivals"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newAllowArrivalsForm(c, a.tenant, &v1.Correction{Id: a.name}), nil
			}},

		{ID: "tenant/jobs/deid", Parent: "tenant/jobs", Words: "check de-identification dry run", Title: "De-identification job in {tenant}", Command: "nopacs deid check {tenant}",
			Topic: string(topicJobs), need: operatorNeed, jump: true, Undo: "nopacs job cancel TENANT ID while it runs",
			Methods: []string{"JobService.CreateJob", "ProfileService.ListProfiles", "ProfileService.ListProfileVersions", "CatalogService.GetPatient", "CatalogService.GetStudy", "CatalogService.GetSeries"},
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return nil, newDeidJobFlow(c, a.tenant, a.name) }},

		{ID: "tenant/findings", Parent: "tenant", Words: "findings", Title: "Scrub findings of {tenant}", Group: "Care", Key: "f", Command: "nopacs job findings {tenant}",
			Topic: string(topicFindings), need: operatorNeed, jump: true, rows: "finding", Methods: []string{"CorrectionService.ListScrubFindings"},
			open: byTenant(newFindingList)},
		{ID: "tenant/findings/scrub", Parent: "tenant/findings", Words: "scrub now", Title: "Scrub {tenant}", Command: "nopacs job scrub {tenant}",
			Topic: string(topicFindings), need: operatorNeed, Undo: "nopacs job cancel TENANT ID while it runs", Methods: []string{"JobService.CreateJob"},
			open: flowOf(newScrubFlow)},
		{ID: "tenant/findings/rebuild", Parent: "tenant/findings", Words: "rebuild catalog", Title: "Rebuild the catalog of {tenant}", Command: "nopacs job rebuild {tenant}",
			Topic: string(topicFindings), need: operatorNeed, Undo: "nopacs job cancel TENANT ID while it runs", Methods: []string{"JobService.CreateJob"},
			open: flowOf(newRebuildFlow)},
	}
}
