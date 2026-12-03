package tui

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// backupData is the stand-in for an encrypted backup the fake streams.
var backupData = bytes.Repeat([]byte("B"), 3000)

// TestBackupIsWrittenPrivatelyAndSaysItsSize guards the backup from Home: b
// opens the form, the file is written where named with mode 0600 and the
// bytes the server sent, and the screen says the path, the size and the
// SHA-256.
func TestBackupIsWrittenPrivatelyAndSaysItsSize(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) { f.SetBackup(backupData, false, 0, nil) })
	out := filepath.Join(t.TempDir(), "n.backup")
	r.key("b")
	r.expect("Back up the installation", "$ nopacs backup create --out FILE")
	r.put(lblBackupFile, out)
	r.expect("$ nopacs backup create --out /")
	r.submit()
	r.expect("Backed up the installation", out, "2.9 KiB", "readable by you alone")
	got, err := os.ReadFile(out)
	if err != nil || !bytes.Equal(got, backupData) {
		t.Fatalf("the file holds %d bytes, err %v", len(got), err)
	}
	if fi, _ := os.Stat(out); fi.Mode().Perm() != 0o600 {
		t.Errorf("the backup's mode is %v, want 0600", fi.Mode().Perm())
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
	r.key("b")
	r.put(lblBackupFile, out)
	r.submit()
	if got, _ := os.ReadFile(out); string(got) != "earlier" {
		t.Errorf("the earlier file now holds %q", got)
	}
	if n := r.calls("CreateBackup"); n != 0 {
		t.Errorf("%d CreateBackup calls for a name that is taken", n)
	}
	r.expect("Back up the installation")
	r.refuse("Backed up the installation")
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
			r.key("b")
			r.put(lblBackupFile, out)
			r.submit()
			r.refuse("Backed up the installation")
			if left, _ := os.ReadDir(dir); len(left) != 0 {
				t.Errorf("%d files are left in the directory", len(left))
			}
		})
	}
}

// TestBackupIsOfferedToAnInstallationAdminOnly guards b on Home: a tenant's
// admin and a masked key are not offered it, and b does nothing for them.
func TestBackupIsOfferedToAnInstallationAdminOnly(t *testing.T) {
	cases := map[string]*rig{
		"tenant admin": newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, addPeers),
		"masked":       newKeyRig(t, 120, 40, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(nil)),
	}
	for name, r := range cases {
		r.key("b")
		if strings.Contains(r.screen(), "Back up the installation") {
			t.Errorf("%s: b opened the backup", name)
		}
		if strings.Contains(r.screen(), "b back up") {
			t.Errorf("%s: the key is drawn", name)
		}
	}
}
