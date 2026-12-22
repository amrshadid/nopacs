// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
)

// dialect is how the migration runner works on SQLite. BeginLocked begins on
// the write pool, whose transactions are BEGIN IMMEDIATE, so the lock is the
// database's write lock and holds across processes.
var dialect = sqlkit.Dialect{
	HasTable:      `SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = 'schema_migrations'`,
	CreateTable:   `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER NOT NULL PRIMARY KEY, name TEXT NOT NULL, checksum BLOB NOT NULL, applied INTEGER NOT NULL) STRICT`,
	SelectApplied: `SELECT version, name, checksum FROM schema_migrations ORDER BY version`,
	InsertApplied: `INSERT INTO schema_migrations (version, name, checksum, applied) VALUES (?, ?, ?, ?)`,
	BeginLocked: func(ctx context.Context, db *sql.DB) (*sql.Tx, error) {
		return db.BeginTx(ctx, nil)
	},
	Reported: reportedByDatabase,
}

// reportedByDatabase returns SQLite's own message for a statement it refused
// as wrong or as breaking a constraint, and "" for any other failure (a
// full disk, a lost lock), which is the system's and not the file's. A
// message of a general error that quotes anything (an unrecognized token, a
// value in a function's complaint) may quote a value of a row, and a row may
// be a patient's, so it is given as its result code alone; the messages of
// a constraint name the table and column and of a mismatch say no more.
func reportedByDatabase(err error, _ string) string {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return ""
	}
	switch se.Code() & 0xff {
	case sqlite3.SQLITE_ERROR:
		if strings.ContainsAny(se.Error(), "\"'") {
			return "SQLite error code " + strconv.Itoa(se.Code())
		}
		return se.Error()
	case sqlite3.SQLITE_CONSTRAINT, sqlite3.SQLITE_MISMATCH:
		return se.Error()
	}
	return ""
}
