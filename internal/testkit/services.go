// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// The variables that name the services a test may use, and the ones that
// make a missing service a failure rather than a skip. CI sets the REQUIRE
// variables where the service is always there, so a service that failed to
// start cannot make a test pass by not running. docs/develop/testing.md lists them.
const (
	// PostgresEnv is the address of a Postgres database tests may make
	// schemas in (postgres://user:password@host:port/db).
	PostgresEnv = "NOPACS_TEST_POSTGRES"
	// RequirePostgresEnv, set to anything, fails a test that needs
	// Postgres when PostgresEnv is not set.
	RequirePostgresEnv = "NOPACS_REQUIRE_POSTGRES"
	// S3Env is a scratch S3 server's address,
	// http://KEY:SECRET@host:port/bucket, with region=NAME and pathstyle=0
	// in the query when needed.
	S3Env = "NOPACS_TEST_S3"
	// RequireS3Env, set to anything, fails a test that needs S3 when S3Env
	// is not set.
	RequireS3Env = "NOPACS_REQUIRE_S3"
	// RequireDcmtkEnv, set to anything, fails a test that needs one of
	// dcmtk's programs when it is not found.
	RequireDcmtkEnv = "NOPACS_REQUIRE_DCMTK"
)

// NoDcmtk ends a test that needs dcmtk and did not find it: a skip saying
// why, or a failure when RequireDcmtkEnv is set, so a job that installs
// dcmtk cannot pass by running nothing when the install went wrong.
func NoDcmtk(tb testing.TB, why string) {
	tb.Helper()
	if os.Getenv(RequireDcmtkEnv) != "" {
		tb.Fatalf("%s, and %s is set", why, RequireDcmtkEnv)
	}
	tb.Skip(why)
}

// PartLeftOut reports a part of a test that was not run, a reading by an
// outside tool say, as a skipped subtest named outside. Logged only, it
// would pass unseen where no run ever gives the test its tool; the race
// tests fail on a skip that scripts/lib/nopacs_scripts/test_skips.json does
// not account for.
func PartLeftOut(t *testing.T, why string) {
	t.Helper()
	t.Run("outside", func(t *testing.T) { t.Skip(why) })
}

// PostgresExtensions is the statement that makes, in public, the
// extensions a tenant's tables use, before any test schema exists. pg_trgm
// belongs to the whole database, and a tenant's baseline creates it, when
// missing, in the first schema of its search path: tests that each made it
// would race to create it (a duplicate pg_extension row), and dropping the
// test schema that held it would take every other test's indexes with it.
// The lock is one every test process shares.
const PostgresExtensions = "DO $$ BEGIN PERFORM pg_advisory_xact_lock(7311592032); CREATE EXTENSION IF NOT EXISTS pg_trgm SCHEMA public; END $$"

// PostgresSchema makes a schema no other test uses in the database
// PostgresEnv names, dropped when tb ends, and returns an address whose
// search_path is that schema, with a pool of at most three connections. A
// tenant's schema belongs to one tenant, so each test that makes a tenant
// on Postgres needs one of its own; the small pool keeps tests running side
// by side under the server's connection limit (100 by default). It returns
// false when PostgresEnv is not set, and fails the test instead when
// RequirePostgresEnv is.
func PostgresSchema(tb testing.TB) (string, bool) {
	tb.Helper()
	base, ok := service(tb, PostgresEnv, RequirePostgresEnv)
	if !ok {
		return "", false
	}
	u, err := url.Parse(base)
	if err != nil {
		tb.Fatalf("%s is not a URL", PostgresEnv)
	}
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		tb.Fatal(err)
	}
	schema := "tk_" + hex.EncodeToString(b)
	exec(tb, u, PostgresExtensions)
	exec(tb, u, "CREATE SCHEMA "+schema)
	tb.Cleanup(func() { exec(tb, u, "DROP SCHEMA "+schema+" CASCADE") })
	q := u.Query()
	q.Set("search_path", schema)
	q.Set("pool_max_conns", "3")
	u.RawQuery = q.Encode()
	return u.String(), true
}

// PostgresScratch makes an empty schema no other test uses, on no
// connection's search path, in the database PostgresEnv names, dropped with
// what it holds when tb ends, and returns its name: the scratch schema a
// rebuild builds its shadow catalog in. It returns false when PostgresEnv
// is not set, and fails the test instead when RequirePostgresEnv is.
func PostgresScratch(tb testing.TB) (string, bool) {
	tb.Helper()
	base, ok := service(tb, PostgresEnv, RequirePostgresEnv)
	if !ok {
		return "", false
	}
	u, err := url.Parse(base)
	if err != nil {
		tb.Fatalf("%s is not a URL", PostgresEnv)
	}
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		tb.Fatal(err)
	}
	schema := "tkscratch_" + hex.EncodeToString(b)
	exec(tb, u, "CREATE SCHEMA "+schema)
	tb.Cleanup(func() { exec(tb, u, "DROP SCHEMA "+schema+" CASCADE") })
	return schema, true
}

// S3Address returns the scratch S3 server's address S3Env names. It returns
// false when S3Env is not set, and fails the test instead when RequireS3Env
// is.
func S3Address(tb testing.TB) (string, bool) {
	tb.Helper()
	return service(tb, S3Env, RequireS3Env)
}

// service reads the variable env, failing tb when it is empty and require
// is set.
func service(tb testing.TB, env, require string) (string, bool) {
	tb.Helper()
	if v := os.Getenv(env); v != "" {
		return v, true
	}
	if os.Getenv(require) != "" {
		tb.Fatalf("%s is not set, and %s is: the test must run here, not be skipped", env, require)
	}
	return "", false
}

// exec runs one statement on a connection of its own to the database at u,
// without the pool's parameters (pgx would send them to the server as
// settings, which refuses them). pgx's error names the host, user and
// database, never the password.
func exec(tb testing.TB, u *url.URL, statement string) {
	tb.Helper()
	c := *u
	q := c.Query()
	for k := range q {
		if strings.HasPrefix(k, "pool_") || k == "search_path" {
			q.Del(k)
		}
	}
	c.RawQuery = q.Encode()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, c.String())
	if err != nil {
		tb.Fatalf("cannot connect to the database %s names: %v", PostgresEnv, err)
	}
	defer func() { _ = conn.Close(context.Background()) }() // A failed close of a test's connection hides nothing.
	if _, err := conn.Exec(ctx, statement); err != nil {
		tb.Fatalf("%s: %v", statement, err)
	}
}

// PostgresExec runs statements, in order, on a connection of its own to the
// database at address (as PostgresSchema returned it), in its schema: for a
// test that must change what a driver made, such as bringing a schema back
// to the form an older version left. The pool's parameters are dropped, as
// exec drops them; the search path is kept.
func PostgresExec(tb testing.TB, address string, statements ...string) {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn := connectAt(ctx, tb, address)
	defer func() { _ = conn.Close(context.Background()) }() // A failed close of a test's connection hides nothing.
	for _, s := range statements {
		if _, err := conn.Exec(ctx, s); err != nil {
			tb.Fatalf("%s: %v", s, err)
		}
	}
}

// PostgresQueryRow runs query on a connection of its own to the database at
// address, as PostgresExec does, and scans its one row into dest: for a test
// that reads what a driver wrote where no port reads it.
func PostgresQueryRow(tb testing.TB, address, query string, dest ...any) {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn := connectAt(ctx, tb, address)
	defer func() { _ = conn.Close(context.Background()) }() // A failed close of a test's connection hides nothing.
	if err := conn.QueryRow(ctx, query).Scan(dest...); err != nil {
		tb.Fatalf("%s: %v", query, err)
	}
}

// PostgresPlans returns a function that answers the plan Postgres makes of a
// statement for any values of its parameters, in JSON (EXPLAIN), over one
// connection to the database at address, closed when tb ends. Scanning a
// whole table is made its last choice, since in a test's small tables it is
// the first whatever indexes there are. It answers nil for a statement that
// has no plan: a setting, a lock.
func PostgresPlans(tb testing.TB, address string) func(statement string) []byte {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	conn := connectAt(ctx, tb, address)
	tb.Cleanup(func() {
		_ = conn.Close(context.Background()) // A failed close of a test's connection hides nothing.
		cancel()
	})
	if _, err := conn.Exec(ctx, `SET enable_seqscan = off`); err != nil {
		tb.Fatal(err)
	}
	return func(statement string) []byte {
		tb.Helper()
		words := strings.Fields(statement) // A statement may be written over several lines.
		if len(words) == 0 {
			return nil
		}
		switch strings.ToUpper(words[0]) {
		case "SELECT", "WITH", "INSERT", "UPDATE", "DELETE":
		default:
			return nil
		}
		// By the simple protocol: only it sends a statement whose parameters
		// have no value, which a plan for any value needs none of.
		results, err := conn.PgConn().Exec(ctx, `EXPLAIN (GENERIC_PLAN, FORMAT JSON) `+statement).ReadAll()
		if err != nil || len(results) != 1 || len(results[0].Rows) != 1 {
			tb.Fatalf("no plan: %v\n%s", err, statement)
		}
		return results[0].Rows[0][0]
	}
}

// connectAt connects to the database at address, the pool's parameters
// dropped (pgx.Connect refuses them) and the search path kept.
func connectAt(ctx context.Context, tb testing.TB, address string) *pgx.Conn {
	tb.Helper()
	u, err := url.Parse(address)
	if err != nil {
		tb.Fatal("the address is not a URL")
	}
	q := u.Query()
	for k := range q {
		if strings.HasPrefix(k, "pool_") {
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()
	conn, err := pgx.Connect(ctx, u.String())
	if err != nil {
		tb.Fatalf("cannot connect to the database %s names: %v", PostgresEnv, err)
	}
	return conn
}

// PostgresTableRows reads every table of the schema the address's search
// path names with COPY TO STDOUT, the statement pg_dump --data-only reads
// each table with, and returns each table's rows in COPY's text format by
// table name: for a test that searches what a driver stored, whatever the
// ports show of it.
func PostgresTableRows(tb testing.TB, address string) map[string]string {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	conn := connectAt(ctx, tb, address)
	defer func() { _ = conn.Close(context.Background()) }() // A failed close of a test's connection hides nothing.
	rows, err := conn.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = current_schema() ORDER BY tablename`)
	if err != nil {
		tb.Fatal(err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		tb.Fatal(err)
	}
	out := make(map[string]string, len(tables))
	for _, t := range tables {
		var b strings.Builder
		if _, err := conn.PgConn().CopyTo(ctx, &b, "COPY "+pgx.Identifier{t}.Sanitize()+" TO STDOUT"); err != nil {
			tb.Fatalf("COPY %s: %v", t, err)
		}
		out[t] = b.String()
	}
	return out
}
