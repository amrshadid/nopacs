// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// testSettings is the list of settings of the tests' fake: the server's own,
// with one a tenant may override, which the server's list does not have yet.
// It is made here, in the tests, and never ships.
func testSettings() *settings.Table {
	period := func(v string) error {
		_, err := settings.ParseDuration(v)
		return err
	}
	defs := settings.Builtin()
	for i := range defs {
		if defs[i].Name == settings.ReceiverPorts {
			// The ports the fake allots every tenant: where it chooses the
			// port of a receiver added with none, and the ports the tests
			// type.
			defs[i].Default = "11120-11139,11200,11300-11309"
		}
	}
	t, err := settings.New(append(defs,
		settings.Definition{Name: "test.retention", Default: "365d", TenantOverride: true, Validate: period})...)
	if err != nil {
		panic(err)
	}
	return t
}

// fixedNow is the clock of every test, so times in a view are the same on every
// run.
var fixedNow = time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

// zone is the zone times are shown in: not UTC, so a test that forgot to
// convert would show a different hour.
var zone = time.FixedZone("EAT", 3*60*60)

// testSecret is the secret the fake makes for the first key it creates; the
// fake builds it from the key's id, and the tests look for it everywhere.
const testSecret = "nopacs_k00000000001_SSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSS"

// rig drives the root model with no terminal: key presses and the answers of a
// real fake server go in, frames come out. Every command a screen returns is
// run to the end, as Bubble Tea would, except that it happens inside send, so a
// test reads the screen after the whole chain has settled.
type rig struct {
	t      *testing.T
	fake   *fakeserver.Server
	m      model
	w, h   int
	quit   bool
	frames []string
	// tops records, for each frame, the type of the screen that was on top.
	tops []string
	// wholeHelp makes screen() return a help page whole.
	wholeHelp bool
}

// rigOptions are the few things a test changes about the rig.
type rigOptions struct {
	setup   func(*fakeserver.Server)
	timeout time.Duration
	// lazy leaves the model's first command unrun, for a test that runs it
	// itself.
	lazy bool
}

// newRig serves a fake on a unix socket, makes a client for it and a model of
// the given size, runs the model's first command, and checks the first frame.
func newRig(t *testing.T, w, h int, setup func(*fakeserver.Server)) *rig {
	t.Helper()
	return newRigWith(t, w, h, rigOptions{setup: setup})
}

// newRigWith is newRig with options.
func newRigWith(t *testing.T, w, h int, o rigOptions) *rig {
	t.Helper()
	fake := fakeserver.New()
	fake.Now = func() time.Time { return fixedNow }
	fake.Settings = testSettings()
	if o.setup != nil {
		o.setup(fake)
	}
	dir := fake.ServeUnix(t)
	cl, err := client.New(client.Config{DataDir: dir, Timeout: o.timeout})
	if err != nil {
		t.Fatalf("making a client: %v", err)
	}
	t.Cleanup(cl.Close)
	m := newModel(context.Background(), Options{
		Client: cl, Where: client.SocketPath(dir), Now: func() time.Time { return fixedNow },
		Location: zone, NoRefresh: true,
	})
	r := &rig{t: t, fake: fake, m: m, w: w, h: h}
	r.send(tea.WindowSizeMsg{Width: w, Height: h})
	if !o.lazy {
		r.exec(m.Init())
	}
	r.record()
	return r
}

// send gives the model a message, runs what it asks for until nothing is left,
// and checks the frame it ends on.
func (r *rig) send(msg tea.Msg) {
	r.t.Helper()
	var cmd tea.Cmd
	var next tea.Model
	next, cmd = r.m.Update(msg)
	r.m = next.(model)
	r.exec(cmd)
	r.record()
}

// exec runs a command and feeds its message back, depth first.
func (r *rig) exec(cmd tea.Cmd) {
	r.t.Helper()
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case nil:
	case tea.BatchMsg:
		for _, c := range msg {
			r.exec(c)
		}
	case tea.QuitMsg:
		r.quit = true
	default:
		var c tea.Cmd
		var next tea.Model
		next, c = r.m.Update(msg)
		r.m = next.(model)
		r.exec(c)
	}
}

// record keeps the current frame and checks that it fits the terminal: no more
// lines than rows, no line wider than the columns.
func (r *rig) record() {
	r.t.Helper()
	frame := r.m.View().Content
	checkFrame(r.t, frame, r.m.c.w, r.m.c.h)
	r.frames = append(r.frames, frame)
	r.tops = append(r.tops, fmt.Sprintf("%T", r.m.top()))
}

// checkFrame fails the test when a frame does not fit w columns by h rows.
func checkFrame(t *testing.T, frame string, w, h int) {
	t.Helper()
	lines := strings.Split(frame, "\n")
	if len(lines) > h {
		t.Errorf("a frame has %d lines for a terminal of %d rows:\n%s", len(lines), h, frame)
	}
	for _, l := range lines {
		if got := width(l); got > w {
			t.Errorf("a line is %d cells wide for a terminal of %d columns: %q", got, w, l)
		}
	}
}

// key sends one key by name: "enter", "esc", "down", "ctrl+c", "space", or a
// single character. On a tenant's screen, whose places are reached by the
// arrows and enter alone, a letter that names one of its places (the letter
// the place has in the registry) is sent as the arrows that reach it and
// enter, so a test says which place it opens; a letter the caller's role does
// not offer is sent as it is and does nothing. rig.send gives a key to the
// model untranslated.
func (r *rig) key(names ...string) {
	r.t.Helper()
	for _, n := range names {
		if ts, ok := r.m.top().(tenantScreen); ok && len([]rune(n)) == 1 {
			acts := orderActions(ts.actions)
			for i, a := range acts {
				if a.key != n {
					continue
				}
				for ; ts.sel < i; ts.sel++ {
					r.send(keyMsg("down"))
				}
				for ; ts.sel > i; ts.sel-- {
					r.send(keyMsg("up"))
				}
				n = "enter"
				break
			}
		}
		if len([]rune(n)) == 1 && !sharedLetters[n] && !r.m.bar.open {
			r.chooseAction(n)
			continue
		}
		if n == "enter" {
			r.enter()
			continue
		}
		r.send(keyMsg(n))
	}
}

// enter presses enter, and once more on a detail screen whose selected action
// was past an edge of the terminal: the first press brings it into view.
func (r *rig) enter() {
	r.t.Helper()
	if top, ok := r.m.top().(interface{ detail() detailScreen }); ok && !r.m.bar.open && (top.detail().actionBelow(r.m.c) || top.detail().actionAbove(r.m.c)) {
		r.send(keyMsg("enter"))
	}
	r.send(keyMsg("enter"))
}

// chooseAction does the action of the list or detail screen on top whose
// letter is n, by the arrows and enter (through the menu tab opens, on a
// list), as a person now does. A letter that names no action of the screen is
// sent as it is.
func (r *rig) chooseAction(n string) {
	r.t.Helper()
	switch top := r.m.top().(type) {
	case interface{ list() listScreen }:
		acts := orderActions(top.list().rowActions())
		for i, a := range acts {
			if a.key != n {
				continue
			}
			r.send(keyMsg("tab"))
			for range i {
				r.send(keyMsg("down"))
			}
			r.send(keyMsg("enter"))
			return
		}
	case interface{ menu() []action }:
		for i, a := range orderActions(top.menu()) {
			if a.key != n {
				continue
			}
			r.send(keyMsg("tab"))
			for range i {
				r.send(keyMsg("down"))
			}
			r.send(keyMsg("enter"))
			return
		}
	case interface{ detail() detailScreen }:
		d := top.detail()
		for i, a := range orderActions(d.actions) {
			if a.key != n {
				continue
			}
			for ; d.sel < i; d.sel++ {
				r.send(keyMsg("down"))
			}
			for ; d.sel > i; d.sel-- {
				r.send(keyMsg("up"))
			}
			r.enter()
			return
		}
	}
	r.send(keyMsg(n))
}

// list lets the rig reach the list inside every screen that embeds one.
func (l listScreen) list() listScreen { return l }

// detail lets the rig reach the detail screen inside every screen that embeds
// one.
func (d detailScreen) detail() detailScreen { return d }

// openHome opens the item of the home screen with the label by the arrows
// and enter.
func (r *rig) openHome(label string) {
	r.t.Helper()
	m, ok := r.m.top().(menuScreen)
	if !ok {
		r.t.Fatalf("the screen on top is %T, not home", r.m.top())
	}
	for i, it := range m.items {
		if it.label != label {
			continue
		}
		for ; m.cursor < i; m.cursor++ {
			r.key("down")
		}
		for ; m.cursor > i; m.cursor-- {
			r.key("up")
		}
		r.key("enter")
		return
	}
	r.t.Fatalf("home offers no %q", label)
}

// typeText sends each character of s as its own key.
func (r *rig) typeText(s string) {
	r.t.Helper()
	for _, ch := range s {
		r.send(keyMsg(string(ch)))
	}
}

// keyMsg builds the key press a terminal would send for a name.
func keyMsg(name string) tea.KeyPressMsg {
	special := map[string]rune{
		"enter": tea.KeyEnter, "esc": tea.KeyEscape, "up": tea.KeyUp, "down": tea.KeyDown,
		"left": tea.KeyLeft, "right": tea.KeyRight, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown,
		"home": tea.KeyHome, "end": tea.KeyEnd, "tab": tea.KeyTab, "backspace": tea.KeyBackspace,
		"delete": tea.KeyDelete,
	}
	switch {
	case name == "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case name == "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case strings.HasPrefix(name, "ctrl+"):
		return tea.KeyPressMsg{Code: rune(name[len("ctrl+")]), Mod: tea.ModCtrl}
	}
	if code, ok := special[name]; ok {
		return tea.KeyPressMsg{Code: code}
	}
	r := []rune(name)
	return tea.KeyPressMsg{Code: r[0], Text: name}
}

// screen is the current frame. On a help screen it is the title and the keys
// section only, which is what the tests of a screen's keys read: the prose of
// a help page names features that a key the caller lacks would also name. A
// test of the page itself reads wholeHelp.
func (r *rig) screen() string {
	s := r.m.View().Content
	if h, ok := r.m.top().(helpScreen); ok && !r.wholeHelp {
		head := strings.Split(s, "\n")
		return strings.Join(append(head[:min(2, len(head))], keysSection(h.lines(r.m.c))...), "\n")
	}
	return s
}

// keysSection is the lines of a help page between the heading "Keys" and the
// next heading, all of them, whatever the height of the terminal.
func keysSection(lines []string) []string {
	start, end := -1, len(lines)
	for i, l := range lines {
		switch {
		case strings.TrimSpace(l) == "Keys" && start < 0:
			start = i
		case start >= 0 && i > start && strings.HasPrefix(l, "  ") && !strings.HasPrefix(l, "   ") && strings.TrimSpace(l) != "":
			end = min(end, i)
		}
	}
	if start < 0 {
		return lines
	}
	return lines[start:end]
}

// lines is the current frame split into lines.
func (r *rig) lines() []string { return strings.Split(r.screen(), "\n") }

// expect fails the test unless the current frame holds every text.
func (r *rig) expect(texts ...string) {
	r.t.Helper()
	s := r.screen()
	for _, want := range texts {
		if !strings.Contains(s, want) {
			r.t.Errorf("the screen does not show %q:\n%s", want, s)
		}
	}
}

// expectJoined fails the test unless the current frame holds each text
// once the frame's lines are joined with single spaces: for a message whose
// wrap moves with a path it names (a temporary directory's length differs
// from one system to another).
func (r *rig) expectJoined(texts ...string) {
	r.t.Helper()
	s := strings.Join(strings.Fields(r.screen()), " ")
	for _, want := range texts {
		if !strings.Contains(s, want) {
			r.t.Errorf("the screen does not show %q, its lines joined:\n%s", want, r.screen())
		}
	}
}

// refuse fails the test if the current frame holds any of the texts.
func (r *rig) refuse(texts ...string) {
	r.t.Helper()
	s := r.screen()
	for _, bad := range texts {
		if strings.Contains(s, bad) {
			r.t.Errorf("the screen shows %q and must not:\n%s", bad, s)
		}
	}
}

// calls counts the requests the server has seen for a method, by name.
func (r *rig) calls(method string) int {
	n := 0
	for _, s := range r.fake.SeenRequests() {
		if strings.HasSuffix(s.URL, "/"+method) {
			n++
		}
	}
	return n
}

// sizes are the two terminals every screen is tested at.
var sizes = []struct{ w, h int }{{80, 24}, {200, 50}}

// forSizes runs a test body at both sizes.
func forSizes(t *testing.T, body func(t *testing.T, w, h int)) {
	t.Helper()
	for _, s := range sizes {
		t.Run(fmt.Sprintf("%dx%d", s.w, s.h), func(t *testing.T) { body(t, s.w, s.h) })
	}
}

// addTenants puts n ready tenants named t000, t001, ... in the fake.
func addTenants(f *fakeserver.Server, n int) {
	for i := range n {
		f.AddTenant(&v1.Tenant{
			Name: fmt.Sprintf("t%03d", i), DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE,
			State: v1.TenantState_TENANT_STATE_READY, CreateTime: timestamppb.New(fixedNow.Add(-time.Duration(i) * time.Hour)),
		})
	}
}

// addKeys puts n keys with ids k00000000100, ... in the fake.
func addKeys(f *fakeserver.Server, n int) {
	for i := range n {
		f.AddKey(&v1.Key{
			Id: fmt.Sprintf("k%011d", 100+i), Holder: fmt.Sprintf("holder %d", i),
			CreateTime: timestamp(-i), ExpireTime: timestamp(24 * 30),
		})
	}
}

// sizeMsg is the message a terminal sends when it is resized.
func sizeMsg(w, h int) tea.Msg { return tea.WindowSizeMsg{Width: w, Height: h} }

// timestamp is the fixed time moved by hours.
func timestamp(hours int) *timestamppb.Timestamp {
	return timestamppb.New(fixedNow.Add(time.Duration(hours) * time.Hour))
}
