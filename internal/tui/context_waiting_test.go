// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/contexts"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

const waitingServer = "https://waiting.example:8443"

// withWaitingContext adds a context named "waiting", whose key was asked for
// and not approved, to the rig's file of contexts. Its key file is its own, so
// a test can tell that nothing read or sent it.
func withWaitingContext(t *testing.T, getenv func(string) string) string {
	t.Helper()
	path := getenv(contexts.EnvConfig)
	dir := filepath.Dir(path)
	doc, err := json.Marshal(contexts.File{Version: 1, Current: "first", Contexts: map[string]contexts.Context{
		"first":   {Server: "https://first.example:8443", KeyFile: filepath.Join(dir, "key")},
		"second":  {Server: "https://second.example:8443", KeyFile: filepath.Join(dir, "key"), Tenant: "other"},
		"waiting": {Server: waitingServer, KeyFile: filepath.Join(dir, "waiting.key"), Pending: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// reachedWaiting says whether any client was made for the waiting context's
// server or with its key file.
func reachedWaiting(r *contextRig) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, cfg := range r.dialed {
		if cfg.Server == waitingServer || filepath.Base(cfg.KeyFile) == "waiting.key" {
			return true
		}
	}
	return false
}

// TestWaitingContextIsNeverDialedOnTheContextsScreen guards the key of a
// request nobody has approved: the Contexts screen shows the state "waiting
// for approval" with the explanation under the table, before any check and
// after the check of every server, and neither makes a client for it, since
// the server does not know the key and each call with it counts as a failed
// call of this computer's address.
func TestWaitingContextIsNeverDialedOnTheContextsScreen(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newContextRig(t, w, h)
		withWaitingContext(t, r.m.c.getenv)
		r.key("6")
		r.expect("Contexts  [3 rows]", "waiting", "not checked")
		r.key("down", "down")
		r.expectJoined("waiting for approval", "key not sent; run nopacs key request status --context waiting, or wait")
		r.key("c")
		r.key("down", "down")
		r.expect("up", "waiting for approval")
		r.expectJoined("nopacs key request status --context waiting")
		if reachedWaiting(r) {
			t.Fatalf("a client was made for the waiting context: %v", r.dialed)
		}
	})
}

// TestWaitingContextIsRefusedOnConnectBeforeAnyCall guards enter on a waiting
// context: no switch form and no client, only the explanation of what the
// context is and what to do.
func TestWaitingContextIsRefusedOnConnectBeforeAnyCall(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newContextRig(t, w, h)
		withWaitingContext(t, r.m.c.getenv)
		r.key("6")
		r.key("down", "down", "enter")
		r.expect("Context waiting is waiting for approval")
		r.expectJoined("nopacs key request status --context waiting", "nothing was asked of any server", "an administrator approves it with the request's code")
		r.refuse("Switch to context")
		r.key("esc")
		r.expect("Contexts  [3 rows]")
		if len(r.dialed) != 0 || r.m.c.current != "first" {
			t.Fatalf("a waiting context was connected to: %v, in use %q", r.dialed, r.m.c.current)
		}
	})
}

// TestWaitingContextIsRefusedAsDefault guards m on a waiting context: it
// explains instead of saving, and the file's default stays what it was.
func TestWaitingContextIsRefusedAsDefault(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newContextRig(t, w, h)
		path := withWaitingContext(t, r.m.c.getenv)
		r.key("6")
		r.key("down", "down", "m")
		r.expect("Context waiting is waiting for approval")
		r.expectJoined("nopacs key request status --context waiting")
		loc, err := contexts.Locate(r.m.c.getenv)
		if err != nil {
			t.Fatal(err)
		}
		file, err := contexts.Load(loc)
		if err != nil {
			t.Fatal(err)
		}
		if file.Current != "first" {
			t.Fatalf("the file's default is %q (%s), want first", file.Current, path)
		}
		if len(r.dialed) != 0 {
			t.Fatalf("a client was made: %v", r.dialed)
		}
	})
}

// TestWaitingContextCommandsRefuseWhenTheFileChangedUnderTheScreen guards the
// commands themselves: a screen that read the context before it was marked
// waiting still sends no key, because the file is read again at the choice.
func TestWaitingContextCommandsRefuseWhenTheFileChangedUnderTheScreen(t *testing.T) {
	r := newContextRig(t, 120, 30)
	withWaitingContext(t, r.m.c.getenv)
	owner := r.m.top().sid()
	seen := contexts.Context{Server: waitingServer, KeyFile: filepath.Join(filepath.Dir(r.m.c.getenv(contexts.EnvConfig)), "waiting.key"), Pending: true}
	got := unwrapDone(switchContext(r.m.c, owner, "waiting", seen)())
	fail, ok := got.(failMsg)
	if !ok || fault.KindOf(fail.err) != fault.Precondition {
		t.Fatalf("switching to a waiting context answered %#v", got)
	}
	got = unwrapDone(makeDefaultContext(r.m.c, owner, contextEntry{name: "waiting", saved: seen})())
	if fail, ok := got.(failMsg); !ok || fault.KindOf(fail.err) != fault.Precondition {
		t.Fatalf("making a waiting context the default answered %#v", got)
	}
	if len(r.dialed) != 0 {
		t.Fatalf("a client was made: %v", r.dialed)
	}
}

// TestProgramStartedOnAWaitingContextSaysSoAndSendsNothing guards the start of
// the program on a context whose key request is undecided: no client exists,
// the first screen is the contexts screen with the explanation on the bottom
// line and under the table, the other contexts are offered, and no call is
// made (a client made at all fails the test).
func TestProgramStartedOnAWaitingContextSaysSoAndSendsNothing(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		dir := t.TempDir()
		path := filepath.Join(dir, "contexts.json")
		getenv := func(k string) string {
			if k == contexts.EnvConfig {
				return path
			}
			return ""
		}
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		withWaitingContext(t, getenv)
		fake := fakeserver.New()
		fake.Now = func() time.Time { return fixedNow }
		dialed := 0
		m := newModel(context.Background(), Options{
			Waiting: "waiting", Getenv: getenv, Now: func() time.Time { return fixedNow }, Location: zone, NoRefresh: true,
			dial: func(client.Config) (*client.Client, error) {
				dialed++
				return nil, fault.New(fault.Unavailable, "no call is made for a waiting context")
			},
		})
		r := &rig{t: t, fake: fake, m: m, w: w, h: h}
		r.send(tea.WindowSizeMsg{Width: w, Height: h})
		r.exec(m.Init())
		r.record()
		r.expect("Contexts  [3 rows]", "first", "second", "waiting", "not connected")
		r.expectJoined("context waiting is waiting for approval")
		r.expectJoined("key not sent; choose another context")
		r.key("down", "down")
		r.expectJoined("waiting for approval", "key not sent; run nopacs key request status --context waiting, or wait")
		r.key("enter")
		r.expect("Context waiting is waiting for approval")
		r.expectJoined("an administrator approves it with the request's code")
		if dialed != 0 || fake.Requests() != 0 || r.m.c.client != nil {
			t.Fatalf("the waiting context was reached: %d clients made, %d requests", dialed, fake.Requests())
		}
	})
}

// unwrapDone gives the message a call answered with.
func unwrapDone(msg tea.Msg) tea.Msg {
	if d, ok := msg.(doneMsg); ok {
		return d.msg
	}
	return msg
}
