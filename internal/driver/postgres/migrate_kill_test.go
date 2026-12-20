// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/fault"
)

// killMigrations are a first file and a second that makes a table and fills
// it, then sleeps before its last row, so a process can be killed inside its
// transaction.
func killMigrations(t *testing.T) []sqlkit.Migration {
	t.Helper()
	ms, err := sqlkit.Load(fstest.MapFS{
		"m/0001_log.sql": {Data: []byte("CREATE TABLE log (version integer NOT NULL);\nINSERT INTO log VALUES (1);\n")},
		"m/0002_half.sql": {Data: []byte("CREATE TABLE half (data text NOT NULL);\nINSERT INTO half SELECT x::text FROM generate_series(1, 1000) AS x;\n" +
			"INSERT INTO log SELECT 2 FROM (SELECT pg_sleep(1.5)) AS s;\n")},
	}, "m")
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

// tableExists reports whether the schema address names holds the table name.
func tableExists(t *testing.T, address, name string) bool {
	t.Helper()
	var found bool
	if err := admin(t, address).QueryRow(context.Background(), `SELECT to_regclass(current_schema() || '.' || $1) IS NOT NULL`, name).Scan(&found); err != nil {
		t.Fatal(err)
	}
	return found
}

// killMigrateEnv names the address the child of TestKillDuringMigration
// migrates; it is set only in the child.
const killMigrateEnv = "NOPACS_MIGRATE_KILL"

// TestKillDuringMigration guards a migration against a crash: a process is
// killed (SIGKILL on Unix, TerminateProcess on Windows) inside a file's
// transaction, after it made and filled a table. Nothing of that file stays,
// and the next Migrate, started at once, waits for the lock the dead
// process's session still holds until Postgres ends it, then applies the file
// once and whole.
func TestKillDuringMigration(t *testing.T) {
	ctx := context.Background()
	if address := os.Getenv(killMigrateEnv); address != "" {
		_, err := migrateAt(ctx, address, killMigrations(t), time.Time{})
		t.Fatalf("the migration ended before the kill: %v", err)
	}
	if testing.Short() {
		t.Skip("starts a process")
	}
	address := newSchema(t)
	ms := killMigrations(t)
	if _, err := migrateAt(ctx, address, ms[:1], time.Time{}); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	cmd := exec.Command(exe, "-test.run=^TestKillDuringMigration$", "-test.count=1") // #nosec G204 -- this test binary itself.
	// In the environment, not the arguments, which any user of the machine can read.
	cmd.Env = append(os.Environ(), killMigrateEnv+"="+address)
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// The sleep is the file's last statement, so a session of this schema
	// seen in it (its lock on log, taken by the statement) has done the rest.
	conn := admin(t, address)
	inside := false
	for deadline := time.Now().Add(30 * time.Second); !inside && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if err := conn.QueryRow(ctx, `SELECT count(*) > 0 FROM pg_locks l JOIN pg_stat_activity a USING (pid)
			WHERE l.relation = 'log'::regclass AND l.mode = 'RowExclusiveLock' AND a.wait_event = 'PgSleep'`).Scan(&inside); err != nil {
			t.Fatal(err)
		}
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait() // The kill is the error it reports.
	if !inside || strings.Contains(out.String(), "before the kill") {
		t.Fatalf("the process was not killed inside the file: %s", out.String())
	}

	if tableExists(t, address, "half") {
		t.Error("the killed file's table is there")
	}
	if got := fmt.Sprint(logRows(t, address)); got != "[1]" {
		t.Errorf("log = %s after the kill, want [1]", got)
	}
	began := time.Now()
	v, err := migrateAt(ctx, address, ms, time.Time{})
	if err != nil || v != 2 {
		t.Fatalf("Migrate after the kill = %d, %v; want 2", v, err)
	}
	if got := fmt.Sprint(logRows(t, address)); got != "[1 2]" {
		t.Errorf("log = %s after the next Migrate, want [1 2]: the file applied once", got)
	}
	t.Logf("the next Migrate took %v, the dead session's statement and its own", time.Since(began))
}

// TestFailedMigrationLeavesNothing guards a file that fails after some of
// its statements: the error names the file, nothing of it stays, the version
// is the one before, and a binary that knows only the files before it opens
// the database still.
func TestFailedMigrationLeavesNothing(t *testing.T) {
	ctx := context.Background()
	address := newSchema(t)
	broken := testMigrations(t, "", "CREATE TABLE half (x integer);\nINSERT INTO not_there VALUES (1);\n")
	_, err := migrateAt(ctx, address, broken, time.Time{})
	if fault.KindOf(err) != fault.Internal || !strings.Contains(fault.Message(err), "0002_more.sql") {
		t.Fatalf("Migrate with a file that fails = %v, want Internal naming 0002_more.sql", err)
	}
	if tableExists(t, address, "half") {
		t.Error("the failed file's table is there")
	}
	if got := fmt.Sprint(logRows(t, address)); got != "[1]" {
		t.Errorf("log = %s after the failure, want [1]", got)
	}
	if v, err := migrateAt(ctx, address, broken[:1], time.Time{}); err != nil || v != 1 {
		t.Errorf("the binary of the version before = %d, %v; want 1: it opens the database", v, err)
	}
}
