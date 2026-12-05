// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newReplicaList makes the list of a tenant's replicas and how far each is
// from its primary. Its keys attach a storage, detach and backfill a replica,
// repair the replica's primary from the findings on it, and switch the tenant
// onto the replica; each of those asks first.
func newReplicaList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicReplicas, "Replicas of "+clean(tenant), []column{{"REPLICA", 8, 40}, {"PRIMARY", 8, 40}, {"TIER", 6, 10}, {"IN STEP", 7, 9},
		{"WAITING", 7, 9}, {"DAMAGED", 7, 9}, {"WAIT", 4, 8}},
		"no replica yet; a: attach an empty storage of the tenant as one")
	l.live = true
	l.crumbText = "replicas"
	l.cmd = "nopacs replica list " + clean(tenant)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return replicasPage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		rs, _ := r.ref.(*v1.ReplicaStatus)
		d := detailScreen{base: base{c.newID()}, heading: "Replica " + clean(rs.GetReplica()), ref: rs, topic: topicReplicas, panels: replicaPanels}
		return push(d, nil)
	}
	canAdmin := c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN)
	canOperate := c.acc.onTenant(tenant, v1.Role_ROLE_OPERATOR)
	// Attach and backfill choose where copies of the archive go, which a masked
	// key is refused outright; the other keys are the same for it.
	canChoosePlace := c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN)
	canBackfill := c.acc.onTenantPlain(tenant, v1.Role_ROLE_OPERATOR)
	if canAdmin {
		if canChoosePlace {
			l.actions = append(l.actions,
				action{key: "a", help: "attach", do: func(c *ctx, _ screen, _ any) tea.Cmd { return newAttachReplicaFlow(c, tenant, "") }})
		}
		l.actions = append(l.actions,
			action{key: "d", help: "detach", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				rs, _ := ref.(*v1.ReplicaStatus)
				return push(newDetachReplica(c, tenant, rs.GetReplica()), nil)
			}},
			action{key: "r", help: "repair", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				rs, _ := ref.(*v1.ReplicaStatus)
				s, cmd := newRepairList(c, tenant, rs.GetPrimary())
				return push(s, cmd)
			}},
			action{key: "s", help: "switch", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				rs, _ := ref.(*v1.ReplicaStatus)
				s, cmd := newSwitchPreview(c, tenant, rs.GetPrimary(), rs.GetReplica())
				return push(s, cmd)
			}})
	}
	if canOperate {
		if canBackfill {
			l.actions = append(l.actions,
				action{key: "b", help: "backfill", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
					rs, _ := ref.(*v1.ReplicaStatus)
					return push(newBackfillReplica(c, tenant, rs.GetReplica()), nil)
				}})
		}
		l.actions = append(l.actions,
			action{key: "c", help: "recall", do: func(c *ctx, _ screen, _ any) tea.Cmd { return newRecallFlow(c, tenant) }},
			action{key: "v", help: "sample", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				rs, _ := ref.(*v1.ReplicaStatus)
				return push(newVerifyForm(c, tenant, rs.GetReplica()), nil)
			}})
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// replicaPairs are the lines of one replica's state.
func replicaPairs(c *ctx, ref any) []pair {
	r, _ := ref.(*v1.ReplicaStatus)
	inStep := itoa(r.GetSeriesInStep()) + " series"
	if total := r.GetSeriesInStep() + r.GetSeriesPending() + r.GetSeriesCopying(); total > 0 {
		inStep = percentBar(r.GetSeriesInStep(), total, barCells) + "  " + num(r.GetSeriesInStep()) + " of " + num(total) + " series"
	}
	ps := []pair{
		{"Replica", r.GetReplica()}, {"Primary", r.GetPrimary()}, {"Tier", output.StorageTier(r.GetTier())},
		{"In step", inStep},
		{"Waiting", itoa(r.GetSeriesPending()) + " series to be copied"},
		{"Being copied", itoa(r.GetSeriesCopying()) + " series"},
		{"Damaged", itoa(r.GetSeriesDamaged()) + " series, " + itoa(r.GetObjectsDamaged()) + " objects"},
	}
	if r.GetLag() != nil && r.GetLag().AsDuration() > 0 {
		ps = append(ps, pair{"Oldest wait", output.Span(r.GetLag().AsDuration())})
	}
	if r.GetSharesBucket() {
		ps = append(ps, pair{"Shares a bucket", "yes: with its primary, so it does not survive the loss of the bucket"})
	}
	return ps
}

// replicaTierChange reads the tier fields of the attach form into the storage
// and mask a UpdateStorage call carries, as "replica attach --tier --recall-days
// --recall-tier" read their flags: a field left as it is changes nothing, and
// none changed gives no call at all.
func replicaTierChange(name, tier, days, recallTier string) (*v1.Storage, []string, error) {
	st := &v1.Storage{Name: name}
	var paths []string
	switch tier {
	case "online":
		st.Tier = v1.StorageTier_STORAGE_TIER_ONLINE
		paths = append(paths, "tier")
	case "archive":
		st.Tier = v1.StorageTier_STORAGE_TIER_ARCHIVE
		paths = append(paths, "tier")
	}
	s3 := &v1.S3Storage{}
	if days != "" {
		d, err := wholeIn(days, "recall days", 1, 365)
		if err != nil {
			return nil, nil, err
		}
		s3.RecallDays = d
		paths = append(paths, "s3.recall_days")
	}
	switch recallTier {
	case "standard":
		s3.RecallTier = v1.S3RecallTier_S3_RECALL_TIER_STANDARD
	case "bulk":
		s3.RecallTier = v1.S3RecallTier_S3_RECALL_TIER_BULK
	case "expedited":
		s3.RecallTier = v1.S3RecallTier_S3_RECALL_TIER_EXPEDITED
	}
	if recallTier != "unchanged" {
		paths = append(paths, "s3.recall_tier")
	}
	if days != "" || recallTier != "unchanged" {
		st.Type = &v1.Storage_S3{S3: s3}
	}
	if len(paths) == 0 {
		return nil, nil, nil
	}
	return st, paths, nil
}

// newAttachReplicaFlow reads the tenant's storages, then opens the attach
// form with primary, when it is not empty, already picked as the primary.
func newAttachReplicaFlow(c *ctx, tenant, primary string) tea.Cmd {
	return withChoices(c, tenant, "Attach a replica to "+clean(tenant), "nopacs replica attach "+clean(tenant)+" STORAGE PRIMARY", choiceWant{storages: true},
		func(c *ctx, set choiceSet) screen { return newAttachReplica(c, tenant, primary, set) })
}

// newAttachReplica asks which empty storage becomes a replica of which
// primary and, as "nopacs replica attach" does, its tier and, for an
// archive-tier S3 storage, how long a recalled object stays readable and how
// fast the store brings it back. The tier settings are applied by a second
// call after the attach, since a tier other than online is only for a replica;
// when that call is refused the attach stands, and the form says so.
func newAttachReplica(c *ctx, tenant, primary string, set choiceSet) screen {
	// A replica is made of a storage that is not a replica already, and copies
	// a primary: a storage that is not one either.
	var candidates []pickItem
	for _, st := range set.storageList {
		if st.GetReplicaOf() == "" {
			candidates = append(candidates, storagePick(st))
		}
	}
	storageFld := pickerField("Storage", "the empty storage that becomes the replica; pick one of the tenant's storages", "storage", candidates, "")
	primaryFld := pickerField("Primary", "the storage it copies; pick one of the tenant's storages that is not a replica", "storage", candidates, primary)
	f := formScreen{
		base:    base{c.newID()},
		heading: "Attach a replica to " + clean(tenant),
		intro: []string{
			"The storage must hold no archived file and no object of the tenant, and no receiver or route may name it.",
			"The server then copies what the primary holds, and every series archived from now on, behind the reception.",
		},
		fields: []formField{
			storageFld,
			primaryFld,
			{label: "Tier", choices: []string{"unchanged", "online", "archive"}, hint: "archive: a store that recalls objects before they are read; only for a replica"},
			{label: "Recall days", hint: "s3, archive tier: how many days a recalled object stays readable, 1 to 365; empty leaves it"},
			{label: "Recall tier", choices: []string{"unchanged", "standard", "bulk", "expedited"}, hint: "s3, archive tier: how fast the store brings an object back"},
		},
		verb:    "attach",
		pop:     1,
		refusal: true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(0) == "" || f.value(1) == "" {
			return nil, fault.New(fault.Invalid, "name the storage and its primary")
		}
		if f.value(0) == f.value(1) {
			return nil, fault.New(fault.Invalid, "a storage cannot be a replica of itself: pick another primary")
		}
		st, paths, err := replicaTierChange(f.value(0), f.value(2), f.value(3), f.value(4))
		if err != nil {
			return nil, err
		}
		return attachReplica(c, f.id, tenant, f.value(0), f.value(1), st, paths), nil
	}
	return f
}

// newDetachReplica asks for the replica's name to be typed. Detaching deletes
// nothing, but one that abandons the purges that count the replica cannot be
// undone, so it asks for a reason as well.
func newDetachReplica(c *ctx, tenant, replica string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Detach replica " + clean(replica),
		intro: []string{
			"Copying to it stops and reads no longer turn to it. No file is deleted: they stay where they are.",
			"While a delete or a relabel still counts this replica among its copies the server refuses, unless the purges are abandoned:",
			"each such correction then records the replica's objects as unknown, and that cannot be undone.",
		},
		fields: []formField{
			{label: "Type the name", hint: replica},
			{label: "Abandon purges", choices: []string{"no", "yes"}},
			{label: "Reason", hint: "only with abandon: why, kept in the audit log"},
		},
		want:     replica,
		confirms: true,
		verb:     "detach",
		pop:      1,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		abandon := f.value(1) == "yes"
		if abandon && f.value(2) == "" {
			return nil, fault.New(fault.Invalid, "say why the purges are abandoned")
		}
		reason := ""
		if abandon {
			reason = f.value(2)
		}
		return detachReplica(c, f.id, tenant, replica, abandon, reason), nil
	}
	return f
}

// newBackfillReplica asks before it queues a copy of everything the replica
// lacks: it changes nothing on the primary, but it costs reads and bandwidth.
func newBackfillReplica(c *ctx, tenant, replica string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Backfill replica " + clean(replica),
		intro: []string{
			"This queues a job that copies to the replica every object of its primary that it does not hold verified.",
			"A server that does not serve this yet says so, and nothing is changed.",
		},
		fields: []formField{{label: "Start the copy", choices: []string{"no", "yes"}}},
		verb:   "start",
		pop:    1,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(0) != "yes" {
			return nil, fault.New(fault.Invalid, "choose yes to start the copy")
		}
		return backfillReplica(c, f.id, tenant, replica), nil
	}
	return f
}

// newRepairList lists the findings that hold on a primary and a repair mends;
// r repairs the one under the cursor and a all of them, each after the
// storage's name is typed.
func newRepairList(c *ctx, tenant, storage string) (screen, tea.Cmd) {
	l := newList(c, topicFindings, "Findings on "+clean(storage), []column{{"ID", 8, 26}, {"KIND", 6, 18}, {"STORAGE", 7, 40}, {"SERIES", 8, 60}, {"INSTANCE", 8, 26}, {"FOUND", 8, 19}},
		"no finding holds on this storage: nothing to repair")
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return findingsPage(c, l.id, l.gen, token, tenant, storage, true)
	}
	l.actions = []action{
		{key: "r", help: "repair this", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			f, _ := ref.(*v1.ScrubFinding)
			return newRepairFlow(c, tenant, storage, []string{f.GetId()}, false)
		}},
		{key: "a", help: "repair all", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return newRepairFlow(c, tenant, storage, nil, true)
		}},
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// anyReplica is the choice of the repair form that names no replica: the
// server reads from any replica in step.
const anyReplica = "any replica in step"

// newRepairFlow reads the tenant's storages, then opens the repair form.
func newRepairFlow(c *ctx, tenant, storage string, findings []string, all bool) tea.Cmd {
	return withChoices(c, tenant, "Repair "+clean(storage), "nopacs replica repair "+clean(tenant)+" "+clean(storage)+" [--from REPLICA]", choiceWant{storages: true},
		func(c *ctx, set choiceSet) screen { return newRepairForm(c, tenant, storage, findings, all, set) })
}

// newRepairForm asks for the primary's name to be typed before a repair: it
// writes to the primary, putting back the bytes the catalog names from a
// replica in step.
func newRepairForm(c *ctx, tenant, storage string, findings []string, all bool, set choiceSet) screen {
	replicas := []pickItem{{word: anyReplica, desc: "read each object from whichever replica holds it good"}}
	for _, st := range set.storageList {
		if st.GetReplicaOf() == storage {
			replicas = append(replicas, storagePick(st))
		}
	}
	what := "the finding chosen"
	if all {
		what = "every finding that holds on the storage now, of a kind a repair mends"
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Repair " + clean(storage),
		intro: []string{
			"This repairs " + what + ": each object is read whole from a replica in step, checked against the catalog's length and SHA-256,",
			"put back at the same key and read back; then its finding is cleared. An object no replica holds good is left as it is and counted refused.",
		},
		fields: []formField{
			pickerField("From replica", "the replica to read from; any replica in step reads from whichever holds the object good", "replica", replicas, anyReplica),
			{label: "Type the name", hint: storage},
		},
		want:     storage,
		confirms: true,
		verb:     "repair",
		pop:      2,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return repairStorage(c, f.id, tenant, storage, replicaOf(f.value(0)), findings, all), nil
	}
	return f
}

// replicaPanels are the panels of a replica: what it copies, how far it is in
// step as a bar, and what risks it carries.
var replicaPanels = splitBy("Copy", replicaPairs, cut{at: "In step", title: "In step"}, cut{at: "Shares a bucket", title: "Risk"})

// replicaOf is the replica a repair form's picker names: empty for any.
func replicaOf(word string) string {
	if word == anyReplica {
		return ""
	}
	return word
}
