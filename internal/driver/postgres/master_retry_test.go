// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestMasterWriteRunsAgainAfterDeadlockOrSerialization guards the retry of
// the master's changes: a key created while its first attempt ends as a
// serialization failure (40001) or a deadlock (40P01) is created on the
// second, once, and one that fails every attempt is Unavailable after three,
// not Internal. A change that failed with a kind of its own is never run
// again.
func TestMasterWriteRunsAgainAfterDeadlockOrSerialization(t *testing.T) {
	ctx := context.Background()
	for i, code := range []string{sqlstateSerialization, sqlstateDeadlock} {
		t.Run(code, func(t *testing.T) {
			m := openUnmigrated(t)
			if err := m.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			attempts := 0
			m.failWrites(failOn(code, &attempts, func(a int) bool { return a == 1 }))
			id := []string{"kser", "kdead"}[i]
			k := master.Key{ID: id, Hash: make([]byte, master.KeyHashLength), Holder: "h", Created: lockT0, Expires: lockT0.Add(time.Hour)}
			audit := master.AuditEntry{ID: "retry-" + id, Time: lockT0, Method: "Test", Outcome: master.OutcomeDone}
			if err := m.CreateKey(ctx, k, audit, master.LocalOperator()); err != nil {
				t.Fatalf("CreateKey after one %s: %v; want it created on the second attempt", code, err)
			}
			if attempts != 2 {
				t.Errorf("the change ran %d times, want 2", attempts)
			}
			m.failWrites(nil)
			got, err := m.Key(ctx, id)
			if err != nil || got.ID != id {
				t.Errorf("Key = %+v, %v; want the key created once", got, err)
			}
		})
	}

	t.Run("gives up after three", func(t *testing.T) {
		m := openUnmigrated(t)
		if err := m.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		attempts := 0
		m.failWrites(failOn(sqlstateDeadlock, &attempts, func(int) bool { return true }))
		k := master.Key{ID: "kgiveup", Hash: make([]byte, master.KeyHashLength), Holder: "h", Created: lockT0, Expires: lockT0.Add(time.Hour)}
		err := m.CreateKey(ctx, k, master.AuditEntry{ID: "retry-g", Time: lockT0, Method: "Test", Outcome: master.OutcomeDone}, master.LocalOperator())
		if attempts != 3 || fault.KindOf(err) != fault.Unavailable {
			t.Errorf("after %d attempts the error is %v; want 3 attempts and Unavailable", attempts, err)
		}
	})

	t.Run("a decided answer is not run again", func(t *testing.T) {
		m := openUnmigrated(t)
		if err := m.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		attempts := 0
		m.failWrites(func(a int) error {
			attempts = a
			return fault.New(fault.Conflict, "decided")
		})
		k := master.Key{ID: "kdecided", Hash: make([]byte, master.KeyHashLength), Holder: "h", Created: lockT0, Expires: lockT0.Add(time.Hour)}
		err := m.CreateKey(ctx, k, master.AuditEntry{ID: "retry-d", Time: lockT0, Method: "Test", Outcome: master.OutcomeDone}, master.LocalOperator())
		var pe *pgconn.PgError
		if attempts != 1 || errors.As(err, &pe) || fault.KindOf(err) != fault.Conflict {
			t.Errorf("after %d attempts the error is %v; want 1 attempt and Conflict", attempts, err)
		}
	})
}
