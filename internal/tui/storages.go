// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file builds the screens of a tenant's storages: the list with each
// one's space, and one storage drawn as panels (where it is, its space, how it
// is cared for) with its actions: test it, change it, give it a replica, remove
// it. Adding and changing are the flows of storage_flow.go.

// newStorageList makes the list of a tenant's storages.
func newStorageList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicStorages, "Storages of "+clean(tenant), []column{{"NAME", 8, 40}, {"TYPE", 9, 9}, {"LOCATION", 12, 60}, {"CAPACITY", 8, 12}, {"SPACE USED", 10, 28}},
		"no storage yet; \"nopacs storage create\" makes one")
	l.cmd = "nopacs storage list " + clean(tenant) + "   (and: nopacs storage status " + clean(tenant) + ")"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return storagesPage(c, l.id, l.gen, token, tenant) }
	l.paneRows, l.pane = 8, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		sr, _ := sel.ref.(storageRef)
		return paneCard(c, l.paneRoom(c), sr.storage.GetName(), storagePairs(sr))
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		sr, _ := r.ref.(storageRef)
		s, cmd := newStorageDetail(c, tenant, sr)
		return push(s, cmd)
	}
	l.actions = storageActions(c, tenant)
	if len(l.actions) > 0 {
		l.empty = "no storage yet: press a to add a directory or an S3 bucket"
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// storageRef is what a row of the storages list stands for: the storage, and
// its use from the tenant's status, nil when the status could not be read.
type storageRef struct {
	storage *v1.Storage
	use     *v1.StorageStatus
	// replicas are the replicas of this storage as the tenant's status
	// lists them; moveRead says the status was read, so an empty list means
	// none and not unknown.
	replicas []*v1.ReplicaStatus
	moveRead bool
}

// newStorageDetail makes the screen of one storage: its panels and its
// actions. With only the storage's name known (a storage just saved, or one
// opened by name) the screen reads the rest as it opens.
func newStorageDetail(c *ctx, tenant string, sr storageRef) (screen, tea.Cmd) {
	name := sr.storage.GetName()
	d := detailScreen{base: base{c.newID()}, heading: "Storage " + clean(name), ref: sr, panels: func(c *ctx, ref any) []panelSpec {
		sr, _ := ref.(storageRef)
		return storagePanels(c, sr)
	}}
	d.topic = topicStorages
	d.cmd = "nopacs storage show " + clean(tenant) + " " + clean(name)
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd {
		cl := c.client
		return c.call(owner, func(ctx context.Context) tea.Msg {
			sr, err := readStorage(ctx, cl, tenant, name)
			if err != nil {
				return failMsg{err}
			}
			return detailMsg{ref: sr}
		})
	}
	d.actions = allowed(c, tenant, []action{
		{key: "t", help: "test", group: "Test", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newStorageTest(c, tenant, name)
			return push(s, cmd)
		}},
		{key: "e", help: "change", group: "Change", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return newEditStorageFlow(c, tenant, name)
		}},
		{key: "a", help: "add a replica of it", group: "Change", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return newAttachReplicaFlow(c, tenant, name)
		}},
		{key: "m", help: "move to another storage", group: "Change", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newMoveScreen(c, tenant, name)
			return push(s, cmd)
		}},
		{key: "d", help: "remove", group: "Remove", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return newDeleteStorageFlow(c, tenant, name, 2)
		}},
	})
	if !sr.moveRead {
		return fetched(d, nil)
	}
	return d, nil
}

// containsWord says a word is among choices.
func containsWord(choices []string, word string) bool {
	for _, c := range choices {
		if c == word {
			return true
		}
	}
	return false
}

// readStorage reads one storage with its use from the tenant's status; a
// status that cannot be read leaves the use nil.
func readStorage(ctx context.Context, cl *client.Client, tenant, name string) (storageRef, error) {
	res, err := client.Call(ctx, cl, "storage show", func(ctx context.Context) (*v1.GetStorageResponse, error) {
		return cl.Storages.GetStorage(ctx, &v1.GetStorageRequest{Tenant: tenant, Name: name})
	})
	if err != nil {
		return storageRef{}, err
	}
	sr := storageRef{storage: res.GetStorage()}
	if st, err := client.Call(ctx, cl, "status", func(ctx context.Context) (*v1.GetStatusResponse, error) {
		return cl.Monitor.GetStatus(ctx, &v1.GetStatusRequest{Scope: tenantScope(tenant)})
	}); err == nil && len(st.GetTenants()) > 0 {
		for _, s := range st.GetTenants()[0].GetStorages() {
			if s.GetStorage() == name {
				sr.use = s
			}
		}
		for _, r := range st.GetTenants()[0].GetReplicas() {
			if r.GetPrimary() == name {
				sr.replicas = append(sr.replicas, r)
			}
		}
		sr.moveRead = true
	}
	return sr, nil
}

// landStorage opens the screen of a storage just saved, over the screen the
// flow returned to.
func landStorage(c *ctx, tenant, name string) tea.Cmd {
	s, cmd := newStorageDetail(c, tenant, storageRef{storage: &v1.Storage{Name: name}})
	return push(s, cmd)
}

// storagePairs are the lines of a storage under the storages list: where it
// is, its space as a bar with the numbers, its capacity and tier.
func storagePairs(sr storageRef) []pair {
	st := sr.storage
	capacity := "no limit"
	if st.GetCapacityBytes() > 0 {
		capacity = output.Bytes(st.GetCapacityBytes())
	}
	space := "not known: the tenant's status could not be read"
	if sr.use != nil {
		space = storageUse(sr.use)
	}
	return present([]pair{{"Type", output.StorageType(st)}, {"Location", output.StorageWhere(st)}, {"Space", space}, {"Capacity", capacity},
		{"Tier", output.StorageTier(st.GetTier())}, {"Replica of", st.GetReplicaOf()}})
}

// storagePanels are the panels of a storage. Its use comes from the tenant's
// status and is nil when that could not be read.
func storagePanels(c *ctx, sr storageRef) []panelSpec {
	st, use := sr.storage, sr.use
	if st.GetType() == nil && use == nil {
		return nil
	}
	capacity := "no limit: it may fill its disk or bucket"
	if st.GetCapacityBytes() > 0 {
		capacity = output.Human(st.GetCapacityBytes())
	}
	space := func(inner int) []string {
		if use == nil {
			return append(dotted(c, toneNone, "use not known: the tenant's status could not be read", inner),
				labeledLines(c, []pair{{"Capacity", capacity}}, inner)...)
		}
		bar := ""
		if total := spaceTotal(use); total > 0 {
			bar = percentBar(use.GetUsedBytes(), total, barCells)
		}
		t := toneNone
		if use.GetNearlyFull() {
			t = toneWarn
		}
		return measureRows(c, []meter{{"Used", bar, spaceWords(use), t}}, []pair{{"Capacity", capacity}}, inner)
	}
	care := madePairs(c, st.GetCreateTime(), st.GetUpdateTime())
	var meters []meter
	if use != nil {
		care = append([]pair{{"Encrypted", output.Encryption(use.GetEncryptionAtRest(), use.GetEncryptionAlgorithm())}}, care...)
		if use.GetSwitching() {
			care = append(care, pair{"Switching", "its receivers refuse new data until the switch ends"})
		}
		if cv := use.GetCoverage(); cv != nil {
			meters = append(meters, meter{"Scrubbed", percentBar(cv.GetVerified(), cv.GetObjects(), barCells), coverageWords(cv), toneNone})
		}
	}
	return []panelSpec{
		rowsPanel(c, "Where", []pair{{"Type", output.StorageType(st)}, {"Location", output.StorageWhere(st)},
			{"Tier", output.StorageTier(st.GetTier())}, {"Replica of", st.GetReplicaOf()}}),
		rowsPanel(c, "Space", nil, space),
		rowsPanel(c, "Care", nil, func(inner int) []string { return measureRows(c, meters, care, inner) }),
		movePanel(c, sr),
	}
}

// coverageWords says how far the scrub keeps up with a storage in counts:
// the objects read whole within the scrub interval of all it holds, with those
// only checked to be present and those overdue. The bar beside it carries the
// share, so the words do not say it again.
func coverageWords(cv *v1.ScrubCoverage) string {
	v := num(cv.GetVerified()) + " of " + num(cv.GetObjects()) + " objects read whole within the interval"
	if n := cv.GetPresenceOnly(); n > 0 {
		v += ", " + num(n) + " checked by presence only"
	}
	if n := cv.GetOverdue(); n > 0 {
		v += ", " + num(n) + " overdue, the oldest unread for " + orWords(durationWords(cv.GetOldestUnverified()), "a moment")
	}
	return v
}

// newStorageTest makes the screen that tests a storage already saved: it
// writes a small object, reads it back, compares and removes it, and says which
// step failed and why. A failed step is a result, not an error.
func newStorageTest(c *ctx, tenant, name string) (screen, tea.Cmd) {
	return storageTestScreen(c, "Test of storage "+clean(name), "nopacs storage test "+clean(tenant)+" "+clean(name), topicStorages,
		func(ctx context.Context, cl *client.Client) (*v1.TestStorageResponse, error) {
			return client.Call(ctx, cl, "storage test", func(ctx context.Context) (*v1.TestStorageResponse, error) {
				return cl.Storages.TestStorage(ctx, &v1.TestStorageRequest{Tenant: tenant, Name: name})
			})
		})
}

// storageTestScreen is the screen of a test the server runs on a place it
// writes to, a storage or the backup bucket: it runs test, shows its steps,
// and runs it again when asked.
func storageTestScreen(c *ctx, heading, command string, page topic, test func(context.Context, *client.Client) (*v1.TestStorageResponse, error)) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: heading, ref: (*v1.TestStorageResponse)(nil), loading: true}
	d.topic = page
	d.cmd = command
	d.panels = func(c *ctx, ref any) []panelSpec {
		res, _ := ref.(*v1.TestStorageResponse)
		if res == nil {
			return nil
		}
		verdict := "passed: the server can write, read and remove there"
		if !res.GetPassed() {
			verdict = "failed: see the step that failed; it is kept as it is, fix it and choose test again"
		}
		ps := []pair{{"Outcome", verdict}}
		for _, r := range res.GetResults() {
			v := output.StorageTestOutcome(r.GetOutcome())
			if r.GetDuration() != nil {
				v += ", " + durationWords(r.GetDuration())
			}
			if r.GetFault() != v1.StorageFault_STORAGE_FAULT_UNSPECIFIED {
				v += ": " + output.StorageFault(r.GetFault())
			}
			ps = append(ps, pair{output.UpperFirst(output.StorageTestStep(r.GetStep())), v})
		}
		return []panelSpec{rowsPanel(c, "Test", ps)}
	}
	cl := c.client
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd {
		return c.call(owner, func(ctx context.Context) tea.Msg {
			res, err := test(ctx, cl)
			return answer(res, err, func(r *v1.TestStorageResponse) tea.Msg { return detailMsg{ref: r} })
		})
	}
	d.actions = []action{{key: "r", help: "test again", group: "Check", do: func(c *ctx, self screen, _ any) tea.Cmd {
		id := self.sid()
		return func() tea.Msg { return deliverMsg{to: id, msg: reloadMsg{}} }
	}}}
	return d, d.refetch(c, d.id, nil)
}

// newDeleteStorage asks for the storage's name typed, then removes it; the
// server refuses one that holds archived files or that a receiver, a route or
// a replica names. Opened with only the name, it cannot list what uses the
// storage: newDeleteStorageFlow reads that first.
func newDeleteStorage(c *ctx, tenant, name string) screen {
	return deleteStorageForm(c, tenant, name, 1, nil)
}

// newDeleteStorageFlow asks the server what names the storage (GetStorage's
// uses), then opens the form that removes it, listing the receivers that
// archive to it, those with a route to it, its replicas and the bytes archived
// on it, which the server refuses to leave without it. pop is how many screens
// the removal leaves.
func newDeleteStorageFlow(c *ctx, tenant, name string, pop int) tea.Cmd {
	l := loadScreen{base: base{c.newID()}, heading: "Delete storage " + clean(name), cmd: storageDeleteCommand(tenant, name)}
	var uses *v1.StorageUses
	l.build = func(c *ctx, _ choiceSet) screen {
		return deleteStorageForm(c, tenant, name, pop, uses)
	}
	cl := c.client
	return push(l, c.call(l.id, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "storage show", func(ctx context.Context) (*v1.GetStorageResponse, error) {
			return cl.Storages.GetStorage(ctx, &v1.GetStorageRequest{Tenant: tenant, Name: name})
		})
		if err != nil {
			return failMsg{err}
		}
		uses = res.GetUses()
		return choicesMsg{}
	}))
}

// storageUseWords are what names a storage as the server counted it, one
// phrase each, empty when nothing does: the receivers whose storage it is,
// the receivers with a route to it, its replicas, and the bytes and series archived on it.
func storageUseWords(u *v1.StorageUses) []string {
	var out []string
	for _, r := range u.GetReceivers() {
		out = append(out, "receiver "+clean(r))
	}
	for _, r := range u.GetRoutingReceivers() {
		out = append(out, "a route of receiver "+clean(r))
	}
	for _, r := range u.GetReplicas() {
		out = append(out, "replica "+clean(r))
	}
	switch b, n := u.GetArchivedBytes(), u.GetArchivedSeries(); {
	case b > 0 && n > 0:
		out = append(out, sizeText(b)+" of archived files in "+strconv.FormatInt(n, 10)+" series")
	case b > 0:
		out = append(out, sizeText(b)+" of archived files")
	case n > 0:
		out = append(out, strconv.FormatInt(n, 10)+" archived series")
	}
	return out
}

// storageDeleteCommand is the command that removes a storage.
func storageDeleteCommand(tenant, name string) string {
	return "nopacs storage delete " + clean(tenant) + " " + clean(name) + " --yes"
}

// deleteStorageForm is the confirmation: what removing does and, when read,
// what uses the storage, as the server counted it (nil: not read).
func deleteStorageForm(c *ctx, tenant, name string, pop int, uses *v1.StorageUses) screen {
	intro := []string{
		"This removes the storage's configuration and its sealed credential; no file is deleted from it. The server refuses a storage that holds archived files, or that a receiver, a route or a replica names.",
	}
	switch words := storageUseWords(uses); {
	case len(words) > 0:
		intro = append(intro, "In use by "+strings.Join(words, ", ")+": the server refuses until each is changed or removed.")
	case uses != nil:
		intro = append(intro, "No receiver, route or replica names it, and no archived file is on it.")
	}
	f := formScreen{
		base:     base{c.newID()},
		heading:  "Delete storage " + clean(name),
		intro:    intro,
		fields:   []formField{{label: "Type the name", hint: name}},
		want:     name,
		confirms: true,
		verb:     "remove",
		pop:      pop,
		refusal:  true,
		cmd:      storageDeleteCommand(tenant, name),
		topic:    topicStorages,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "storage delete", func(ctx context.Context) (*v1.DeleteStorageResponse, error) {
				return cl.Storages.DeleteStorage(ctx, &v1.DeleteStorageRequest{Tenant: tenant, Name: name})
			})
			return answer(res, err, func(*v1.DeleteStorageResponse) tea.Msg {
				return actionDoneMsg{note: "storage " + clean(name) + " removed; undo: nopacs storage create " + clean(tenant) + " " + clean(name) + " with the settings it had"}
			})
		}), nil
	}
	return f
}

// storageActions are the keys of the storages list: add, test, change and
// remove, each an admin's on the tenant. Adding and changing decide where
// archived bytes are written, which the server refuses a masked key, so they
// are not offered to one.
func storageActions(c *ctx, tenant string) []action {
	return allowed(c, tenant, []action{
		{key: "a", help: "add", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd { return newCreateStorageFlow(c, tenant) }},
		{key: "t", help: "test", needsRow: true, need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			sr, _ := ref.(storageRef)
			s, cmd := newStorageTest(c, tenant, sr.storage.GetName())
			return push(s, cmd)
		}},
		{key: "e", help: "change", needsRow: true, need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			sr, _ := ref.(storageRef)
			return newEditStorageFlow(c, tenant, sr.storage.GetName())
		}},
		{key: "d", help: "remove", needsRow: true, need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			sr, _ := ref.(storageRef)
			return newDeleteStorageFlow(c, tenant, sr.storage.GetName(), 1)
		}},
	})
}
