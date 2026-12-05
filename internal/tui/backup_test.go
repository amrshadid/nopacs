// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// backupData is the stand-in for an encrypted backup the fake streams.
var backupData = bytes.Repeat([]byte("B"), 3000)

// TestBackupIsWrittenPrivatelyAndSaysItsSize guards the backup from Home: the
// item opens the form, the file is written where named with mode 0600 and the
// bytes the server sent, and the screen says the path, the size and the
// SHA-256.
func TestBackupIsWrittenPrivatelyAndSaysItsSize(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) { f.SetBackup(backupData, false, 0, nil) })
	out := filepath.Join(t.TempDir(), "n.backup")
	r.openHome("Back up the installation")
	r.expect("Back up the installation", "$ nopacs backup create --out FILE")
	r.put(lblBackupFile, out)
	// The command names the path typed, quoted where a shell needs it (a
	// Windows path's backslashes); its start is enough, since a long path is
	// cut at the screen's edge. Whether the command breaks before the path
	// depends on the path's length, so the breaks are joined first.
	joined := strings.ReplaceAll(strings.Join(strings.Fields(r.screen()), " "), " \\ ", " ")
	if want := "$ nopacs backup create --out " + shellArg(out)[:8]; !strings.Contains(joined, want) {
		t.Errorf("the screen does not show %q:\n%s", want, r.screen())
	}
	r.submit()
	r.expect("Backed up the installation", out, "2.9 KiB", "readable by you alone")
	got, err := os.ReadFile(out)
	if err != nil || !bytes.Equal(got, backupData) {
		t.Fatalf("the file holds %d bytes, err %v", len(got), err)
	}
	if err := testkit.CheckPrivateFile(out); err != nil {
		t.Errorf("the backup is not readable by its owner alone: %v", err)
	}
}

// TestBackupNeverReplacesAFile guards a name that is taken: the form refuses
// it before any call and the file keeps what it held.
func TestBackupNeverReplacesAFile(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) { f.SetBackup(backupData, false, 0, nil) })
	out := filepath.Join(t.TempDir(), "old.backup")
	if err := os.WriteFile(out, []byte("earlier"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.openHome("Back up the installation")
	r.put(lblBackupFile, out)
	r.submit()
	if got, _ := os.ReadFile(out); string(got) != "earlier" {
		t.Errorf("the earlier file now holds %q", got)
	}
	if n := r.calls("CreateBackup"); n != 0 {
		t.Errorf("%d CreateBackup calls for a name that is taken", n)
	}
	r.expect("Back up the installation", "for example", "old-2.backup")
	r.refuse("Backed up the installation")
	// The name it offers is free; a taken one is passed over.
	if err := os.WriteFile(filepath.Join(filepath.Dir(out), "old-2.backup"), []byte("also"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := freeBackupName(out); got != filepath.Join(filepath.Dir(out), "old-3.backup") {
		t.Errorf("freeBackupName = %q, want old-3.backup beside the file", got)
	}
}

// TestBackupCutShortLeavesNoFile guards a stream that ends without its
// summary, or whose summary does not describe the bytes: nothing is kept
// under the name.
func TestBackupCutShortLeavesNoFile(t *testing.T) {
	for name, set := range map[string]func(*fakeserver.Server){
		"no summary":    func(f *fakeserver.Server) { f.SetBackup(backupData, true, 0, nil) },
		"wrong size":    func(f *fakeserver.Server) { f.SetBackup(backupData, false, 7, nil) },
		"wrong sha-256": func(f *fakeserver.Server) { f.SetBackup(backupData, false, 0, bytes.Repeat([]byte{1}, 32)) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, 120, 40, set)
			dir := t.TempDir()
			out := filepath.Join(dir, "n.backup")
			r.openHome("Back up the installation")
			r.put(lblBackupFile, out)
			r.submit()
			r.refuse("Backed up the installation")
			if left, _ := os.ReadDir(dir); len(left) != 0 {
				t.Errorf("%d files are left in the directory", len(left))
			}
		})
	}
}

// TestBackupIsOfferedToAnInstallationAdminOnly guards the backup item of Home:
// a tenant's admin and a masked key are not offered it, the letter b that
// once opened it does nothing, and an installation admin sees it named in
// full, not as a key.
func TestBackupIsOfferedToAnInstallationAdminOnly(t *testing.T) {
	cases := map[string]*rig{
		"tenant admin": newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, addPeers),
		"masked":       newKeyRig(t, 120, 40, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(nil)),
	}
	for name, r := range cases {
		r.send(keyMsg("b"))
		if strings.Contains(r.screen(), "Back up the installation") {
			t.Errorf("%s: the backup is offered or opened:\n%s", name, r.screen())
		}
	}
	r := newRig(t, 120, 40, nil)
	r.expect("Back up the installation")
	r.send(keyMsg("b"))
	if _, ok := r.m.top().(menuScreen); !ok {
		t.Errorf("b on Home opened %T, want nothing", r.m.top())
	}
	if last := r.lines()[len(r.lines())-1]; strings.Contains(last, "back up") {
		t.Errorf("the hint line names a key for the backup: %q", last)
	}
}
