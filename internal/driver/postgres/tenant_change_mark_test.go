// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/master/mastertest"
)

// holdWrites makes every write of t stop after it recorded its change and
// before its COMMIT, until release is closed; marked is closed when the
// first one gets there.
func holdWrites(t *Tenant) (marked, release chan struct{}) {
	marked, release = make(chan struct{}), make(chan struct{})
	t.failWrites(func(int) error {
		select {
		case <-marked:
		default:
			close(marked)
		}
		<-release
		return nil
	})
	return marked, release
}

// writeSetting writes one setting through the store, as an audited write.
func writeSetting(ctx context.Context, s *Tenant, name string) error {
	a := master.AuditEntry{ID: "set-" + name, Time: mastertest.T0, Method: "Set", Outcome: master.OutcomeDone}
	return s.SetSetting(ctx, name, "v", a, nil)
}

// writeRow writes one setting row through base.write alone, with no event
// or audit entry, whose own locks would make two writers wait on each other
// before either records its change.
func writeRow(ctx context.Context, s *Tenant, name string) error {
	return s.write(ctx, "a test row cannot be written", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO settings (name, value) VALUES ($1, 'v')`, name)
		return err
	})
}

// snapshotMark reads the change mark and whether the setting name is there
// in tx, as a copy of the database reads both from its one snapshot.
func snapshotMark(tb testing.TB, tx pgx.Tx, name string) (mark int64, held bool) {
	tb.Helper()
	ctx := context.Background()
	if err := tx.QueryRow(ctx, readChangeMark).Scan(&mark); err != nil {
		tb.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM settings WHERE name = $1)`, name).Scan(&held); err != nil {
		tb.Fatal(err)
	}
	return mark, held
}

// TestChangeMarkFollowsTheSnapshot guards the restore check on Postgres: a
// copy of the database (pg_dump, a recovery, a REPEATABLE READ read) must
// read the change mark of exactly the rows it holds. A copy taken while a
// marked write has not committed reads the mark from before it, and that
// write committing later does not raise the copy's mark; otherwise a copy
// lacking the write would read the database's mark and a restore would take
// it.
func TestChangeMarkFollowsTheSnapshot(t *testing.T) {
	ctx := context.Background()
	address := newSchema(t)
	s := openTenantAt(t, address, "t1")
	if err := writeSetting(ctx, s, "first"); err != nil {
		t.Fatal(err)
	}
	before, err := s.ChangeMark(ctx)
	if err != nil {
		t.Fatal(err)
	}

	marked, release := holdWrites(s)
	done := make(chan error, 1)
	go func() { done <- writeSetting(ctx, s, "late") }()
	<-marked

	copyTx, err := admin(t, address).BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	defer func() { _ = copyTx.Rollback(ctx) }()
	mark, held := snapshotMark(t, copyTx, "late")
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if held || mark != before {
		t.Fatalf("a copy taken before the write committed: holds it %v, mark %d; want false, %d", held, mark, before)
	}
	if mark, held := snapshotMark(t, copyTx, "late"); held || mark != before {
		t.Fatalf("the copy after the write committed: holds it %v, mark %d; want false, %d", held, mark, before)
	}
	after, err := s.ChangeMark(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after != before+1 {
		t.Fatalf("the database's mark after the write is %d, want %d", after, before+1)
	}
	t.Logf("copy: mark %d without the write; database: mark %d with it", mark, after)
}

// TestChangeMarkFoldKeepsCount guards the fold of change_log into
// change_mark: a fold run while an earlier write has not committed leaves
// that write's row to be counted once, so each committed write still raises
// the mark by exactly one and the mark never falls.
func TestChangeMarkFoldKeepsCount(t *testing.T) {
	ctx := context.Background()
	address := newSchema(t)
	held, folder := openTenantAt(t, address, "t1"), openTenantAt(t, address, "t1")
	for i := range 3 {
		if err := writeSetting(ctx, folder, fmt.Sprintf("setup%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	before, err := folder.ChangeMark(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The next row is the one before a fold, the one after it folds.
	mustExec(t, admin(t, address), fmt.Sprintf(`ALTER TABLE change_log ALTER COLUMN id RESTART WITH %d`, foldEvery-1))

	marked, release := holdWrites(held)
	done := make(chan error, 1)
	go func() { done <- writeRow(ctx, held, "held") }()
	<-marked
	if err := writeRow(ctx, folder, "folds"); err != nil {
		close(release)
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	conn := admin(t, address)
	var folded, rows int64
	if err := conn.QueryRow(ctx, `SELECT n, (SELECT count(*) FROM change_log) FROM change_mark`).Scan(&folded, &rows); err != nil {
		t.Fatal(err)
	}
	if folded != before || rows != 2 {
		t.Fatalf("after the fold change_mark.n is %d and change_log holds %d rows, want %d and 2 (the held write's and the folder's)", folded, rows, before)
	}
	after, err := folder.ChangeMark(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after != before+2 {
		t.Fatalf("the mark after two writes and a fold is %d, want %d", after, before+2)
	}
	for i := range 3 {
		if err := writeSetting(ctx, folder, fmt.Sprintf("more%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if m, err := folder.ChangeMark(ctx); err != nil || m != before+5 {
		t.Fatalf("the mark after three more writes is %d (%v), want %d", m, err, before+5)
	}
}
