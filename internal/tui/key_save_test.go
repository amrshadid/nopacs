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

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/contexts"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// renewedSecret is the secret the fake makes for the successor of a key.
//
// The fake numbers its keys from one and the caller's key was added by hand, so
// the first successor it makes has the caller's own id: only the secret's
// letters tell the two apart.
const renewedSecret = "nopacs_k00000000001_RRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRR"

// renewRig is the program run by a key that holds the installation admin
// role, through a context whose key file holds that key.
type renewRig struct {
	*rig
	dir     string
	keyFile string
}

// newRenewRig starts the program as the key k00000000001 through a context
// named prod whose key file holds testSecret (or other, when given), so the
// renewal can replace the file in use.
func newRenewRig(t *testing.T, w, h int, fileHolds string) *renewRig {
	t.Helper()
	fake := fakeserver.New()
	fake.Now = func() time.Time { return fixedNow }
	fake.Settings = testSettings()
	fake.RequireKey = testSecret
	fake.CallerKeyID = "k00000000001"
	fake.AddKey(&v1.Key{Id: "k00000000001", Holder: "lab app", CreateTime: timestamp(-24), ExpireTime: timestamp(24 * 30)})
	fake.AddGrant("k00000000001", &v1.Scope{Kind: &v1.Scope_Installation{Installation: &v1.Installation{}}}, v1.Role_ROLE_ADMIN)
	addr := fake.ServeTLS(t)
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, fake.CertPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dir, "prod.key")
	if err := os.WriteFile(keyFile, []byte(fileHolds+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgFile := filepath.Join(dir, "contexts.json")
	file := &contexts.File{Contexts: map[string]contexts.Context{"prod": {Server: addr, KeyFile: keyFile, CAFile: ca}}, Current: "prod"}
	if err := file.Save(contexts.Location{Path: cfgFile}); err != nil {
		t.Fatal(err)
	}
	cl, err := client.New(client.Config{Server: addr, CAFile: ca, Getenv: func(k string) string {
		if k == client.EnvKey {
			return testSecret
		}
		return ""
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cl.Close)
	m := newModel(context.Background(), Options{Client: cl, Where: addr, Now: func() time.Time { return fixedNow }, Location: zone, NoRefresh: true,
		Context: "prod", Getenv: func(k string) string {
			switch k {
			case contexts.EnvConfig:
				return cfgFile
			case "HOME":
				return dir
			}
			return ""
		}})
	r := &rig{t: t, fake: fake, m: m, w: w, h: h}
	r.send(tea.WindowSizeMsg{Width: w, Height: h})
	r.exec(m.Init())
	r.record()
	return &renewRig{rig: r, dir: dir, keyFile: keyFile}
}

// TestRenewMyKeyReplacesTheKeyFileInUseWhole guards the holder's renewal: the
// form says what happens and how to undo it, one RotateKey request names the
// key in use, the successor is written to the key file of the context in use
// through the command line's writer (private, replaced whole by a rename), no
// temporary is left, and the new key is never drawn.
func TestRenewMyKeyReplacesTheKeyFileInUseWhole(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRenewRig(t, w, h, testSecret)
		r.exec(openPlace(r.m.c, mustPlace(t, "keys/mine"), placeArgs{}))
		r.expectJoined("Renew my key", "the key the program is using, k00000000001", "To undo: revoke the successor")
		r.focus(lblRenewSave)
		r.submit()
		r.expectJoined("Renewed my key", "New key", "replaced whole")
		r.refuse(renewedSecret, "RRRRRRRR")
		req, _ := r.fake.LastRequest("/nopacs.v1.AccessService/RotateKey").(*v1.RotateKeyRequest)
		if req.GetId() != "k00000000001" || req.GetOverlap().AsDuration() != 24*time.Hour {
			t.Fatalf("the renewal was asked for as %v", req)
		}
		b, err := os.ReadFile(r.keyFile)
		if err != nil || strings.TrimSpace(string(b)) != renewedSecret {
			t.Fatalf("the key file holds %q (%v), want the successor", b, err)
		}
		if runtime.GOOS != "windows" {
			if st, _ := os.Stat(r.keyFile); st.Mode().Perm() != 0o600 {
				t.Errorf("the key file's mode is %v, want 0600", st.Mode().Perm())
			}
		}
		left, _ := filepath.Glob(filepath.Join(r.dir, ".prod.key.*"))
		if len(left) != 0 {
			t.Errorf("temporaries left beside the key file: %v", left)
		}
		for i, f := range r.frames {
			if strings.Contains(f, "RRRRRRRR") {
				t.Errorf("frame %d, of %s, shows the new key", i, r.tops[i])
			}
		}
	})
}

// mustPlace is the place with an id, or a failure.
func mustPlace(t *testing.T, id string) Place {
	t.Helper()
	p, ok := placeByID(id)
	if !ok {
		t.Fatalf("no place %s", id)
	}
	return p
}

// TestRenewMyKeyNeverReplacesAFileThatIsNotTheKeyInUse guards the check before
// the key is renewed: a context whose key file holds another key is refused
// before the server is asked, so the file is not replaced and the key in use
// is not rotated away from the program.
func TestRenewMyKeyNeverReplacesAFileThatIsNotTheKeyInUse(t *testing.T) {
	other := "nopacs_k00000000009_" + strings.Repeat("O", 45)
	r := newRenewRig(t, 120, 40, other)
	r.exec(openPlace(r.m.c, mustPlace(t, "keys/mine"), placeArgs{}))
	r.submit()
	r.expectJoined("does not hold the key this program uses", "choose a new file")
	if n := r.calls("RotateKey"); n != 0 {
		t.Fatalf("%d RotateKey calls for a file that is not the key in use", n)
	}
	b, _ := os.ReadFile(r.keyFile)
	if strings.TrimSpace(string(b)) != other {
		t.Fatalf("the key file was changed: %q", b)
	}
}

// TestRenewMyKeyToANewFileAndWhenItCannotBeSaved guards the other choice and
// the failure: a new file is written and an existing one refused before the
// server is asked; a successor that cannot be written is shown once, on the
// screen made for a key, since the server cannot show it again.
func TestRenewMyKeyToANewFileAndWhenItCannotBeSaved(t *testing.T) {
	r := newRenewRig(t, 120, 40, testSecret)
	r.exec(openPlace(r.m.c, mustPlace(t, "keys/mine"), placeArgs{}))
	r.pick(lblRenewSave, renewNewFile)
	r.put(lblRenewFile, r.keyFile)
	r.submit()
	r.expectJoined("exists; writing the key never replaces a file")
	if n := r.calls("RotateKey"); n != 0 {
		t.Fatalf("%d RotateKey calls for a file that exists", n)
	}
	// A folder that is not there: the file cannot be written after the key
	// was renewed, so the key is shown.
	r.replace(lblRenewFile, filepath.Join(r.dir, "missing", "new.key"))
	r.submit()
	r.expect("New key", renewedSecret, "This is the only time the key is shown")

	r2 := newRenewRig(t, 120, 40, testSecret)
	r2.exec(openPlace(r2.m.c, mustPlace(t, "keys/mine"), placeArgs{}))
	r2.pick(lblRenewSave, renewNewFile)
	newFile := filepath.Join(r2.dir, "new.key")
	r2.put(lblRenewFile, newFile)
	r2.submit()
	r2.expectJoined("Renewed my key", "new.key")
	b, err := os.ReadFile(newFile)
	if err != nil || strings.TrimSpace(string(b)) != renewedSecret {
		t.Fatalf("the new file holds %q (%v)", b, err)
	}
	old, _ := os.ReadFile(r2.keyFile)
	if strings.TrimSpace(string(old)) != testSecret {
		t.Fatalf("the key file in use was changed by a renewal to a new file: %q", old)
	}
}

// TestRenewMyKeyIsNotForTheLocalOperator guards the local operator, who sends
// no key: the place says so instead of offering a form that could not work,
// and the bar does not offer it.
func TestRenewMyKeyIsNotForTheLocalOperator(t *testing.T) {
	r := newRig(t, 120, 40, nil)
	r.exec(openPlace(r.m.c, mustPlace(t, "keys/mine"), placeArgs{}))
	r.expectJoined("The program is not using a key")
	if need := mustPlace(t, "keys/mine").need; need.allows(r.m.c.acc, "") {
		t.Error("the place is offered to the local operator")
	}
}

// TestNewKeyCanBeSavedToAFile guards the save of the screen that shows a new
// key once: tab opens a form for a new file, the key is written there through
// the command line's private writer, the screen then says where it is saved
// and leaving no longer says it will be lost, a file that exists is refused,
// and the form never draws the key.
func TestNewKeyCanBeSavedToAFile(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) { addTenants(f, 1) })
	r.key("1", "enter", "g", "m")
	r.put(lblKeyHolder, "ci runner")
	r.submit()
	r.key("enter")
	r.expect(testSecret, "Press tab to save it to a file")
	file := filepath.Join(t.TempDir(), "ci.key")
	r.key("tab")
	r.expectJoined("Save the key to a file", "never replaced", "nopacs key create --out FILE")
	r.refuse(testSecret)
	r.put(lblSecretFile, file)
	r.key("enter")
	r.expect(testSecret, "Saved in "+file)
	b, err := os.ReadFile(file)
	if err != nil || strings.TrimSpace(string(b)) != testSecret {
		t.Fatalf("the file holds %q (%v)", b, err)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(file); st.Mode().Perm() != 0o600 {
			t.Errorf("mode %v, want 0600", st.Mode().Perm())
		}
	}
	// A second save to the same name is refused and the file is not touched.
	r.key("tab")
	r.put(lblSecretFile, file)
	r.key("enter")
	r.expectJoined("exists; writing the key never replaces a file")
	r.key("esc")
	r.key("enter")
	r.expectJoined("Leave?", "is saved in")
	r.refuse("will be gone for good")
	r.key("y")
	if stateHolds(r.m, testSecret) {
		t.Error("the program's state still holds the secret after its screen was left")
	}
}
