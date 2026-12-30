// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// tenantPlaces are the places of one tenant as a whole: its screen, its
// status, settings, grants, audit, webhooks and worklist, and its removal.
// The tenant's screen lists every place under it that has a group and a
// letter, in this order within each group.
func tenantPlaces() []Place {
	return []Place{
		{ID: "tenant", Parent: "tenants", Words: "tenant", Title: "Tenant {tenant}", Command: "nopacs tenant show {tenant}", Topic: string(topicTenant),
			need: anyGrantNeed, jump: true,
			Methods: []string{"TenantService.GetTenant", "MonitorService.GetStatus", "ReceiverService.ListReceivers", "SenderService.ListSenders", "NodeService.ListNodes"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newTenantDetail(c, &v1.Tenant{Name: a.tenant}, true)
			}},
		{ID: "tenant/setup", Parent: "tenant", Words: "next steps", Title: "Next steps for {tenant}", Command: "nopacs storage create {tenant}",
			Topic: string(topicTenants), need: adminNeed, Methods: []string{"ReceiverService.ListReceivers", "StorageService.ListStorages"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newTenantSetup(c, a.tenant, "ready") }},
		{ID: "tenant/status", Parent: "tenant", Words: "status", Title: "Status of {tenant}", Group: "Care", Key: "S", Command: "nopacs tenant status {tenant}",
			Topic: string(topicStatus), need: readerNeed, jump: true, Methods: []string{"MonitorService.GetStatus", "MonitorService.Watch"},
			open: byTenant(newStatus)},
		{ID: "tenant/settings", Parent: "tenant", Words: "settings", Title: "Settings of tenant {tenant}", Group: "Admin", Key: "s", Command: "nopacs setting list --tenant {tenant}",
			Topic: string(topicTenantSetting), need: readerNeed, jump: true, Undo: "nopacs setting set NAME VALUE --tenant TENANT with the value it had, or nopacs setting unset NAME --tenant TENANT",
			Methods: []string{"SettingsService.ListSettingDefinitions", "SettingsService.ListSettings", "SettingsService.SetSetting", "SettingsService.UnsetSetting"},
			open:    byTenant(newTenantSettings)},
		{ID: "tenant/grants", Parent: "tenant", Words: "grants", Title: "Grants on tenant {tenant}", Group: "Admin", Key: "g", Command: "nopacs grant list --tenant {tenant}",
			Topic: string(topicGrants), need: adminNeed, jump: true, Methods: []string{"AccessService.ListGrants"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newGrantList(c, grantFilter{scope: tenantScope(a.tenant)})
			}},
		{ID: "tenant/grants/set", Parent: "tenant/grants", Words: "set a role", also: "add grant", Title: "Set a role on tenant {tenant}", Command: "nopacs grant set",
			Topic: string(topicGrants), need: adminNeed, jump: true, Undo: "nopacs grant set KEY --role ROLE --tenant TENANT with the role it had, or nopacs grant unset KEY --tenant TENANT",
			Methods: []string{"AccessService.SetGrant", "AccessService.ListKeys"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, newSetGrant(c, grantFilter{scope: tenantScope(a.tenant)})
			}},
		{ID: "tenant/grants/unset", Parent: "tenant/grants", Words: "remove a grant", Title: "Remove a grant", Command: "nopacs grant unset {name}",
			Topic: string(topicGrants), need: adminNeed, Undo: "nopacs grant set KEY --role ROLE --tenant TENANT with the role it had",
			Methods: []string{"AccessService.UnsetGrant"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newUnsetGrant(c, &v1.Grant{KeyId: a.name, Scope: tenantScope(a.tenant), Role: v1.Role_ROLE_READER})
			}},
		{ID: "tenant/audit", Parent: "tenant", Words: "audit", Title: "Audit log of tenant {tenant}", Group: "Admin", Key: "A", Command: "nopacs audit list --tenant {tenant}",
			Topic: string(topicAudit), need: adminNeed, jump: true, Methods: []string{"AuditService.ListAuditEntries", "AccessService.ListKeys", "MonitorService.Watch"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newAuditList(c, tenantScope(a.tenant)) }},
		{ID: "tenant/seal", Parent: "tenant", Words: "audit seal", Title: "Audit seal of tenant {tenant}", Group: "Admin", Key: "v", Command: "nopacs audit verify --tenant {tenant}",
			Topic: string(topicAudit), need: adminNeed, jump: true, Methods: []string{"AuditSealService.VerifyAudit"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newSealVerify(c, tenantScope(a.tenant)) }},
		{ID: "tenant/checkpoints", Parent: "tenant/seal", Words: "audit checkpoints", Title: "Audit checkpoints of tenant {tenant}", Command: "nopacs audit checkpoints --tenant {tenant}",
			Topic: string(topicAudit), need: adminNeed, Methods: []string{"AuditSealService.ListAuditCheckpoints"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newCheckpointList(c, tenantScope(a.tenant)) }},
		{ID: "tenant/remove", Parent: "tenant", Words: "remove", Title: "Delete tenant {tenant}", Group: "Admin", Key: "d", Command: "nopacs tenant delete {tenant}",
			Topic: string(topicTenant), need: need{installation: true, plain: true},
			Undo:    "cannot be undone: the tenant's catalog and its archived files are removed",
			Methods: []string{"TenantService.DeleteTenant"},
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newDeleteTenant(c, a.tenant, 2) }},
		{ID: "tenant/reclaim", Parent: "tenant", Words: "take back", Title: "Take back tenant {tenant}", Group: "Admin", Key: "H", Command: "nopacs tenant reclaim {tenant}",
			Topic: string(topicTenant), need: need{local: true}, Undo: "nopacs tenant export {tenant} --out FILE --key-out FILE hands it off again",
			Methods: []string{"TenantService.ReclaimTenant"},
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newReclaimTenant(c, a.tenant), nil }},
		{ID: "tenant/export", Parent: "tenant", Words: "hand off", Title: "Hand off tenant {tenant}", Group: "Admin", Key: "X", Command: "nopacs tenant export {tenant}",
			Topic: string(topicTenant), need: need{installation: true, plain: true}, Undo: "nopacs tenant reclaim {tenant}, on the server's machine, while no import took it over",
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newExportInfo(c, a.tenant), nil }},
		{ID: "tenant/bag", Parent: "tenant", Words: "check a bag", Title: "Check a bag against {tenant}", Group: "Data out", Key: "B", Command: "nopacs dataset check {tenant}",
			Topic: string(topicDownload), need: readerNeed, jump: true, Methods: []string{"CorrectionService.ResolveInstances"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newBagCheck(c, a.tenant), nil }},
		{ID: "tenant/webhooks", Parent: "tenant", Words: "webhooks", Title: "Webhooks of {tenant}", Group: "Data out", Key: "W", Command: "nopacs webhook list {tenant}",
			Topic: string(topicWebhooks), need: readerNeed, jump: true, rows: "webhook",
			Methods: []string{"WebhookService.ListWebhooks", "WebhookService.PauseWebhook"},
			open:    byTenant(newWebhookList)},
		{ID: "tenant/webhook", Parent: "tenant/webhooks", Words: "webhook", Title: "Webhook {name}", Command: "nopacs webhook show {tenant} {name}",
			Topic: string(topicWebhooks), need: readerNeed, jump: true, thing: "webhook",
			Methods: []string{"WebhookService.GetWebhook", "WebhookService.PauseWebhook"},
			open:    rowOf(newWebhookList)},
		{ID: "tenant/webhook/add", Parent: "tenant/webhooks", Words: "add webhook", Title: "Add a webhook to {tenant}", Command: "nopacs webhook create {tenant}",
			Topic: string(topicWebhooks), need: need{role: v1.Role_ROLE_ADMIN, plain: true}, jump: true, Undo: "nopacs webhook delete TENANT NAME",
			Methods: []string{"WebhookService.CreateWebhook"},
			open:    flowOf(newAddWebhookFlow)},
		{ID: "tenant/webhook/change", Parent: "tenant/webhook", Words: "change webhook", Title: "Change webhook {name}", Command: "nopacs webhook update {tenant} {name}",
			Topic: string(topicWebhooks), need: need{role: v1.Role_ROLE_ADMIN, plain: true}, Undo: "nopacs webhook update TENANT NAME with the values it had",
			Methods: []string{"WebhookService.UpdateWebhook"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, newEditWebhookFlow(c, a.tenant, a.name)
			}},
		{ID: "tenant/webhook/remove", Parent: "tenant/webhook", Words: "remove webhook", Title: "Delete webhook {name}", Command: "nopacs webhook delete {tenant} {name}",
			Topic: string(topicWebhooks), need: adminNeed, Undo: "cannot be undone: a webhook made again has a new secret, and events missed meanwhile are not delivered",
			Methods: []string{"WebhookService.DeleteWebhook"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newDeleteWebhook(c, a.tenant, a.name, 1), nil
			}},
		{ID: "tenant/webhook/rotate", Parent: "tenant/webhook", Words: "rotate webhook secret", Title: "Rotate the secret of webhook {name}", Command: "nopacs webhook rotate {tenant} {name}",
			Topic: string(topicWebhooks), need: need{role: v1.Role_ROLE_ADMIN, plain: true}, Undo: "cannot be undone: the old secret is no longer kept; the receiver takes the new one",
			Methods: []string{"WebhookService.RotateWebhookSecret"},
			open:    formByName(newRotateWebhook)},
		{ID: "tenant/webhook/resume", Parent: "tenant/webhook", Words: "resume webhook", Title: "Resume webhook {name}", Command: "nopacs webhook resume {tenant} {name}",
			Topic: string(topicWebhooks), need: adminNeed, Undo: "nopacs webhook pause TENANT NAME",
			Methods: []string{"WebhookService.ResumeWebhook"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newResumeWebhook(c, a.tenant, &v1.Webhook{Name: a.name}), nil
			}},
		{ID: "tenant/webhook/skip", Parent: "tenant/webhook", Words: "skip webhook event", Title: "Skip the next event of webhook {name}", Command: "nopacs webhook skip {tenant} {name}",
			Topic: string(topicWebhooks), need: adminNeed, Undo: "cannot be undone: a skipped event is not delivered again",
			Methods: []string{"WebhookService.SkipWebhookEvent"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newSkipWebhook(c, a.tenant, &v1.Webhook{Name: a.name}), nil
			}},
		{ID: "tenant/webhook/test", Parent: "tenant/webhook", Words: "test webhook", Title: "Test of webhook {name}", Command: "nopacs webhook test {tenant} {name}",
			Topic: string(topicWebhooks), need: adminNeed, Methods: []string{"WebhookService.TestWebhook"},
			open: listByName(newWebhookTest)},
		{ID: "tenant/webhook/deliveries", Parent: "tenant/webhook", Words: "webhook deliveries", Title: "Deliveries of webhook {name}", Command: "nopacs webhook deliveries {tenant} {name}",
			Topic: string(topicWebhooks), need: readerNeed, Methods: []string{"WebhookService.ListWebhookDeliveries"},
			open: listByName(newWebhookDeliveries)},
		{ID: "tenant/worklist", Parent: "tenant", Words: "worklist", Title: "Worklist of {tenant}", Group: "Data in", Key: "O", Command: "nopacs worklist list {tenant}",
			Topic: string(topicWorklist), need: readerNeed, jump: true, Methods: []string{"WorklistService.ListSteps", "MonitorService.Watch"},
			open: byTenant(newWorklist)},
		{ID: "tenant/worklist/add", Parent: "tenant/worklist", Words: "schedule step", Title: "Schedule a step in {tenant}", Command: "nopacs worklist create {tenant}",
			Topic: string(topicWorklist), need: need{role: v1.Role_ROLE_WRITER}, jump: true, Undo: "nopacs worklist cancel TENANT ID",
			Methods: []string{"WorklistService.CreateStep", "WorklistService.UpdateStep", "ReceiverService.ListReceivers"},
			open:    flowOf(newStepFieldsFlow)},
		{ID: "tenant/worklist/json", Parent: "tenant/worklist", Words: "schedule step from DICOM JSON", Title: "Schedule a step in {tenant} from DICOM JSON", Command: "nopacs worklist create {tenant} --file STEP.json",
			Topic: string(topicWorklist), need: need{role: v1.Role_ROLE_WRITER}, Undo: "nopacs worklist cancel TENANT ID",
			Methods: []string{"WorklistService.CreateStep"},
			open:    formOf(func(c *ctx, tenant string) screen { return newStepForm(c, tenant, nil) })},
		{ID: "tenant/worklist/step", Parent: "tenant/worklist", Words: "worklist step", Title: "Values of step {name}", Command: "nopacs worklist show {tenant} {name}",
			Topic: string(topicWorklist), need: readerNeed, Methods: []string{"WorklistService.GetStep"},
			open: listByName(newStepValues)},
		{ID: "tenant/worklist/cancel", Parent: "tenant/worklist", Words: "cancel step", Title: "Cancel step {name}", Command: "nopacs worklist cancel {tenant} {name}",
			Topic: string(topicWorklist), need: need{role: v1.Role_ROLE_WRITER}, Undo: "cannot be undone: a canceled step is scheduled again as a new one",
			Methods: []string{"WorklistService.CancelStep"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newCancelStep(c, a.tenant, a.name, 1), nil
			}},
	}
}
