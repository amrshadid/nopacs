// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// backupInstallation is the installation id of the tests' backups.
const backupInstallation = "inst-a"

// backupBench is one installation's scheduled backups under test: a real
// master database, a directory, and a clock the test moves. A server that
// starts again is a new schedule over the same bench (start).
type backupBench struct {
	*testing.T
	store master.Store
	keys  *secret.Keys
	// dir is backup.directory.
	dir string
	now time.Time
	seq int
}

// newBackupBench makes a bench with a backup every day at 02:00 UTC, its
// clock at 03:00.
func newBackupBench(t *testing.T) *backupBench {
	t.Helper()
	base := t.TempDir()
	b := &backupBench{T: t, store: openBenchMaster(t, base), keys: testkit.InstallationKeys(t), dir: filepath.Join(base, "backups"),
		now: time.Date(2026, 5, 10, 3, 0, 0, 0, time.UTC)}
	for name, value := range map[string]string{"backup.directory": b.dir, "backup.interval": "1d"} {
		b.set(name, value)
	}
	return b
}

// openBenchMaster opens the master database in base, made when it is not
// there.
func openBenchMaster(t *testing.T, base string) master.Store {
	t.Helper()
	m, err := driver.OpenMaster(context.Background(), driver.SQLiteScheme+filepath.Join(base, "master.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := m.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m
}

// id returns a new id.
func (b *backupBench) id() string {
	b.seq++
	return fmt.Sprintf("e%d-%d", os.Getpid(), b.seq)
}

// set sets an installation setting.
func (b *backupBench) set(name, value string) {
	b.Helper()
	e := master.AuditEntry{ID: b.id(), Time: b.now, Method: "test", LocalUser: "501", Outcome: master.OutcomeDone}
	if err := b.store.SetSetting(context.Background(), name, value, e, master.LocalOperator()); err != nil {
		b.Fatal(err)
	}
}

// start returns the schedule of a server that starts now.
func (b *backupBench) start() *backupSchedule {
	return &backupSchedule{master: b.store, values: settingvalue.Reader{Master: b.store}, log: slog.New(slog.DiscardHandler),
		now: func() time.Time { return b.now }, newID: b.id,
		usage: func(context.Context, string) (blob.Usage, error) {
			return blob.Usage{Known: true, Total: 1 << 40, Free: 1 << 40}, nil
		},
		maker: backup.Maker{Installation: backupInstallation, Keys: b.keys, Master: b.store.(snapshot.Database), Slot: &backup.Slot{},
			Tenants:     func(context.Context) ([]backup.Database, error) { return nil, nil },
			MaxDuration: func(context.Context) (time.Duration, error) { return time.Minute, nil },
			Now:         func() time.Time { return b.now }}}
}

// look makes s look once.
func (b *backupBench) look(s *backupSchedule) {
	b.Helper()
	if err := s.look(context.Background()); err != nil {
		b.Errorf("a look at %v: %v", b.now, err)
	}
}

// day makes s look at the same time days days later.
func (b *backupBench) day(s *backupSchedule, days int) {
	b.Helper()
	b.now = b.now.AddDate(0, 0, days)
	b.look(s)
}

// runs returns every run, the first begun first.
func (b *backupBench) runs() []master.BackupRun {
	b.Helper()
	runs, next, err := b.store.ListBackupRuns(context.Background(), master.BackupRunFilter{}, master.Page{Limit: 1000})
	if err != nil || next != "" {
		b.Fatal(err, next)
	}
	slices.Reverse(runs)
	return runs
}

// states returns the state of every run, the first begun first.
func (b *backupBench) states() string {
	b.Helper()
	var out []string
	for _, r := range b.runs() {
		out = append(out, string(r.State))
	}
	return strings.Join(out, " ")
}

// files returns the names in the backup directory, sorted.
func (b *backupBench) files() []string {
	b.Helper()
	entries, err := os.ReadDir(b.dir)
	if err != nil && !os.IsNotExist(err) {
		b.Fatal(err)
	}
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// wantStates and wantFiles fail unless the runs' states and the
// directory's names are those given.
func (b *backupBench) wantStates(what, want string) {
	b.Helper()
	if got := b.states(); got != want {
		b.Errorf("%s: the runs are %q, want %q", what, got, want)
	}
}

func (b *backupBench) wantFiles(what string, want ...string) {
	b.Helper()
	slices.Sort(want)
	if got := b.files(); !slices.Equal(got, want) {
		b.Errorf("%s: the directory holds %q, want %q", what, got, want)
	}
}

// entries returns the audit entries of method, the newest first.
func (b *backupBench) entries(method string) []master.AuditEntry {
	b.Helper()
	out, _, err := b.store.ListAudit(context.Background(), master.AuditFilter{Method: method}, master.Page{Limit: 1000})
	if err != nil {
		b.Fatal(err)
	}
	return out
}

// write writes a file in the backup directory.
func (b *backupBench) write(name, text string) {
	b.Helper()
	if err := os.WriteFile(filepath.Join(b.dir, name), []byte(text), 0o600); err != nil {
		b.Fatal(err)
	}
}

// damage changes one byte in the middle of the file name in dir.
func damage(t *testing.T, dir *os.Root, name string) {
	t.Helper()
	f, err := dir.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	one := make([]byte, 1)
	if _, err := f.ReadAt(one, info.Size()/2); err != nil {
		t.Fatal(err)
	}
	one[0] ^= 1
	if _, err := f.WriteAt(one, info.Size()/2); err != nil {
		t.Fatal(err)
	}
}

// unrecorded makes the backup due now by a server that is stopped between
// the backup's name and its record, and returns its run, left running.
func (b *backupBench) unrecorded() master.BackupRun {
	b.Helper()
	s := b.start()
	s.master = &failingEnd{Store: b.store}
	b.look(s)
	runs := b.runs()
	run := runs[len(runs)-1]
	if run.State != master.BackupRunning || !slices.Contains(b.files(), run.File) {
		b.Fatalf("a backup stopped before its record is %+v, beside %q", run, b.files())
	}
	return run
}

// read returns the bytes of a file in the backup directory.
func (b *backupBench) read(name string) string {
	b.Helper()
	raw, err := os.ReadFile(filepath.Join(b.dir, name))
	if err != nil {
		b.Fatal(err)
	}
	return string(raw)
}

// failWith makes every tenant list of s fail with err, or none for nil.
func failWith(s *backupSchedule, err error) {
	s.maker.Tenants = func(context.Context) ([]backup.Database, error) { return nil, err }
}
