// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file is the guided move of a tenant's data to another storage: attach
// an empty storage as a replica, copy what it lacks, wait until it is in step,
// preview the switch and confirm it. No step is remembered by the program: the
// next one is derived each time from what the server says (the storage's
// replicas, how far each is, whether a switch runs), so a person who leaves
// at any step finds the same next step on the storage's screen later, from any
// machine.

// moveStep is where a move stands.
type moveStep int

// The steps of a move, in order. moveNone is a storage that cannot start one
// (or whose state could not be read).
const (
	moveNone moveStep = iota
	moveAttach
	moveBackfill
	moveWait
	moveSwitch
	moveSwitching
)

// moveTitles are the five steps as a person reads them. Previewing and
// confirming the switch are two screens of one derived step: the preview gives
// the token the confirmation carries, so a person who left between them
// begins again at the preview.
var moveTitles = []string{
	"Attach an empty storage as a replica",
	"Copy what the replica lacks (backfill)",
	"Wait until the replica is in step",
	"Preview the switch",
	"Confirm the switch",
}

// moveState is the step a storage's move stands at and the replica it goes to.
type moveState struct {
	step    moveStep
	replica *v1.ReplicaStatus
	// why says in words why there is no step.
	why string
}

// number is the step's place in moveTitles, from 1; zero for none.
func (m moveState) number() int {
	switch m.step {
	case moveAttach:
		return 1
	case moveBackfill:
		return 2
	case moveWait:
		return 3
	case moveSwitch:
		return 4
	case moveSwitching:
		return 5
	}
	return 0
}

// waiting is how many series a replica still has to receive.
func waiting(r *v1.ReplicaStatus) int64 { return r.GetSeriesPending() + r.GetSeriesCopying() }

// nearestReplica is the replica of a primary closest to being in step, the
// first by name when two are as close: the one a move goes to.
func nearestReplica(rs []*v1.ReplicaStatus, primary string) *v1.ReplicaStatus {
	var best *v1.ReplicaStatus
	for _, r := range rs {
		if r.GetPrimary() != primary {
			continue
		}
		if best == nil || waiting(r) < waiting(best) || waiting(r) == waiting(best) && r.GetReplica() < best.GetReplica() {
			best = r
		}
	}
	return best
}

// deriveMove says where the move off a storage stands, from what the server
// holds and nothing the program kept: the storage's replica_of and tier, the
// tenant's status for its replicas (series_in_step, series_pending,
// series_copying) and the storage's switching flag. No replica of it is the
// first step; copying series, the wait; waiting series with nothing copying,
// the backfill that queues the copy (asking again while a job is queued or
// running starts nothing more); every series in step, the switch.
func deriveMove(sr storageRef) moveState {
	st := sr.storage
	switch {
	case st.GetReplicaOf() != "":
		return moveState{why: clean(st.GetName()) + " is a replica of " + clean(st.GetReplicaOf()) + ": a move starts from the primary, " + clean(st.GetReplicaOf())}
	case st.GetTier() == v1.StorageTier_STORAGE_TIER_ARCHIVE:
		return moveState{why: clean(st.GetName()) + " is of the archive tier: a replica copies only a storage that is read directly"}
	case !sr.moveRead || sr.use == nil:
		return moveState{why: "what the move needs could not be read: the tenant's status did not answer"}
	case sr.use.GetSwitching():
		return moveState{step: moveSwitching, replica: nearestReplica(sr.replicas, st.GetName())}
	}
	r := nearestReplica(sr.replicas, st.GetName())
	switch {
	case r == nil:
		return moveState{step: moveAttach}
	case r.GetSeriesCopying() > 0:
		return moveState{step: moveWait, replica: r}
	case r.GetSeriesPending() > 0:
		return moveState{step: moveBackfill, replica: r}
	}
	return moveState{step: moveSwitch, replica: r}
}

// moveWords are what one step says on its screen: what it is for, what the
// choice does and what happens next.
type moveWords struct {
	what, choice, next string
}

// wordsOf are the words of the step the state stands at, for the storage name.
func (m moveState) wordsOf(name string) moveWords {
	rep := clean(m.replica.GetReplica())
	prim := clean(name)
	switch m.step {
	case moveAttach:
		return moveWords{
			what:   "A replica is a second copy of " + prim + ", kept in step by the server. The new storage must belong to this tenant, hold no archived file and be named by no receiver or route; add one first (the storages screen) if there is none.",
			choice: "Choose the empty storage on the next screen. It counts what will be copied and asks before anything is attached.",
			next:   "The copy is queued; this screen then names the next step.",
		}
	case moveBackfill:
		return moveWords{
			what:   rep + " is attached to " + prim + ", but " + num(m.replica.GetSeriesPending()) + " series are not copied and nothing is copying now. A backfill queues the job that copies them; asking again while a job is queued or running starts nothing more.",
			choice: "Asks, then queues the copy. Nothing on " + prim + " changes: the copy only reads it.",
			next:   "The copy runs on the server and this screen shows how far it is.",
		}
	case moveWait:
		return moveWords{
			what:   "The server is copying to " + rep + ": " + num(m.replica.GetSeriesCopying()) + " series being copied, " + num(m.replica.GetSeriesPending()) + " waiting, " + num(m.replica.GetSeriesInStep()) + " in step. Nothing is needed from you. You may leave: the storage's screen names this step until the copy is in step.",
			choice: "Reads the progress again; the screen also does so by itself every few seconds.",
			next:   "When every series is in step, the next step is the preview of the switch.",
		}
	case moveSwitch:
		return moveWords{
			what:   rep + " holds every series of " + prim + " in step. The preview asks the server what the switch would do and changes nothing; it names what stands in its way (a clean scrub of " + rep + " and an empty rebuild compare from it come first) and gives the token the confirmation needs.",
			choice: "Opens the preview. The confirmation after it says what changes and how to undo it.",
			next:   "Confirming pauses writes to " + prim + " for a moment, swaps the two storages' places and resumes; reads go on, senders try again.",
		}
	case moveSwitching:
		return moveWords{
			what:   "A switch of " + prim + " is running: its receivers refuse new data until it ends, and it runs to its end whatever becomes of this screen.",
			choice: "Reads the progress again.",
			next:   "When it ends, " + prim + " is served from the new place and " + rep + " holds the old one as a copy in step.",
		}
	}
	return moveWords{what: m.why}
}

// moveStepLine is the line of a step in the list of the five: done, the one
// to do now, or later.
func moveStepLine(c *ctx, i int, title string, now int) string {
	n := i + 1
	text := itoa(int64(n)) + ". " + title
	switch {
	case n < now:
		return "  " + c.st.good("done") + "   " + text
	case n == now:
		return "  " + c.st.bold("now") + "    " + text
	}
	return "  " + c.st.faint("later") + "  " + c.st.faint(text)
}

// movePanels are the panels of the move screen: the five steps and where the
// move stands, what the step is for and does, and the copy's own numbers.
func movePanels(c *ctx, ref any) []panelSpec {
	sr, _ := ref.(storageRef)
	m := deriveMove(sr)
	name := sr.storage.GetName()
	w := m.wordsOf(name)
	steps := panelSpec{title: "The move, step by step", wide: true, lines: func(inner int) []string {
		var out []string
		for i, t := range moveTitles {
			out = append(out, moveStepLine(c, i, t, m.number()))
		}
		return out
	}}
	this := panelSpec{title: "This step", wide: true, lines: func(inner int) []string {
		out := wrap(w.what, inner)
		if m.step == moveNone {
			return out
		}
		out = append(out, "")
		out = append(out, wrap("Enter: "+w.choice, inner)...)
		return append(out, wrap("Then: "+w.next, inner)...)
	}}
	ps := []panelSpec{steps, this}
	if m.replica != nil {
		pairs := replicaPairs(c, m.replica)
		if sr.use != nil && sr.use.GetLastSwitchTime() != nil {
			pairs = append(pairs, pair{"Last switch of " + clean(name), output.Time(sr.use.GetLastSwitchTime(), c.loc) + ", generation " + itoa(sr.use.GetSwitchGeneration())})
		}
		ps = append(ps, rowsPanel(c, "The copy", pairs))
	}
	return ps
}

// moveActions are the keys of the move screen: the next step, and while a
// replica exists that has not been switched to, its undo.
func moveActions(c *ctx, tenant, name string, m moveState) []action {
	var acts []action
	switch m.step {
	case moveAttach:
		acts = append(acts, action{key: "n", help: "pick the empty storage to attach", group: "Next step", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return newAttachReplicaFlow(c, tenant, name)
		}})
	case moveBackfill:
		acts = append(acts, action{key: "n", help: "copy what the replica lacks", group: "Next step", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newMoveBackfill(c, tenant, name, m.replica.GetReplica()), nil)
		}})
	case moveWait, moveSwitching:
		acts = append(acts, action{key: "n", help: "read the progress again", group: "Next step", do: func(c *ctx, self screen, _ any) tea.Cmd {
			id := self.sid()
			return func() tea.Msg { return deliverMsg{to: id, msg: reloadMsg{}} }
		}})
	case moveSwitch:
		acts = append(acts, action{key: "n", help: "preview the switch", group: "Next step", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newSwitchPreview(c, tenant, name, m.replica.GetReplica())
			return push(s, cmd)
		}})
	}
	if m.replica != nil && m.step != moveSwitching {
		rep := m.replica.GetReplica()
		acts = append(acts, action{key: "u", help: "undo the attach: detach " + clean(rep) + ", nothing is deleted", group: "Stop", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newDetachReplica(c, tenant, rep), nil)
		}})
	}
	return acts
}

// newMoveBackfill is the backfill form of a move, with the step's words
// before the form's own.
func newMoveBackfill(c *ctx, tenant, primary, replica string) screen {
	f, _ := newBackfillReplica(c, tenant, replica).(formScreen)
	f.intro = append([]string{"Step 2 of 5 in moving off " + clean(primary) + ": copy what " + clean(replica) + " lacks, then wait for it to be in step."}, f.intro...)
	f.cmd = "nopacs replica backfill " + clean(tenant) + " " + clean(replica)
	f.topic = topicSwitch
	// The move's own screen is where the copy is followed: it shows how far
	// the replica is from being in step and offers the next step, so the job
	// is not opened over it.
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(jobQueuedMsg)
		if !ok {
			return f, nil, false
		}
		return f, backThen(max(f.pop, 1), m.note, nil), true
	}
	return f
}

// moveScreen is the screen of a move: where it stands and its next step. It
// reads again when a screen it opened returns, and by itself while the copy or
// a switch is under way, and at the step that queues the copy too: the job
// the step queued ends on the server while the screen is open, and the next
// step must appear without a key.
type moveScreen struct {
	detailScreen
	tenant, name string
}

// newMoveScreen opens the move off a storage and reads where it stands.
func newMoveScreen(c *ctx, tenant, name string) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Move " + clean(name) + " to another storage", crumbText: "move", topic: topicSwitch,
		ref: storageRef{storage: &v1.Storage{Name: name}}, loading: true, panels: movePanels,
		cmd: "nopacs replica attach " + clean(tenant) + " NEW --primary " + clean(name) + "   (then: replica backfill, replica list, replica switch)"}
	d.autoRefresh = c.refresh > 0
	d.refetch = func(c *ctx, id int, _ any) tea.Cmd { return readMove(c, id, tenant, name) }
	s := moveScreen{detailScreen: d, tenant: tenant, name: name}
	cmds := []tea.Cmd{readMove(c, s.id, tenant, name)}
	if c.refresh > 0 {
		cmds = append(cmds, tick(c, s.id))
	}
	return s, tea.Batch(cmds...)
}

// readMove reads the storage and the tenant's status the move is derived from.
func readMove(c *ctx, owner int, tenant, name string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		sr, err := readStorage(ctx, cl, tenant, name)
		if err != nil {
			return failMsg{err}
		}
		return detailMsg{ref: sr}
	})
}

// update applies a message; the keys follow the step the answer puts the move
// at, and the timer reads again only while something is under way.
func (s moveScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	if _, ok := msg.(tickMsg); ok {
		if c.refresh <= 0 {
			return s, nil
		}
		cmd := tick(c, s.id)
		sr, _ := s.ref.(storageRef)
		if m := deriveMove(sr); c.topID != s.id || s.loading || (m.step != moveWait && m.step != moveSwitching && m.step != moveBackfill) || c.holds(s.id) {
			return s, cmd
		}
		s.loading = true
		return s, tea.Batch(cmd, readMove(c, s.id, s.tenant, s.name))
	}
	if k, ok := msg.(tea.KeyPressMsg); ok && k.String() == "esc" {
		// The storage's screen reads again, so it names the step this one
		// ended at.
		return s, back(true, "")
	}
	next, cmd := s.detailScreen.update(c, msg)
	d, ok := next.(detailScreen)
	if !ok {
		return next, cmd
	}
	s.detailScreen = d
	sr, _ := d.ref.(storageRef)
	s.actions = moveActions(c, s.tenant, s.name, deriveMove(sr))
	return s, cmd
}

// movePanel is the panel of a storage's screen that names the next step of a
// move off it; it is empty when the storage cannot start one.
func movePanel(c *ctx, sr storageRef) panelSpec {
	m := deriveMove(sr)
	return panelSpec{title: "Move to another storage", lines: func(inner int) []string {
		if m.step == moveNone {
			return nil
		}
		text := "Next: step " + itoa(int64(m.number())) + " of 5, " + strings.ToLower(moveTitles[m.number()-1][:1]) + moveTitles[m.number()-1][1:]
		if m.step == moveSwitching {
			text = "A switch is running (step 5 of 5)"
		}
		return append(wrap(text, inner), wrap("Choose \"move to another storage\" to go on.", inner)...)
	}}
}
