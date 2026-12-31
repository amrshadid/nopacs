// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/snapshot"
)

// writeBackup writes a whole backup by m to the file name in dir.
func writeBackup(t *testing.T, m backup.Maker, dir *os.Root, name string) {
	t.Helper()
	session, err := m.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer session.End()
	if _, err := writePartial(dir, name, func(w io.Writer) (backup.Summary, error) { return session.Write(session.Context(), w) }); err != nil {
		t.Fatal(err)
	}
}

// laterSchema is a master whose snapshots say they are of a schema version
// after every one this binary knows.
type laterSchema struct{ snapshot.Database }

func (l laterSchema) Snapshot(ctx context.Context, sink snapshot.Sink) (snapshot.Point, error) {
	p, err := l.Database.Snapshot(ctx, sink)
	p.Version = 9999
	return p, err
}

// TestProveBackup guards what a file read back must be beside undamaged: a
// backup of this installation, and one this binary restores; and that
// neither refusal is taken for damage, for which a file is removed.
func TestProveBackup(t *testing.T) {
	b := newBackupBench(t)
	dir := openTemp(t)
	mine := b.start().maker
	other, later := mine, mine
	other.Installation = "inst-b"
	later.Master = laterSchema{mine.Master}
	for name, c := range map[string]struct {
		by   backup.Maker
		want string
	}{"mine": {mine, ""}, "another": {other, "another installation"}, "later": {later, "schema version 9999"}} {
		writeBackup(t, c.by, dir, name)
		_, err := proveBackup(context.Background(), dir, name, backupInstallation, b.keys)
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) || secret.BackupDamaged(err) {
			t.Errorf("%s: %v (damaged %v), want it refused for %q and not as damaged", name, err, secret.BackupDamaged(err), c.want)
		}
	}
}

// openTemp opens a new directory.
func openTemp(t *testing.T) *os.Root {
	t.Helper()
	dir, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dir.Close() })
	return dir
}

// TestPlaceBackupReplacesNothing guards what lies under a backup's final
// name already: the backup is refused the name, and both files stay as they
// were; and a name that cannot be taken back after a failure is told.
func TestPlaceBackupReplacesNothing(t *testing.T) {
	dir := openTemp(t)
	for name, text := range map[string]string{"a.partial": "new", "a": "a person's", "full/in": "x"} {
		if name == "full/in" {
			if err := dir.Mkdir("full", 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := dir.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := placeBackup(dir, "a.partial", "a"); fault.KindOf(err) != fault.Conflict {
		t.Errorf("a name taken: %v", err)
	}
	for name, want := range map[string]string{"a": "a person's", "a.partial": "new"} {
		if got, err := dir.ReadFile(name); err != nil || string(got) != want {
			t.Errorf("%s holds %q, %v; want %q", name, got, err, want)
		}
	}
	cause := fault.New(fault.Unavailable, "the name was not synced")
	if err := withdrawBackup(dir, "a", cause); !errors.Is(err, cause) || fault.Message(err) != "the name was not synced" {
		t.Errorf("a name taken back: %v", err)
	}
	// A directory with a file in it is what Remove refuses everywhere.
	if err := withdrawBackup(dir, "full", cause); !errors.Is(err, cause) || !strings.Contains(fault.Message(err), "remove it by hand") {
		t.Errorf("a name that stays: %v", err)
	}
}

// TestSwappedBackupIsNotKept guards the comparison with what was written: a
// file that is a whole backup of this installation, but not the one just
// written, is not recorded as it.
func TestSwappedBackupIsNotKept(t *testing.T) {
	b := newBackupBench(t)
	s := b.start()
	s.written = func(dir *os.Root, partial string) {
		if err := dir.Remove(partial); err != nil {
			t.Fatal(err)
		}
		writeBackup(t, s.maker, dir, partial)
	}
	b.look(s)
	b.wantStates("another whole backup in its place", "failed")
	if r := b.runs(); len(r) != 1 || r[0].State != master.BackupFailed || !strings.Contains(r[0].Reason, "not what was written") {
		t.Errorf("the runs are %+v", r)
	}
	b.wantFiles("another whole backup in its place")
}
