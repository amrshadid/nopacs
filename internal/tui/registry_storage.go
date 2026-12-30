// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// choiceMethods are what a form that offers choices reads before it opens:
// the tenant's storages, nodes, profiles and keys, and the settings that
// preset its fields.
var choiceMethods = []string{"AccessService.ListKeys", "NodeService.ListNodes", "ProfileService.ListProfiles", "ReceiverService.ListReceivers",
	"SenderService.ListSenders", "SettingsService.GetSetting", "StorageService.ListStorages"}

// with is a list of methods with more added, for a place whose screen reads
// its choices and then calls its own.
func with(base []string, more ...string) []string {
	return append(append([]string(nil), base...), more...)
}

// storagePlaces are the places of a tenant's storages and their replicas:
// adding, testing and removing a storage, and attaching, filling, checking,
// repairing and switching a replica.
func storagePlaces() []Place {
	adminPlain := need{role: v1.Role_ROLE_ADMIN, plain: true}
	return []Place{
		{ID: "tenant/storages", Parent: "tenant", Words: "storages", Title: "Storages of {tenant}", Group: "Data in", Key: "o", Command: "nopacs storage list {tenant}",
			Topic: string(topicStorages), need: readerNeed, jump: true, rows: "storage", Methods: []string{"MonitorService.GetStatus", "StorageService.ListStorages"},
			open: byTenant(newStorageList)},
		{ID: "tenant/storage", Parent: "tenant/storages", Words: "storage", Title: "Storage {name}", Command: "nopacs storage show {tenant} {name}",
			Topic: string(topicStorages), need: readerNeed, jump: true, thing: "storage", Methods: []string{"MonitorService.GetStatus", "StorageService.GetStorage", "StorageService.ListStorages"},
			open: rowOf(newStorageList)},
		{ID: "tenant/storage/add", Parent: "tenant/storages", Words: "add storage", Title: "Add a storage to {tenant}", Command: "nopacs storage create {tenant}",
			Topic: string(topicStorages), need: adminPlain, jump: true, Undo: "nopacs storage delete TENANT NAME, while it holds nothing",
			Methods: with(choiceMethods, "StorageService.CreateStorage"),
			open:    flowOf(newCreateStorageFlow)},
		{ID: "tenant/storage/change", Parent: "tenant/storage", Words: "change storage", Title: "Change storage {name}", Command: "nopacs storage update {tenant} {name}",
			Topic: string(topicStorages), need: adminPlain, Undo: "nopacs storage update TENANT NAME with the values it had",
			Methods: []string{"StorageService.GetStorage", "StorageService.UpdateStorage"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, newEditStorageFlow(c, a.tenant, a.name)
			}},
		{ID: "tenant/storage/move", Parent: "tenant/storage", Words: "move to another storage", Title: "Move {name} to another storage", Command: "nopacs replica attach {tenant} NEW --primary {name}",
			Topic: string(topicSwitch), need: adminPlain, Undo: "nopacs replica detach TENANT REPLICA before the switch; after it, nopacs replica switch TENANT PRIMARY REPLICA swaps the places back",
			Methods: []string{"MonitorService.GetStatus", "StorageService.GetStorage"},
			open:    listByName(newMoveScreen)},
		{ID: "tenant/storage/test", Parent: "tenant/storage", Words: "test storage", Title: "Test of storage {name}", Command: "nopacs storage test {tenant} {name}",
			Topic: string(topicStorages), need: adminNeed, Methods: []string{"StorageService.TestStorage"},
			open: listByName(newStorageTest)},
		{ID: "tenant/storage/remove", Parent: "tenant/storage", Words: "remove storage", Title: "Delete storage {name}", Command: "nopacs storage delete {tenant} {name}",
			Topic: string(topicStorages), need: adminNeed, Undo: "nopacs storage create TENANT NAME with the settings it had: only an empty storage is removed",
			Methods: []string{"StorageService.DeleteStorage"},
			open:    formByName(newDeleteStorage)},
		{ID: "tenant/replicas", Parent: "tenant", Words: "replicas", Title: "Replicas of {tenant}", Group: "Care", Key: "b", Command: "nopacs replica list {tenant}",
			Topic: string(topicReplicas), need: readerNeed, jump: true, rows: "replica", Methods: []string{"ReplicaService.ListReplicas"},
			open: byTenant(newReplicaList)},
		{ID: "tenant/replica/attach", Parent: "tenant/replicas", Words: "attach replica", Title: "Attach a replica to {tenant}", Command: "nopacs replica attach {tenant}",
			Topic: string(topicReplicas), need: adminNeed, jump: true, Undo: "nopacs replica detach TENANT REPLICA",
			Methods: []string{"ReplicaService.AttachReplica", "StorageService.UpdateStorage"},
			open:    flowOf(func(c *ctx, tenant string) tea.Cmd { return newAttachReplicaFlow(c, tenant, "") })},
		{ID: "tenant/replica/detach", Parent: "tenant/replicas", Words: "detach replica", Title: "Detach replica {name}", Command: "nopacs replica detach {tenant} {name}",
			Topic: string(topicReplicas), need: adminNeed, Undo: "nopacs replica attach TENANT REPLICA --primary PRIMARY, then a backfill copies it again",
			Methods: []string{"ReplicaService.DetachReplica"},
			open:    formByName(newDetachReplica)},
		{ID: "tenant/replica/backfill", Parent: "tenant/replicas", Words: "backfill replica", Title: "Backfill replica {name}", Command: "nopacs replica backfill {tenant} {name}",
			Topic: string(topicReplicas), need: adminNeed, Undo: "cannot be undone: the copies made are kept; detach the replica to stop using them",
			Methods: []string{"ReplicaService.BackfillReplica"},
			open:    formByName(newBackfillReplica)},
		{ID: "tenant/replica/recall", Parent: "tenant/replicas", Words: "recall from archive tier", Title: "Recall from an archive tier in {tenant}", Command: "nopacs replica recall {tenant}",
			Topic: string(topicRecall), need: adminNeed, Undo: "cannot be undone: the recalled copies replace the damaged ones",
			Methods: []string{"ReplicaService.Recall"},
			open:    flowOf(newRecallFlow)},
		{ID: "tenant/replica/verify", Parent: "tenant/replicas", Words: "verify replica sample", Title: "Sample {name}", Command: "nopacs replica verify {tenant} {name}",
			Topic: string(topicReplicas), need: adminNeed, jump: true, Methods: []string{"MonitorService.Watch", "ReplicaService.VerifySample", "StorageService.ListStorages"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				if a.name == "" {
					return nil, newVerifyFlow(c, a.tenant)
				}
				return newVerifyForm(c, a.tenant, a.name), nil
			}},
		{ID: "tenant/replica/repair", Parent: "tenant/replicas", Words: "repair storage", Title: "Findings on {name}", Command: "nopacs replica repair {tenant} {name}",
			Topic: string(topicReplicas), need: adminNeed, Undo: "cannot be undone: a repaired file is the copy that matched its checksum",
			Methods: []string{"CorrectionService.ListScrubFindings", "ReplicaService.Repair"},
			open:    listByName(newRepairList)},
		{ID: "tenant/replica/switch", Parent: "tenant/replicas", Words: "switch to replica", Title: "Switch {other} to {name}", Command: "nopacs replica switch {tenant} {name}",
			Topic: string(topicSwitch), need: adminNeed, Undo: "nopacs replica switch TENANT REPLICA PRIMARY, once the old primary is in step again",
			Methods: []string{"ReplicaService.SwitchStorage"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newSwitchPreview(c, a.tenant, a.other, a.name)
			}},
	}
}
