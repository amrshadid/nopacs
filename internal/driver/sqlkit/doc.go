// SPDX-License-Identifier: Apache-2.0

// Package sqlkit holds what the SQL database drivers share: the migration
// runner, the opaque cursors their lists are paged by, the encodings of the
// values both keep alike (a checksum column, a JSON column, a receiver's
// configuration, the details a store adds to an audit entry), so a value
// written by one driver reads the same in the other; the catalog's reads;
// and the senders and jobs of a tenant (Sending), one implementation run in
// each driver's transactions.
//
// # Migrations
//
// A driver embeds its schema as forward-only SQL files named
// 0001_<what>.sql, 0002_<what>.sql and so on, numbered from 1 with no gap.
// Migrate applies the ones a database lacks, in order, each in its own
// transaction begun under a lock that holds across processes (the driver's
// Dialect says how its database takes that lock), and records each applied
// file with its SHA-256. Before it applies anything it refuses a database
// whose recorded checksum for a file no longer matches the file, or that
// records a version this binary has no file for: either means the schema is
// not what this binary's queries were written against, and going on would
// corrupt data or fail later in a place harder to understand.
//
// The first file, 0001_baseline.sql, is the whole schema of its database
// (the master, or a tenant), each table written once. Until a first
// release a schema change edits it in place, so the SHA-256 recorded for it
// is the fingerprint of the schema a database was made from: one that
// differs, by name or checksum, is refused as made by an earlier
// development build (ErrEarlierBuild), with a message saying to make it
// again, before the checks of later files; it is never migrated across.
// From a first release on the baseline is fixed and later changes are files
// after it. Fingerprint combines the drivers' baselines of one database, for
// the files that carry its rows between installations.
//
// A file whose first line is exactly
//
//	-- nopacs:no-transaction
//
// runs outside a transaction, for a statement a database refuses inside one
// (Postgres's CREATE INDEX CONCURRENTLY). Such a file is recorded only after
// it has run, so it must be written to be run again safely. No migration
// shipped so far needs one.
//
// The runner assumes two things of a database: that DDL (CREATE TABLE,
// CREATE INDEX) runs inside a transaction and is undone with it, and that one
// Exec may carry several statements separated by semicolons. SQLite and
// Postgres both do. A driver for a database without them (MySQL commits DDL
// at once; some drivers take one statement per call) must bring its own way
// to apply a file, and must not use Migrate as it is.
//
// # Cursors
//
// EncodeCursor and DecodeCursor make the page tokens of every SQL driver's
// lists, so all of them refuse a token the same way. A cursor names its
// format version, its list, and a binding of the arguments the list was
// called with (a key id, a scope, or Binding of a whole filter), and ends
// with a check of its bytes; DecodeCursor refuses any mismatch as Invalid.
//
// # Lock order
//
// On a database with several writers (Postgres at read committed) the
// changes this package runs lock in one order, so no two wait for each
// other in a cycle; SQLite's one writer orders them already, and its lock
// clauses are empty. The order, as each driver's doc says it for its own
// statements: the tenant's configuration lock; a unit of work's row (the
// fence); a reception's; a sender's, a job's, then its series'; a storage's
// row; the catalog's patients, studies and series; instance rows; the
// running totals last.
//
// Retention's one row (retention_state) is the exception, and why it closes
// no cycle is this. A commit takes it shared after its storage's row and the
// catalog's rows, before the totals (CommitRetention). A change of rules or
// holds, and every step of a correction that stores a study's times, takes
// the configuration lock before it. A rebuild's activation takes the
// configuration lock, then its unit's and job's rows, then every storage's
// row for update in order of name, then retention's row for update, and only
// then any row of the catalog or its totals (lockBeforeCatalog). So by the
// time the activation asks for retention's row no other transaction holds
// it: each holder took first either the configuration lock, which the
// activation holds, or a storage's row shared, which the activation waited
// for; and a commit that begins after the activation took the storages
// waits at its storage, holding nothing the activation needs. (A change of
// rules reads a storage's row for key share only, which the activation's
// lock does not block.)
//
// # What this package must never do
//
// It must never import a database driver: a driver passes in its *sql.DB and
// its Dialect, so this package compiles into a binary with no SQL database at
// all. It may use the ports' types (package master, package tenant), never
// their rules: a rule of the domain lives in its port, where a database
// with no SQL would find it too. It never puts a database address in an
// error.
package sqlkit
