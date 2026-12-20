// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// ruleSetVersion reads the version of a rule set a place was opened with, 0
// when none was given: the screens then ask for it.
func ruleSetVersion(a placeArgs) int32 {
	n, _ := strconv.ParseInt(a.other, 10, 32)
	return int32(n)
}

// nodePlaces are the places of a tenant's DICOM nodes: the receivers that let
// studies in, the senders it sends to, the archives it queries and pulls
// from, and the routes of a receiver.
func nodePlaces() []Place {
	adminPlain := need{role: v1.Role_ROLE_ADMIN, plain: true}
	operatorPlain := need{role: v1.Role_ROLE_OPERATOR, plain: true}
	return []Place{
		{ID: "tenant/nodes", Parent: "tenant", Words: "nodes", Title: "DICOM nodes of {tenant}", Group: "Explore", Key: "N", Command: "nopacs receiver list {tenant}",
			Topic: string(topicNodes), need: readerNeed, jump: true, rows: "node",
			Methods: []string{"NodeService.ListNodes", "ReceiverService.ListReceivers", "SenderService.ListSenders"},
			open:    byTenant(newNodeList)},
		{ID: "tenant/node", Parent: "tenant/nodes", Words: "node", Title: "Node {name}", Command: "nopacs node show {tenant} {name}",
			Topic: string(topicNodes), need: readerNeed, jump: true, thing: "node", Methods: []string{"NodeService.GetNode"},
			open: rowOf(newNodeList)},
		{ID: "tenant/node/add", Parent: "tenant/nodes", Words: "add node receiver sender", Title: "Add a DICOM node to {tenant}", Command: "nopacs receiver create {tenant}",
			Topic: string(topicNodes), need: adminNeed, jump: true, open: formOf(newAddNode)},
		{ID: "tenant/node/new", Parent: "tenant/nodes", Words: "add pull node", Title: "Add a node to {tenant}", Command: "nopacs node create {tenant}",
			Topic: string(topicNodes), need: adminPlain, jump: true, Undo: "nopacs node delete TENANT NAME",
			Methods: with(choiceMethods, "NodeService.CreateNode"),
			open:    flowOf(newAddNodeFlow)},
		{ID: "tenant/node/change", Parent: "tenant/node", Words: "change node", Title: "Change node {name}", Command: "nopacs node update {tenant} {name}",
			Topic: string(topicNodes), need: adminPlain, Undo: "nopacs node update TENANT NAME with the values it had",
			Methods: with(choiceMethods, "NodeService.UpdateNode"),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, newEditNodeFlow(c, a.tenant, a.name)
			}},
		{ID: "tenant/node/remove", Parent: "tenant/node", Words: "remove node", Title: "Remove node {name}", Command: "nopacs node delete {tenant} {name}",
			Topic: string(topicNodes), need: adminPlain, Undo: "nopacs node create TENANT NAME with the values it had",
			Methods: []string{"NodeService.DeleteNode"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newRemoveNode(c, a.tenant, a.name, 1), nil
			}},
		{ID: "tenant/node/echo", Parent: "tenant/node", Words: "echo node", Title: "Try of node {name}", Command: "nopacs node echo {tenant} {name}",
			Topic: string(topicNodes), need: operatorNeed, Methods: []string{"NodeService.EchoNode"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newNodeEcho(c, a.tenant, &v1.Node{Name: a.name}) }},
		{ID: "tenant/node/query", Parent: "tenant/node", Words: "query node", Title: "Ask a node of {tenant}", Command: "nopacs node query {tenant} {name}",
			Topic: string(topicQuery), need: operatorPlain, jump: true, Methods: with(choiceMethods, "MonitorService.Watch", "NodeService.Query"),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) { return nil, newQueryFlow(c, a.tenant, a.name) }},
		{ID: "tenant/node/retrieve", Parent: "tenant/node", Words: "retrieve from node", Title: "Pull studies into {tenant}", Command: "nopacs node retrieve {tenant} {name}",
			Topic: string(topicRetrieve), need: operatorPlain, jump: true, Undo: "nopacs correction delete TENANT STUDY for a study retrieved by mistake",
			Methods: with(choiceMethods, "NodeService.Retrieve"),
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return nil, newRetrieveFlow(c, a.tenant, a.name, nil) }},

		{ID: "tenant/receivers", Parent: "tenant", Words: "receivers", Title: "Receivers of {tenant}", Group: "Data in", Key: "r", Command: "nopacs receiver list {tenant}",
			Topic: string(topicReceivers), need: readerNeed, jump: true, rows: "receiver", Methods: []string{"ReceiverService.ListReceivers"},
			open: byTenant(newReceiverList)},
		{ID: "tenant/receiver", Parent: "tenant/receivers", Words: "receiver", Title: "Receiver {name}", Command: "nopacs receiver show {tenant} {name}",
			Topic: string(topicReceivers), need: readerNeed, jump: true, thing: "receiver", Methods: []string{"MonitorService.Watch", "ReceiverService.GetReceiver"},
			open: rowOf(newReceiverList)},
		{ID: "tenant/receiver/add", Parent: "tenant/receivers", Words: "add receiver", Title: "Add a receiver to {tenant}", Command: "nopacs receiver create {tenant}",
			Topic: string(topicReceivers), need: adminNeed, jump: true, Undo: "nopacs receiver delete TENANT NAME",
			Methods: with(choiceMethods, "ReceiverService.CreateReceiver", "ReceiverService.ListNamingPresets"),
			open:    flowOf(newAddReceiverFlow)},
		{ID: "tenant/receiver/change", Parent: "tenant/receiver", Words: "change receiver", Title: "Change receiver {name}", Command: "nopacs receiver update {tenant} {name}",
			Topic: string(topicReceivers), need: adminNeed, Undo: "nopacs receiver update TENANT NAME with the values it had",
			Methods: with(choiceMethods, "ReceiverService.UpdateReceiver"),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, newEditReceiverFlow(c, a.tenant, &v1.Receiver{Name: a.name})
			}},
		{ID: "tenant/receiver/answers", Parent: "tenant/receiver", Words: "receiver answers", Title: "Change Query/Retrieve of {name}", Command: "nopacs receiver update {tenant} {name}",
			Topic: string(topicReceivers), need: adminPlain, Undo: "nopacs receiver update TENANT NAME with the values it had",
			Methods: with(choiceMethods, "ReceiverService.UpdateReceiver"),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, newBlockFlow(c, a.tenant, &v1.Receiver{Name: a.name, Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{}}}, blockQR)
			}},
		{ID: "tenant/receiver/try", Parent: "tenant/receiver", Words: "try receiver profile", Title: "Try a profile on {name}", Command: "nopacs receiver try-profile {tenant} {name}",
			Topic: string(topicReceivers), need: adminPlain, Methods: with(choiceMethods, "ReceiverService.TryReceiverProfile"),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, newReceiverTrialFlow(c, a.tenant, &v1.Receiver{Name: a.name})
			}},
		{ID: "tenant/receiver/naming", Parent: "tenant/receiver", Words: "naming rule labels visit run", Title: "Naming of {name}", Command: "nopacs receiver update {tenant} {name}",
			Topic: string(topicReceivers), need: readerNeed, Undo: "nopacs receiver update TENANT NAME --naming-preset default, or the rule it had",
			Methods: with(choiceMethods, "ReceiverService.TestNaming", "ReceiverService.ListNamingPresets", "ReceiverService.UpdateReceiver"),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, newNamingFlow(c, a.tenant, &v1.Receiver{Name: a.name})
			}},
		{ID: "tenant/receiver/onoff", Parent: "tenant/receiver", Words: "switch receiver", Title: "Switch {name} on or off", Command: "nopacs receiver update {tenant} {name} --enabled=BOOL",
			Topic: string(topicReceivers), need: adminNeed, Undo: "the same switch again",
			Methods: []string{"ReceiverService.UpdateReceiver", "SenderService.UpdateSender"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newToggleNode(c, a.tenant, nodeRef{receiver: &v1.Receiver{Name: a.name}}), nil
			}},
		{ID: "tenant/receiver/remove", Parent: "tenant/receiver", Words: "remove receiver", Title: "Delete receiver {name}", Command: "nopacs receiver delete {tenant} {name}",
			Topic: string(topicReceivers), need: adminNeed, Undo: "nopacs receiver create TENANT NAME with the values it had",
			Methods: []string{"ReceiverService.DeleteReceiver"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newDeleteReceiver(c, a.tenant, a.name, 1), nil
			}},
		{ID: "tenant/receiver/routes", Parent: "tenant/receiver", Words: "routes", Title: "Routes of {name}", Command: "nopacs route list {tenant} {name}",
			Topic: string(topicRoutes), need: readerNeed, Methods: []string{"RouteService.GetRuleSet"},
			open: listByName(newRouteList)},
		{ID: "tenant/receiver/versions", Parent: "tenant/receiver", Words: "route versions", Title: "Rule sets of {name}", Command: "nopacs route list {tenant} {name}",
			Topic: string(topicRuleSets), need: readerNeed, Methods: []string{"RouteService.ListRuleSets", "RouteService.GetRuleSet"},
			open: listByName(newRuleSetList)},
		{ID: "tenant/receiver/route/new", Parent: "tenant/receiver/versions", Words: "new rule set version", Title: "Make a rule set version for {name}", Command: "nopacs route create {tenant} {name}",
			Topic: string(topicRuleSets), need: adminNeed, Undo: "nothing runs until it is activated; to take it back, nopacs route activate TENANT RECEIVER the version that was active",
			Methods: with(choiceMethods, "RouteService.CreateRuleSet", "RouteService.GetRuleSet", "ProfileService.ListProfileVersions"),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				// From the version the place names, else from the one the receiver runs.
				return newRuleSetEditorFrom(c, a.tenant, a.name, nil, ruleSetVersion(a))
			}},
		{ID: "tenant/receiver/route/file", Parent: "tenant/receiver/versions", Words: "new rule set from file", Title: "Make a rule set version for {name} from a file", Command: "nopacs route create {tenant} {name} FILE",
			Topic: string(topicRuleSets), need: adminNeed, Undo: "nothing runs until it is activated; to take it back, nopacs route activate TENANT RECEIVER the version that was active",
			Methods: []string{"RouteService.CreateRuleSet"},
			open:    formByName(newCreateRuleSetForm)},
		{ID: "tenant/receiver/route/activate", Parent: "tenant/receiver/versions", Words: "activate rule set", Title: "Run rule set {other} on {name}", Command: "nopacs route activate {tenant} {name}",
			Topic: string(topicRuleSets), need: adminNeed, Undo: "nopacs route activate TENANT RECEIVER the version that was active",
			Methods: []string{"RouteService.ActivateRuleSet"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newActivateForm(c, a.tenant, a.name, ruleSetVersion(a), nil, 1), nil
			}},
		{ID: "tenant/receiver/route/force", Parent: "tenant/receiver/versions", Words: "force activate rule set", Title: "Force rule set {other} on {name}", Command: "nopacs route activate {tenant} {name} --force",
			Topic: string(topicRuleSets), need: adminNeed, Undo: "nopacs route activate TENANT RECEIVER the version that was active",
			Methods: []string{"RouteService.ActivateRuleSet"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newForceActivateForm(c, a.tenant, a.name, ruleSetVersion(a), 1), nil
			}},
		{ID: "tenant/receiver/route/explain", Parent: "tenant/receiver/versions", Words: "explain route", Title: "Explain rule set {other} of {name}", Command: "nopacs route explain {tenant} {name}",
			Topic: string(topicRuleSets), need: readerNeed, Methods: []string{"RouteService.ExplainRoute"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newExplainForm(c, a.tenant, a.name, ruleSetVersion(a)), nil
			}},
		{ID: "tenant/receiver/route/dryrun", Parent: "tenant/receiver/versions", Words: "dry run routes", Title: "Try rule set {other} of {name}", Command: "nopacs route dry-run {tenant} {name}",
			Topic: string(topicRuleSets), need: readerNeed, Methods: []string{"RouteService.DryRunRoutes"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newDryRunForm(c, a.tenant, a.name, ruleSetVersion(a), 0), nil
			}},
		{ID: "tenant/receiver/route/hits", Parent: "tenant/receiver/versions", Words: "route hits", Title: "Route hits of {name}", Command: "nopacs route hits {tenant} {name}",
			Topic: string(topicRuleSets), need: readerNeed, Methods: []string{"RouteService.GetRouteHits"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newRouteHits(c, a.tenant, a.name, ruleSetVersion(a))
			}},
		{ID: "tenant/receiver/import", Parent: "tenant/receiver", Words: "import files", Title: "Import files into {tenant}", Command: "nopacs job import {tenant} {name}",
			Topic: string(topicJobs), need: operatorNeed, Undo: "nopacs job cancel TENANT ID while it runs",
			Methods: with(choiceMethods, "JobService.CreateJob"),
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return nil, newImportFlow(c, a.tenant, a.name) }},

		{ID: "tenant/senders", Parent: "tenant", Words: "senders", Title: "Senders of {tenant}", Group: "Data out", Key: "n", Command: "nopacs sender list {tenant}",
			Topic: string(topicSenders), need: readerNeed, jump: true, rows: "sender", Methods: []string{"SenderService.ListSenders"},
			open: byTenant(newSenderList)},
		{ID: "tenant/sender", Parent: "tenant/senders", Words: "sender", Title: "Sender {name}", Command: "nopacs sender show {tenant} {name}",
			Topic: string(topicSenders), need: readerNeed, jump: true, thing: "sender", Methods: []string{"SenderService.GetSender"},
			open: rowOf(newSenderList)},
		{ID: "tenant/sender/add", Parent: "tenant/senders", Words: "add sender dicomweb", Title: "Add a sender to {tenant}", Command: "nopacs sender create {tenant}",
			Topic: string(topicSenders), need: adminPlain, jump: true, Undo: "nopacs sender delete TENANT NAME",
			Methods: with(choiceMethods, "SenderService.CreateSender"),
			open:    flowOf(newAddSenderFlow)},
		{ID: "tenant/sender/test", Parent: "tenant/sender", Words: "test sender", Title: "Test of sender {name}", Command: "nopacs sender test {tenant} {name}",
			Topic: string(topicSenders), need: adminNeed, Methods: []string{"SenderService.TestSender"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newSenderTest(c, a.tenant, &v1.Sender{Name: a.name})
			}},
		{ID: "tenant/sender/change", Parent: "tenant/sender", Words: "change sender", Title: "Change sender {name}", Command: "nopacs sender update {tenant} {name}",
			Topic: string(topicSenders), need: adminPlain, Undo: "nopacs sender update TENANT NAME with the values it had",
			Methods: with(choiceMethods, "SenderService.UpdateSender"),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, newEditSenderFlow(c, a.tenant, a.name)
			}},
		{ID: "tenant/sender/onoff", Parent: "tenant/sender", Words: "switch sender", Title: "Switch {name} on or off", Command: "nopacs sender update {tenant} {name} --enabled=BOOL",
			Topic: string(topicSenders), need: adminPlain, Undo: "the same switch again",
			Methods: []string{"SenderService.UpdateSender"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newToggleNode(c, a.tenant, nodeRef{sender: &v1.Sender{Name: a.name}}), nil
			}},
		{ID: "tenant/sender/identified", Parent: "tenant/sender", Words: "allow identified", Title: "Allow identified on sender {name}", Command: "nopacs sender update {tenant} {name} --allow-identified",
			Topic: string(topicSenders), need: need{installation: true, plain: true}, Undo: "nopacs sender update TENANT NAME --allow-identified=false",
			Methods: []string{"SenderService.UpdateSender"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newAllowIdentifiedForm(c, a.tenant, &v1.Sender{Name: a.name}), nil
			}},
		{ID: "tenant/sender/remove", Parent: "tenant/sender", Words: "remove sender", Title: "Remove sender {name}", Command: "nopacs sender delete {tenant} {name}",
			Topic: string(topicSenders), need: adminNeed, Undo: "nopacs sender create TENANT NAME with the values it had",
			Methods: with(choiceMethods, "SenderService.DeleteSender"),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, newRemoveSenderFlow(c, a.tenant, a.name, 1)
			}},

		{ID: "tenant/receptions", Parent: "tenant", Words: "receptions", Title: "Receptions of {tenant}", Group: "Data in", Key: "R", Command: "nopacs reception list {tenant}",
			Topic: string(topicReceptions), need: readerNeed, jump: true, rows: "reception",
			Methods: with(choiceMethods, "ReceptionService.ListReceptions"),
			open:    byTenant(newReceptionList)},
		{ID: "tenant/receptions/of", Parent: "tenant/receiver", Words: "receptions of receiver", Title: "Receptions of {tenant} by {name}", Command: "nopacs reception list {tenant} --receiver {name}",
			Topic: string(topicReceptions), need: readerNeed, Methods: with(choiceMethods, "ReceptionService.ListReceptions"),
			open: listByName(newReceptionListOf)},
		{ID: "tenant/reception", Parent: "tenant/receptions", Words: "reception", Title: "Reception {name}", Command: "nopacs reception show {tenant} {name}",
			Topic: string(topicReceptions), need: readerNeed, thing: "reception", Methods: []string{"ReceptionService.GetReception"},
			open: rowOf(newReceptionList)},
		{ID: "tenant/reception/retry", Parent: "tenant/reception", Words: "retry reception", Title: "Retry reception {name}", Command: "nopacs reception retry {tenant} {name}",
			Topic: string(topicReceptions), need: operatorNeed, Undo: "cannot be undone: what the retry archives stays archived",
			Methods: with(choiceMethods, "ReceptionService.RetryReception"),
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				rc := &v1.Reception{Id: a.name}
				return nil, withChoices(c, a.tenant, "Retry reception "+clean(a.name), "nopacs reception retry "+clean(a.tenant)+" "+clean(a.name),
					choiceWant{receivers: true}, func(c *ctx, set choiceSet) screen { return newRetryReception(c, a.tenant, rc, set, 1) })
			}},
		{ID: "tenant/reception/discard", Parent: "tenant/reception", Words: "discard reception", Title: "Discard reception {name}", Command: "nopacs reception discard {tenant} {name}",
			Topic: string(topicReceptions), need: operatorNeed, Undo: "cannot be undone: the files held are removed",
			Methods: []string{"ReceptionService.DiscardReception"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newDiscardReception(c, a.tenant, a.name, 1), nil
			}},
	}
}
