// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/contexts"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// connectRig is the program started with no server known: a model with no
// client, a file of contexts that is not there yet, and a dial seam that
// reaches a fake server where the address is the one the test names.
type connectRig struct {
	*rig
	dir      string
	config   string
	address  string
	dialed   []client.Config
	refusing bool
	socketIn string
}

// newConnectRig starts the program with no client. localDir, when set, is
// given as a place to look for a local socket; a file is made there so one is
// found.
func newConnectRig(t *testing.T, w, h int, withLocal bool) *connectRig {
	t.Helper()
	fake := fakeserver.New()
	fake.Now = func() time.Time { return fixedNow }
	addTenants(fake, 2)
	served := fake.ServeUnix(t)
	dir := t.TempDir()
	cr := &connectRig{dir: dir, config: filepath.Join(dir, "config", "contexts.json"), address: "https://nopacs.example:8443"}
	var local []string
	if withLocal {
		cr.socketIn = filepath.Join(dir, "data")
		if err := os.MkdirAll(filepath.Join(cr.socketIn, "run"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(client.SocketPath(cr.socketIn), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		local = []string{filepath.Join(dir, "absent"), cr.socketIn}
	}
	o := Options{
		Now: func() time.Time { return fixedNow }, Location: zone, NoRefresh: true, LocalDirs: local,
		Getenv: func(k string) string {
			switch k {
			case contexts.EnvConfig:
				return cr.config
			case "HOME":
				return dir
			case client.EnvKey:
				return testSecret
			}
			return ""
		},
		dial: func(cfg client.Config) (*client.Client, error) {
			cr.dialed = append(cr.dialed, cfg)
			switch {
			case cfg.DataDir != "":
				return client.New(client.Config{DataDir: served})
			case cr.refusing:
				// A server that is there and answers nothing: the call fails.
				// (a short path: a socket's is bounded by the system).
				nobody, err := os.MkdirTemp("", "nc")
				if err != nil {
					return nil, err
				}
				t.Cleanup(func() { _ = os.RemoveAll(nobody) })
				return client.New(client.Config{DataDir: nobody})
			case cfg.Server == cr.address:
				return client.New(client.Config{DataDir: served})
			}
			return nil, fault.New(fault.Unavailable, "cannot reach "+cfg.Server)
		},
	}
	m := newModel(context.Background(), o)
	cr.rig = &rig{t: t, fake: fake, m: m, w: w, h: h}
	cr.send(tea.WindowSizeMsg{Width: w, Height: h})
	cr.exec(m.Init())
	cr.record()
	return cr
}

// writeKeyFor makes a key file in the rig's folder and returns its path.
func (cr *connectRig) writeKeyFor(t *testing.T) string {
	t.Helper()
	p := filepath.Join(cr.dir, "key")
	if err := os.WriteFile(p, []byte(testSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// fillConnect fills the network form's fields by name.
func (cr *connectRig) fillConnect(address, keyFile, name string) {
	cr.replace(lblConnectAddress, address)
	cr.replace(lblConnectKeyFile, keyFile)
	cr.replace(lblConnectName, name)
}

// TestFirstRunOpensTheConnectScreenAndSavesTheContext guards the program's
// first run with no server known: it opens on a screen that explains what a
// context is and what is saved, asks the server who the key is before saving
// anything, saves the context the way "context add" does (the key file's
// absolute path, never the key), and opens home on that server as the key's
// holder. Nothing is dialed before the form is sent.
func TestFirstRunOpensTheConnectScreenAndSavesTheContext(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		cr := newConnectRig(t, w, h, false)
		cr.expect("Connect to a server", "not connected")
		if len(cr.dialed) != 0 {
			t.Fatalf("a server was dialed before the form was sent: %v", cr.dialed)
		}
		if w >= 120 {
			cr.expect("No server is known yet", "never the key")
		}
		key := cr.writeKeyFor(t)
		cr.fillConnect("https://nopacs.example:8443", key, "prod")
		cr.submit()
		cr.expect("Home", "t000", "context prod saved")
		cr.refuse(testSecret)
		if len(cr.dialed) != 1 || cr.dialed[0].Server != "https://nopacs.example:8443" || cr.dialed[0].KeyFile != key || cr.dialed[0].Getenv(client.EnvKey) != "" {
			t.Fatalf("the client was made with %+v, and the key variable must not reach it", cr.dialed)
		}
		file, err := contexts.Load(contexts.Location{Path: cr.config, Own: true})
		if err != nil {
			t.Fatal(err)
		}
		got, ok := file.Contexts["prod"]
		if !ok || file.Current != "prod" || got.Server != "https://nopacs.example:8443" || got.KeyFile != key {
			t.Fatalf("the file holds %+v, current %q", file, file.Current)
		}
		raw, err := os.ReadFile(cr.config)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), testSecret) {
			t.Fatalf("the contexts file holds the key: %s", raw)
		}
		if cr.m.c.client == nil || cr.m.c.current != "prod" {
			t.Fatalf("the program is not connected: client %v, context %q", cr.m.c.client, cr.m.c.current)
		}
	})
}

// TestFirstRunSavesNothingForAServerThatRefusesTheKey guards the check before
// the save: a server that does not answer, or does not take the key, leaves no
// context in the file, and a key pasted into a new file for the check is
// removed again, so a refused key stays nowhere. The form stays, with the
// reason, so the person can correct it.
func TestFirstRunSavesNothingForAServerThatRefusesTheKey(t *testing.T) {
	cr := newConnectRig(t, 120, 40, false)
	key := filepath.Join(cr.dir, "pasted.key")
	cr.refusing = true
	cr.pick(lblConnectKeyFrom, connectKeyPaste)
	cr.put(lblConnectKeyText, testSecret)
	cr.fillConnect("https://nopacs.example:8443", key, "prod")
	cr.submit()
	cr.expectJoined("Connect to a server", "nothing was saved: the key does not work with")
	cr.refuse(testSecret)
	if _, err := os.Stat(cr.config); err == nil {
		t.Fatal("a context was saved for a server that refused the key")
	}
	if _, err := os.Stat(key); err == nil {
		t.Fatal("the pasted key was left in a file after the server refused it")
	}
	if cr.m.c.client != nil {
		t.Fatal("the program connected to a server that refused the key")
	}
}

// TestFirstRunPastedKeyIsWrittenPrivately guards the one way a key reaches a
// file from the screen: pasted into a new file made with the command line's
// writer (readable by its owner alone, never over a file that is there), the
// field hidden as stars while it is typed, and the file named by the saved
// context.
func TestFirstRunPastedKeyIsWrittenPrivately(t *testing.T) {
	cr := newConnectRig(t, 120, 40, false)
	key := filepath.Join(cr.dir, "new.key")
	cr.pick(lblConnectKeyFrom, connectKeyPaste)
	cr.put(lblConnectKeyText, testSecret)
	cr.refusing = false
	cr.fillConnect("https://nopacs.example:8443", key, "prod")
	cr.focus(lblConnectKeyText)
	cr.expect("***")
	cr.refuse(testSecret)
	cr.submit()
	cr.expect("Home", "context prod saved")
	b, err := os.ReadFile(key)
	if err != nil || strings.TrimSpace(string(b)) != testSecret {
		t.Fatalf("the key file holds %q (%v)", b, err)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(key); st.Mode().Perm() != 0o600 {
			t.Fatalf("the key file's mode is %v, want 0600", st.Mode().Perm())
		}
	}

	// A file that is there is never written over, and nothing is dialed.
	cr2 := newConnectRig(t, 120, 40, false)
	cr2.pick(lblConnectKeyFrom, connectKeyPaste)
	cr2.put(lblConnectKeyText, testSecret)
	cr2.fillConnect("https://nopacs.example:8443", key, "prod")
	cr2.submit()
	cr2.expectJoined("exists; writing the key never replaces a file")
	if len(cr2.dialed) != 0 {
		t.Fatalf("a server was dialed for a key file that was refused: %v", cr2.dialed)
	}
}

// TestFirstRunOffersTheLocalSocketWhenOneIsFound guards the local choice: it is
// offered only when a socket is found where the server's default puts it, it
// connects with no key and saves no context, and says so.
func TestFirstRunOffersTheLocalSocketWhenOneIsFound(t *testing.T) {
	none := newConnectRig(t, 120, 40, false)
	if none.formOnTop().index(lblConnectHow) >= 0 {
		t.Fatal("the local socket was offered although none was found")
	}
	cr := newConnectRig(t, 120, 40, true)
	cr.expect("Connect to", "a server on the network")
	cr.pick(lblConnectHow, "this computer: the local socket in "+cr.socketIn)
	cr.submit()
	cr.expect("Home", "t000", "local socket, nothing saved")
	if len(cr.dialed) != 1 || cr.dialed[0].DataDir != cr.socketIn {
		t.Fatalf("dialed %+v, want the data directory %s", cr.dialed, cr.socketIn)
	}
	if _, err := os.Stat(cr.config); err == nil {
		t.Fatal("a context was saved for the local socket")
	}
}

// TestFirstRunRefusesWhatIsPlainlyWrong guards the checks made before any file
// is written or any server asked: a name that is not one, an address that is
// not a server's, a key file that is not there.
func TestFirstRunRefusesWhatIsPlainlyWrong(t *testing.T) {
	cr := newConnectRig(t, 120, 40, false)
	key := cr.writeKeyFor(t)
	cr.fillConnect("nopacs.example", key, "prod")
	cr.submit()
	cr.expect("Connect to a server", "not connected")
	cr.replace(lblConnectAddress, "https://nopacs.example:8443")
	cr.replace(lblConnectKeyFile, filepath.Join(cr.dir, "missing"))
	cr.submit()
	cr.expect("there is no key file at")
	cr.replace(lblConnectKeyFile, key)
	cr.replace(lblConnectName, "bad name")
	cr.submit()
	cr.expect("Connect to a server", "not connected")
	if len(cr.dialed) != 0 {
		t.Fatalf("a server was dialed for a form that was plainly wrong: %v", cr.dialed)
	}
}

// TestConnectScreenEscQuits guards the way out of the first screen: there is
// no screen under it, so esc ends the program.
func TestConnectScreenEscQuits(t *testing.T) {
	cr := newConnectRig(t, 120, 40, false)
	cr.key("esc")
	if !cr.quit {
		t.Fatal("esc on the first screen did not quit")
	}
}

// TestContextsScreenAddsAContextAfterTheServerAnswers guards the add of the
// contexts screen: the same form as the first run's without the local socket,
// the key checked with the server before the entry is written, the list read
// again with the new row, and the program left on the server it had.
func TestContextsScreenAddsAContextAfterTheServerAnswers(t *testing.T) {
	r := newContextRig(t, 120, 40)
	keyFile := filepath.Join(filepath.Dir(r.m.c.getenv(contexts.EnvConfig)), "key")
	if err := os.WriteFile(keyFile, []byte(testSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.key("6")
	r.expect("Contexts  [3 rows]")
	r.key("a")
	r.expect("Add a context", "Before anything is saved, the server is asked who the key is")
	r.refuse("Connect to", "this computer")
	r.replace(lblConnectAddress, "https://second.example:8443")
	r.replace(lblConnectKeyFile, keyFile)
	r.replace(lblConnectName, "third")
	r.submit()
	r.expect("Contexts  [4 rows]", "third", "context third saved")
	if r.m.c.current != "first" {
		t.Fatalf("adding a context switched the program to %q", r.m.c.current)
	}
	file := loadContexts(t, r)
	if got := file.Contexts["third"]; got.Server != "https://second.example:8443" || got.KeyFile != keyFile || file.Current != "first" {
		t.Fatalf("the file holds %+v, current %q", got, file.Current)
	}

	// A name that is taken is refused, with nothing dialed for it.
	before := len(r.dialed)
	r.key("a")
	r.replace(lblConnectAddress, "https://second.example:8443")
	r.replace(lblConnectKeyFile, keyFile)
	r.replace(lblConnectName, "third")
	r.submit()
	r.expectJoined("the context third exists", "use --replace")
	if len(r.dialed) != before {
		t.Fatalf("a server was dialed for a taken name: %v", r.dialed[before:])
	}
}

// TestContextsScreenRemovesOnlyTheEntryAfterTheNameIsTyped guards the remove
// of the contexts screen: it names what is removed and what stays (the key
// file), asks for the name, writes the file without that entry only when the
// name is typed, never touches the key file, and keeps the program on the
// server it has when the one in use is removed.
func TestContextsScreenRemovesOnlyTheEntryAfterTheNameIsTyped(t *testing.T) {
	r := newContextRig(t, 120, 40)
	path := r.m.c.getenv(contexts.EnvConfig)
	keyFile := filepath.Join(filepath.Dir(path), "key")
	if err := os.WriteFile(keyFile, []byte(testSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.key("6")
	// The rows are sorted by name: down, first, second. First is in use.
	r.key("down", "d")
	r.expectJoined("Remove context first", "the context in use now", "The key file it names is not touched", "To undo")
	r.put(lblTypeName, "fisrt")
	r.key("enter")
	r.expectJoined("not done: type first exactly")
	if file := loadContexts(t, r); len(file.Contexts) != 3 {
		t.Fatalf("a wrong name removed a context: %v", file.Contexts)
	}
	r.key("esc")
	r.key("up", "d")
	r.expect("Remove context down")
	r.refuse("the context in use now")
	r.put(lblTypeName, "down")
	r.key("enter")
	r.expect("Contexts  [2 rows]", "context down removed")
	file := loadContexts(t, r)
	if _, still := file.Contexts["down"]; still || len(file.Contexts) != 2 || file.Current != "first" {
		t.Fatalf("the file holds %+v, current %q", file.Contexts, file.Current)
	}
	if _, err := os.Stat(keyFile); err != nil {
		t.Fatalf("the key file was touched: %v", err)
	}

	// The context in use: the entry goes, the program stays connected.
	r.key("d")
	r.expect("Remove context first")
	r.put(lblTypeName, "first")
	r.key("enter")
	r.expect("Contexts  [1 row]", "context first removed")
	file = loadContexts(t, r)
	if file.Current != "" || r.m.c.client == nil || r.m.c.current != "first" {
		t.Fatalf("current %q, program client %v, context %q", file.Current, r.m.c.client, r.m.c.current)
	}
}

// loadContexts reads the file of contexts the rig's program uses.
func loadContexts(t *testing.T, r *contextRig) *contexts.File {
	t.Helper()
	loc, err := contexts.Locate(r.m.c.getenv)
	if err != nil {
		t.Fatal(err)
	}
	file, err := contexts.Load(loc)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

// TestContextsScreenBindsNoLetterToAnAction guards the rule that only the
// shared letters act: on the contexts screen a, d and nothing else, so that
// renew and check are reached by tab and the arrows; a letter outside the
// shared set pressed on the screen changes nothing and dials nothing.
func TestContextsScreenBindsNoLetterToAnAction(t *testing.T) {
	r := newContextRig(t, 120, 30)
	r.key("6")
	r.expect("Contexts  [3 rows]")
	l, _ := r.m.top().(listScreen)
	for _, a := range l.actions {
		if sharedLetters[a.key] {
			continue
		}
		before := r.m.top().(listScreen).id
		for _, k := range []string{a.key} {
			r.send(keyMsg(k))
		}
		if now, ok := r.m.top().(listScreen); !ok || now.id != before {
			t.Errorf("the letter %q opened something on the contexts screen", a.key)
		}
	}
	if len(r.dialed) != 0 {
		t.Errorf("a letter dialed %v", r.dialed)
	}
	if got := len(r.m.stack); got != 2 {
		t.Errorf("the stack holds %d screens after the letters, want the home and the contexts", got)
	}
	// The menu tab opens reaches them.
	r.send(keyMsg("tab"))
	r.expect("renew your own key", "check servers")
}
