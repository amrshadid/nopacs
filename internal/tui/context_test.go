// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"connectrpc.com/grpchealth/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/contexts"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// contextRig is a rig on a first fake with a file of contexts that names a
// second server, which a test reaches through the dial seam where the file
// holds an address. dialed records the configuration each client was made with.
type contextRig struct {
	*rig
	second *fakeserver.Server
	dialed []client.Config
	// made holds the clients the dial seam made; closed those the program closed.
	made, closed []*client.Client
	// mu guards dialed and made: a check of every server dials from several
	// goroutines at once.
	mu sync.Mutex
}

// newContextRig serves two fakes and writes a file of three contexts: the one in
// use (an address no test dials), the second server's, and one whose server does
// not answer. The key variable is set in the environment the program is given,
// to show that no context is sent it.
func newContextRig(t *testing.T, w, h int) *contextRig {
	t.Helper()
	first := fakeserver.New()
	first.Now = func() time.Time { return fixedNow }
	addTenants(first, 1)
	second := fakeserver.New()
	second.Now = func() time.Time { return fixedNow }
	second.Version = "9.9.9"
	second.AddTenant(&v1.Tenant{Name: "other", DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE, State: v1.TenantState_TENANT_STATE_READY})
	secondDir := second.ServeUnix(t)
	firstDir := first.ServeUnix(t)
	cl, err := client.New(client.Config{DataDir: firstDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cl.Close)

	dir := t.TempDir()
	keyFile := filepath.Join(dir, "key")
	file := filepath.Join(dir, "contexts.json")
	doc, err := json.Marshal(contexts.File{Version: 1, Current: "first", Contexts: map[string]contexts.Context{
		"first":  {Server: "https://first.example:8443", KeyFile: keyFile},
		"second": {Server: "https://second.example:8443", KeyFile: keyFile, Tenant: "other"},
		"down":   {Server: "https://down.example:8443", KeyFile: keyFile},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, doc, 0o600); err != nil {
		t.Fatal(err)
	}

	cr := &contextRig{second: second}
	o := Options{
		Client: cl, Where: client.SocketPath(firstDir), Now: func() time.Time { return fixedNow }, Location: zone, NoRefresh: true,
		Context: "first",
		Getenv: func(k string) string {
			switch k {
			case contexts.EnvConfig:
				return file
			case client.EnvKey:
				return testSecret
			}
			return ""
		},
		onClose: func(cl *client.Client) { cr.closed = append(cr.closed, cl) },
		dial: func(cfg client.Config) (*client.Client, error) {
			cr.mu.Lock()
			cr.dialed = append(cr.dialed, cfg)
			cr.mu.Unlock()
			switch cfg.Server {
			case "https://second.example:8443":
				cl, err := client.New(client.Config{DataDir: secondDir})
				if err == nil {
					cr.mu.Lock()
					cr.made = append(cr.made, cl)
					cr.mu.Unlock()
				}
				return cl, err
			}
			return nil, fault.New(fault.Unavailable, "cannot reach "+cfg.Server)
		},
	}
	m := newModel(context.Background(), o)
	cr.rig = &rig{t: t, fake: first, m: m, w: w, h: h}
	cr.send(tea.WindowSizeMsg{Width: w, Height: h})
	cr.exec(m.Init())
	cr.record()
	return cr
}

// TestContextScreenSwitchesWithoutRestartingAndAsksFirst guards the contexts
// screen: it lists the file's contexts with the one in use and the default
// marked and no path of a key file; switching asks before anything is dialed;
// the client made for the context is the one every call uses from then on, the
// key variable is never given to it, the header names the server's build and
// warns of a mismatch as whoami does, and the screens opened over the other
// server are closed.
func TestContextScreenSwitchesWithoutRestartingAndAsksFirst(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newContextRig(t, w, h)
		r.key("6")
		r.expect("Contexts  [3 rows]", "first", "second", "down", "in use, the default", "other")
		// On 80 columns the table cuts the longest address, which the pane under
		// it gives whole for the row the cursor is on.
		r.key("down", "down")
		r.expect("https://second.example:8443")
		r.key("up", "up")
		// The key file's path is never drawn, with the separator of the system.
		r.refuse("keyFile", string(filepath.Separator)+"key", testSecret)

		// Asked first: nothing is dialed until yes.
		r.key("enter")
		r.expect("Switch to context down", "https://down.example:8443")
		r.key("esc", "down", "down", "enter")
		r.expect("Switch to context second", "reconnects to https://second.example:8443", "Every screen opened now is closed")
		r.key("enter")
		r.expect("choose yes to switch")
		if len(r.dialed) != 0 {
			t.Fatalf("a client was made before yes was chosen: %v", r.dialed)
		}

		// A server that does not answer leaves the program as it is.
		r.key("esc", "up", "up", "enter", "right", "enter")
		r.expect("Switch to context down", "cannot reach https://down.example:8443")
		if r.m.c.current != "first" {
			t.Fatalf("the program left its context for one that did not answer: %q", r.m.c.current)
		}
		r.key("esc", "down", "down", "enter", "right")
		before := r.fake.Requests()
		r.key("enter")
		if len(r.dialed) != 2 {
			t.Fatalf("the clients made: %v", r.dialed)
		}
		cfg := r.dialed[1]
		if cfg.Server != "https://second.example:8443" || cfg.KeyFile != filepath.Join(filepath.Dir(cfg.KeyFile), "key") || cfg.Getenv(client.EnvKey) != "" {
			t.Fatalf("the client was made with %+v, and it must not be given the key variable", cfg)
		}
		r.expect("Home", "Tenants", "switched to context second")
		r.refuse(testSecret)
		if r.m.c.current != "second" {
			t.Fatalf("the context in use: %q", r.m.c.current)
		}

		// The header names the server's build and warns of the mismatch.
		if w >= 200 {
			r.expect("server 9.9.9", "this program is", "they may not understand each other", "warning: the server is 9.9.9 and this program is")
		} else {
			r.expect("server 9.9.9")
		}

		// Every call now reaches the second server and no more the first.
		r.key("1")
		r.expect("Tenants", "other")
		r.refuse("t000")
		if r.fake.Requests() != before {
			t.Fatalf("the first server was called after the switch: %d then %d requests", before, r.fake.Requests())
		}
	})
}

// TestVersionMismatchIsWarnedAtTheStart guards the header of a program started
// against a server of another build: it names the server's version and says the
// two may not understand each other, as whoami warns; a server of the same
// build is named without a warning.
func TestVersionMismatchIsWarnedAtTheStart(t *testing.T) {
	r := newRig(t, 200, 30, func(f *fakeserver.Server) { f.Version = "9.9.9" })
	r.expect("server 9.9.9 (this program is", "they may not understand each other",
		"warning: the server is 9.9.9 and this program is", "(see nopacs version)")

	r = newRig(t, 200, 30, nil)
	r.expect("server ")
	r.refuse("may not understand each other")
}

// TestContextFileProblemIsShownAndTheProgramGoesOn guards a file of contexts the
// program cannot read: its message is on the bottom line and the program stays
// on the server it has.
func TestContextFileProblemIsShownAndTheProgramGoesOn(t *testing.T) {
	r := newContextRig(t, 120, 30)
	bad := filepath.Join(t.TempDir(), "contexts.json")
	if err := os.WriteFile(bad, []byte(`{"version":1,"contexts":{"x":{"server":"https://x","keyFile":"relative"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r.m.c.getenv = func(k string) string {
		if k == contexts.EnvConfig {
			return bad
		}
		return ""
	}
	r.key("6")
	r.expect("the contexts file")
	r.refuse("relative")
	if r.m.c.current != "first" {
		t.Fatalf("the context in use changed: %q", r.m.c.current)
	}
}

// TestSwitchStoppedAfterItsAnswerWasMadeIsNotApplied guards a switch the person
// stops after the client was made and who-am-I answered, before the program
// handled the answer: the program stays on its context and the client the
// answer carries is closed, not used and not leaked.
func TestSwitchStoppedAfterItsAnswerWasMadeIsNotApplied(t *testing.T) {
	r := newContextRig(t, 120, 30)
	owner := r.m.top().sid()
	loc, err := contexts.Locate(r.m.c.getenv)
	if err != nil {
		t.Fatal(err)
	}
	file, err := contexts.Load(loc)
	if err != nil {
		t.Fatal(err)
	}
	// Running the command takes it to its answer: the client exists and
	// who-am-I answered.
	answer := switchContext(r.m.c, owner, "second", file.Contexts["second"])()
	if len(r.made) != 1 {
		t.Fatalf("the switch made %d clients: %#v", len(r.made), answer)
	}
	if !r.m.c.cancelOwner(owner) {
		t.Fatalf("the switch was not a call the screen waited for")
	}
	r.send(answer)
	if r.m.c.current != "first" || r.m.c.client == r.made[0] {
		t.Fatalf("a stopped switch was applied: context %q", r.m.c.current)
	}
	if len(r.closed) != 1 || r.closed[0] != r.made[0] {
		t.Fatalf("the client of the stopped switch was not closed: %d closed", len(r.closed))
	}
	if len(r.m.c.owned) != 0 {
		t.Fatalf("the program holds %d clients it made", len(r.m.c.owned))
	}
	r.refuse("switched to context")

	// An answer no call waits for (its table was reset by another switch) is
	// dropped the same way.
	stray := switchedMsg{name: "second", client: r.made[0], where: "x", principal: &v1.Principal{}}
	r.send(doneMsg{call: 9999, to: owner, msg: stray})
	if r.m.c.current != "first" || len(r.closed) != 2 {
		t.Fatalf("an unknown switch answer: context %q, %d closed", r.m.c.current, len(r.closed))
	}
}

// TestSwitchRefusedWhenTheContextChangedAfterTheListWasMade guards the address
// the person confirmed: when the file's entry changed between the list and the
// yes, nothing is dialed, the list is read again and shows the new address.
func TestSwitchRefusedWhenTheContextChangedAfterTheListWasMade(t *testing.T) {
	r := newContextRig(t, 120, 30)
	r.key("6")
	r.expect("Contexts  [3 rows]", "https://second.example:8443")
	r.key("down", "down", "enter")
	r.expect("Switch to context second", "reconnects to https://second.example:8443")

	file := r.m.c.getenv(contexts.EnvConfig)
	keyFile := filepath.Join(filepath.Dir(file), "key")
	doc, err := json.Marshal(contexts.File{Version: 1, Current: "first", Contexts: map[string]contexts.Context{
		"first":  {Server: "https://first.example:8443", KeyFile: keyFile},
		"second": {Server: "https://elsewhere.example:8443", KeyFile: keyFile, Tenant: "other"},
		"down":   {Server: "https://down.example:8443", KeyFile: keyFile},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	r.key("right", "enter")
	r.expect("context second changed in the file since the list was made", "Contexts", "https://elsewhere.example:8443")
	if len(r.dialed) != 0 || len(r.made) != 0 || r.m.c.current != "first" {
		t.Fatalf("a changed context was dialed: %v, in use %q", r.dialed, r.m.c.current)
	}
}

// TestContextScreenChecksServersOnlyOnRequest guards the state column of the
// contexts screen: nothing is dialed when the list opens and the column reads
// "not checked"; c asks every server, without a key first, then who the key is,
// and the column shows up for a server that serves, not serving for one that
// answers NOT_SERVING (and then no key is sent to it), and down, with the reason
// on the line under the table, for one that cannot be reached; the key variable
// of the environment is never given to any of the clients made.
func TestContextScreenChecksServersOnlyOnRequest(t *testing.T) {
	r := newContextRig(t, 120, 30)
	r.key("6")
	r.expect("Contexts  [3 rows]", "not checked")
	if len(r.dialed) != 0 {
		t.Fatalf("clients were made before c was pressed: %v", r.dialed)
	}
	r.key("c")
	r.expect("up", "down", "cannot reach https://down.example:8443")
	states := func() map[string]string {
		l, _ := r.m.top().(listScreen)
		got := map[string]string{}
		for _, row := range l.rows {
			// The cell is the state's word with its dot before it.
			got[row.cells[0]] = strings.TrimPrefix(strings.TrimPrefix(row.cells[3], dotOn+" "), dotOff+" ")
		}
		return got
	}
	if got := states(); got["second"] != "up" || got["down"] != "down" || got["first"] != "down" {
		t.Errorf("states after c = %v", got)
	}
	for _, cfg := range r.dialed {
		if cfg.Getenv(client.EnvKey) != "" {
			t.Errorf("the key variable was given to a client made for %s", cfg.Server)
		}
	}
	probes := 0
	for _, cfg := range r.dialed {
		if cfg.WithoutKey {
			probes++
		}
	}
	if probes != 3 {
		t.Errorf("health probes made without a key = %d, want 3 (one per context): %v", probes, r.dialed)
	}

	// A server that answers NOT_SERVING is shown so, and is asked nothing more.
	r.second.SetHealth(grpchealth.StatusNotServing)
	before := r.second.Requests()
	r.key("c")
	r.expect("not serving")
	if got := states()["second"]; got != "not serving" {
		t.Errorf("state of a server answering NOT_SERVING = %q", got)
	}
	if got := r.second.Requests(); got != before {
		t.Errorf("a server not serving was asked %d API calls", got-before)
	}
}

// TestContextScreenReloadDialsNothingUntilCIsPressedAgain guards the check's
// scope: c asks every server once; a reload after it (ctrl+r, or coming back
// from the switch form) shows the list again without dialing any server, and a
// second c asks again.
func TestContextScreenReloadDialsNothingUntilCIsPressedAgain(t *testing.T) {
	r := newContextRig(t, 120, 30)
	r.key("6")
	r.key("c")
	r.expect("up", "cannot reach https://down.example:8443")
	asked := len(r.dialed)
	if asked == 0 {
		t.Fatal("c dialed nothing")
	}
	r.key("ctrl+r")
	r.expect("not checked")
	r.key("enter")
	r.key("esc")
	r.expect("Contexts  [3 rows]", "not checked")
	if len(r.dialed) != asked {
		t.Fatalf("a reload dialed %d more clients", len(r.dialed)-asked)
	}
	r.key("c")
	r.expect("up")
	if len(r.dialed) <= asked {
		t.Fatal("a second c dialed nothing")
	}
}

// TestContextScreenMakesAContextTheDefault guards the default chosen from the
// program: "make default" (m) saves the context under the cursor as the file's current one, as
// "nopacs context use" does, the list marks it "the default" and the one in
// use keeps only "in use", and the program stays connected where it was, with
// no server dialed. Before any check, the line under the table says what
// "not checked" means and which key checks.
func TestContextScreenMakesAContextTheDefault(t *testing.T) {
	r := newContextRig(t, 160, 30)
	r.key("6")
	r.expect("Contexts  [3 rows]", "STATE not checked: no server has been asked yet")
	r.key("down", "down")
	r.key("m")
	r.expect("context second is now the default")
	notes := map[string]string{}
	l, _ := r.m.top().(listScreen)
	for _, row := range l.rows {
		notes[row.cells[0]] = row.cells[4]
	}
	if notes["second"] != "the default" || notes["first"] != "in use" {
		t.Errorf("notes after make default = %v; want second the default and first in use", notes)
	}
	loc, err := contexts.Locate(r.m.c.getenv)
	if err != nil {
		t.Fatal(err)
	}
	file, err := contexts.Load(loc)
	if err != nil {
		t.Fatal(err)
	}
	if file.Current != "second" {
		t.Errorf("the file's current context is %q, want second", file.Current)
	}
	if len(r.dialed) != 0 {
		t.Errorf("making a default dialed servers: %v", r.dialed)
	}
}
