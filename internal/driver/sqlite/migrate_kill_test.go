// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/fault"
)

// halfSpilled is how much of the second file's work must be in the
// write-ahead log before the process is killed. The file writes more than
// SQLite's page cache holds, so SQLite puts part of its transaction on disk
// before the commit, and that part is there when the kill comes.
const halfSpilled = 2 << 20

// killMigrations are a first file and a second that makes a table, fills it
// with 6 MB, then counts to last before its last row, so a process can be
// killed inside its transaction with much of it on disk.
func killMigrations(t *testing.T, last int) []sqlkit.Migration {
	t.Helper()
	ms, err := sqlkit.Load(fstest.MapFS{
		"m/0001_log.sql": {Data: []byte("CREATE TABLE log (version INTEGER NOT NULL) STRICT;\nINSERT INTO log VALUES (1);\n")},
		"m/0002_half.sql": {Data: []byte("CREATE TABLE half (data BLOB NOT NULL) STRICT;\n" +
			"WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 3000) INSERT INTO half SELECT zeroblob(2000) FROM c;\n" +
			"WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < " + strconv.Itoa(last) + ") INSERT INTO log SELECT 2 FROM c WHERE x = " + strconv.Itoa(last) + ";\n")},
	}, "m")
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

// tableExists reports whether the database at path holds the table name.
func tableExists(t *testing.T, path, name string) bool {
	t.Helper()
	p, err := openPools(context.Background(), path, masterDB, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.close() }()
	var n int
	if err := p.read.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name = ?`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// killMigrateEnv names the database the child of TestKillDuringMigration
// migrates; it is set only in the child.
const killMigrateEnv = "NOPACS_MIGRATE_KILL"

// TestKillDuringMigration guards a migration against a crash: a process is
// killed (SIGKILL on Unix, TerminateProcess on Windows) inside a file's
// transaction, when megabytes of it are in the write-ahead log. Opened
// again, the database is as it was before that file, with none of its table
// or rows, and the next Migrate applies the file once and whole.
func TestKillDuringMigration(t *testing.T) {
	ctx := context.Background()
	if path := os.Getenv(killMigrateEnv); path != "" {
		// A count of many minutes: the file never ends before the kill,
		// however late a slow machine makes it. At 50,000 the file was once
		// committed whole first.
		_, err := migrateFile(ctx, path, killMigrations(t, 2_000_000_000))
		t.Fatalf("the migration ended before the kill: %v", err)
	}
	if testing.Short() {
		t.Skip("starts a process")
	}
	path := filepath.Join(t.TempDir(), "m.db")
	ms := killMigrations(t, 10)
	if _, err := migrateFile(ctx, path, ms[:1]); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	cmd := exec.Command(exe, "-test.run=^TestKillDuringMigration$", "-test.count=1") // #nosec G204 -- this test binary itself.
	cmd.Env = append(os.Environ(), killMigrateEnv+"="+path)
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var spilled int64
	for deadline := time.Now().Add(time.Minute); spilled < halfSpilled && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if fi, err := os.Stat(path + "-wal"); err == nil {
			spilled = fi.Size()
		}
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait() // The kill is the error it reports.
	if spilled < halfSpilled || strings.Contains(out.String(), "before the kill") {
		t.Fatalf("the process was not killed inside the file: %d bytes in the log, output %q", spilled, out.String())
	}

	if tableExists(t, path, "half") {
		t.Error("the killed file's table is there")
	}
	if got := fmt.Sprint(logRows(t, path)); got != "[1]" {
		t.Errorf("log = %s after the kill, want [1]", got)
	}
	v, err := migrateFile(ctx, path, ms)
	if err != nil || v != 2 {
		t.Fatalf("Migrate after the kill = %d, %v; want 2", v, err)
	}
	if got := fmt.Sprint(logRows(t, path)); got != "[1 2]" {
		t.Errorf("log = %s after the next Migrate, want [1 2]: the file applied once", got)
	}
	t.Logf("killed with %d bytes of the file in the write-ahead log", spilled)
}

// TestFailedMigrationLeavesNothing guards a file that fails after some of
// its statements: the error names the file, nothing of it stays, the version
// is the one before, and a binary that knows only the files before it opens
// the database still.
func TestFailedMigrationLeavesNothing(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	broken := testMigrations(t, "", "CREATE TABLE half (x INTEGER) STRICT;\nINSERT INTO not_there VALUES (1);\n")
	_, err := migrateFile(ctx, path, broken)
	if fault.KindOf(err) != fault.Internal || !strings.Contains(fault.Message(err), "0002_more.sql") {
		t.Fatalf("Migrate with a file that fails = %v, want Internal naming 0002_more.sql", err)
	}
	if tableExists(t, path, "half") {
		t.Error("the failed file's table is there")
	}
	if got := fmt.Sprint(logRows(t, path)); got != "[1]" {
		t.Errorf("log = %s after the failure, want [1]", got)
	}
	if v, err := migrateFile(ctx, path, broken[:1]); err != nil || v != 1 {
		t.Errorf("the binary of the version before = %d, %v; want 1: it opens the database", v, err)
	}
}
