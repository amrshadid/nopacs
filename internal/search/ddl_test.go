// SPDX-License-Identifier: Apache-2.0

package search

import (
	"database/sql"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	_ "github.com/jackc/pgx/v5/stdlib" //nolint:depguard // the check runs the migration's SQL on Postgres itself
	_ "modernc.org/sqlite"             //nolint:depguard // the check runs the migration's SQL on SQLite itself
)

// capValues are the values the migration's cut is checked on, each in the
// column it is written to: past the bound in ASCII, in two-byte characters
// that end at it, in two-byte characters one byte off it, in three-byte
// characters cut inside one, in four-byte characters cut three bytes into
// one, one exactly at the bound, a short one and an absent one.
func capValues() map[string]*string {
	text := func(s string) *string { return &s }
	return map[string]*string{
		"series_description":        text(strings.Repeat("a", 1000)),
		"series_description_folded": text(strings.Repeat("é", 700)),
		"protocol_name":             text("a" + strings.Repeat("é", 400)),
		"protocol_name_folded":      text("ab" + strings.Repeat("山", 300)),
		"study_description":         text("a" + strings.Repeat("𝄞", 100)),
		"study_description_folded":  text(strings.Repeat("b", MaxText)),
		"station_name":              text("MR1"),
		"station_name_folded":       nil,
	}
}

// checkCapTexts writes capValues into a table made as the series' row table
// is, runs the migration's cut of over-long texts, and checks each column
// holds what Cap gives: at most MaxText bytes, valid UTF-8, the value's
// start, the short and absent values untouched.
func checkCapTexts(t *testing.T, db *sql.DB, d Dialect, key string) {
	t.Helper()
	if _, err := db.Exec("CREATE TABLE " + SeriesTable + " (series_id " + key + " PRIMARY KEY, " + strings.Join(columnDefs(d), ", ") + ")"); err != nil {
		t.Fatal(err)
	}
	vals := capValues()
	var cols, marks []string
	args := []any{int64(1), "1.2.3"}
	for c, v := range vals {
		cols = append(cols, c)
		args = append(args, v)
		marks = append(marks, "$"+strconv.Itoa(len(args)))
	}
	insert := "INSERT INTO " + SeriesTable + " (series_id, source_uid, " + strings.Join(cols, ", ") + ") VALUES ($1, $2, " + strings.Join(marks, ", ") + ")" // #nosec G202 -- the test's names and placeholders.
	if _, err := db.Exec(insert, args...); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(capTexts(d, SeriesTable)); err != nil {
		t.Fatalf("the migration's cut: %v", err)
	}
	for c, v := range vals {
		var got sql.NullString
		if err := db.QueryRow("SELECT " + c + " FROM " + SeriesTable).Scan(&got); err != nil {
			t.Fatal(err)
		}
		switch {
		case v == nil:
			if got.Valid {
				t.Errorf("%s: %q after the cut, want it absent", c, got.String)
			}
		case !got.Valid || got.String != Cap(*v) || !utf8.ValidString(got.String) || len(got.String) > MaxText:
			t.Errorf("%s: %d bytes after the cut (valid UTF-8 %v), want Cap's %d of %d", c, len(got.String), utf8.ValidString(got.String), len(Cap(*v)), len(*v))
		}
	}
}

// TestSQLiteCapTexts guards the migration's cut of over-long texts on
// SQLite itself (modernc): each column ends as Cap ends it.
func TestSQLiteCapTexts(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	checkCapTexts(t, db, SQLite, "INTEGER")
}

// TestPostgresCapTexts is the same check against Postgres, in a schema of
// its own dropped after, when NOPACS_TEST_POSTGRES names a server.
func TestPostgresCapTexts(t *testing.T) {
	dsn := os.Getenv("NOPACS_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("NOPACS_TEST_POSTGRES is not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	name := "cap_test_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if _, err := db.Exec(`CREATE SCHEMA ` + name); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = db.Exec(`DROP SCHEMA ` + name + ` CASCADE`) }()
	if _, err := db.Exec(`SET search_path TO ` + name); err != nil {
		t.Fatal(err)
	}
	checkCapTexts(t, db, Postgres, "bigint")
}

// TestCap guards the cut a search column keeps: a value of at most MaxText
// bytes is kept whole, and a longer one (1000 and 5000 bytes, and values cut
// inside a two-, three- and four-byte character) is cut to at most MaxText
// bytes, at most three bytes less, at a character's start, so the value
// kept is valid UTF-8 and the start of the value.
func TestCap(t *testing.T) {
	for _, v := range []string{"", "MR", strings.Repeat("x", MaxText)} {
		if Cap(v) != v {
			t.Errorf("Cap of %d bytes cuts it to %d", len(v), len(Cap(v)))
		}
	}
	for v, want := range map[string]int{
		strings.Repeat("a", 1000):       MaxText,
		strings.Repeat("a", 5000):       MaxText,
		"a" + strings.Repeat("é", 400):  MaxText - 1,
		"ab" + strings.Repeat("山", 300): MaxText - 2,
		"a" + strings.Repeat("𝄞", 100):  MaxText - 3,
	} {
		got := Cap(v)
		if len(got) != want || !utf8.ValidString(got) || !strings.HasPrefix(v, got) {
			t.Errorf("Cap of %d bytes keeps %d (valid UTF-8 %v), want the first %d", len(v), len(got), utf8.ValidString(got), want)
		}
	}
}
