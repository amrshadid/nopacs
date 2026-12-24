// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// stopsAfterRow is a tenant's database whose owner row for one storage is
// written and answered as failed, so the advance ends before its record's
// write, as a server stopped there does.
type stopsAfterRow struct {
	ownersDB
	storage string
}

var errStopped = errors.New("stopped after the row")

// SetStorageOwnerPending writes the row, and fails for the storage.
func (s stopsAfterRow) SetStorageOwnerPending(ctx context.Context, storage string, generation int64, now, previous time.Time) error {
	if err := s.ownersDB.SetStorageOwnerPending(ctx, storage, generation, now, previous); err != nil || storage != s.storage {
		return err
	}
	return errStopped
}

// stopped runs an advance that ends before the second storage's record.
func (n *namedPlaces) stopped() {
	n.t.Helper()
	if _, err := n.ownerCheck().Advance(n.ctx, tenantID, "lab", stopsAfterRow{n.st.(ownersDB), "second"}); !errors.Is(err, errStopped) {
		n.t.Fatalf("the advance stopped: %v", err)
	}
}

// read returns the second storage's owner record at the path.
func (n *namedPlaces) read(path string) []byte {
	n.t.Helper()
	b, err := os.ReadFile(filepath.Join(n.root, "lab", path, filepath.FromSlash(layout.OwnerKey))) // #nosec G304 -- the test's own directory.
	if err != nil {
		n.t.Fatal(err)
	}
	return b
}

// beforeARecord are the states of the second storage in which the next
// advance writes its record's generation without moving the row past it, and
// where the storage then is.
var beforeARecord = []struct {
	name, at string
	prepare  func(n *namedPlaces)
}{
	{"pointed at an empty place", "b", func(n *namedPlaces) {
		n.advance()
		n.serves("pointed elsewhere", n.point("b"))
	}},
	{"a first record's write stopped", "a", func(n *namedPlaces) { n.stopped() }},
	{"a next record's write stopped", "a", func(n *namedPlaces) {
		n.advance()
		n.stopped()
	}},
}

// TestARowCopiedBeforeARecordTakesNothing guards a database copied while a
// storage's owner row waits for its record, on each database type: once the
// installation it was copied from writes the record, and files, the copy's
// row no longer describes it, so the copy's tenant is fenced and its reconcile
// is refused without being told to take over, with the record as it was.
func TestARowCopiedBeforeARecordTakesNothing(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		for _, c := range beforeARecord {
			t.Run(c.name, func(t *testing.T) {
				n := newNamedPlaces(t, pg)
				c.prepare(n)
				copied := n.row()
				if !copied.Pending {
					t.Fatalf("the row copied is %+v, want its write pending", copied)
				}
				n.advance()
				n.serves("the installation copied", nil)
				n.put(c.at, "data/pat/stu/ser/file", []byte("live"))
				live := n.read(c.at)

				if err := n.st.(tenant.Restoring).SetStorageOwnerPending(n.ctx, "second", copied.Generation, copied.Written, copied.Previous); err != nil {
					t.Fatal(err)
				}
				if why := n.fence(); !strings.Contains(why, "another copy of this installation wrote it") {
					t.Errorf("the copy's fence is %q, want it for another copy's record", why)
				}
				_ = n.st.Close()
				_ = n.m.Close()
				if _, err := ReconcileOnly(n.ctx, n.reconcileConfig()); fault.KindOf(err) != fault.Conflict || !strings.Contains(fault.Message(err), "second") {
					t.Errorf("the copy's reconcile answered %v, want a conflict naming the storage", err)
				}
				if got := n.read(c.at); string(got) != string(live) {
					t.Errorf("the record is %s, want it as it was, %s", got, live)
				}
				n.openMaster()
				n.openTenant()
			})
		}
	})
}

// TestABackupMadeBeforeARecordTakesNothing guards the same through a backup
// and its restore, on each database type: made while the row waits for its
// record, the backup restored beside the installation that then wrote it is
// refused the storage.
func TestABackupMadeBeforeARecordTakesNothing(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		for _, c := range beforeARecord {
			t.Run(c.name, func(t *testing.T) {
				n := newNamedPlaces(t, pg)
				n.archive(studyFiles[:1]...)
				c.prepare(n)
				main := n.ownerRecord()
				path, _ := n.backup()
				n.advance()
				n.put(c.at, "data/pat/stu/ser/file", []byte("live"))
				live := n.read(c.at)
				// The other storage's record is as the backup holds it, so
				// only the second can refuse the restore.
				n.putOwn(main.Generation, main.Written)
				_ = n.st.Close()
				_ = n.m.Close()
				if _, err := Restore(n.ctx, n.restoreConfig(path, "restored")); fault.KindOf(err) != fault.Conflict ||
					!strings.Contains(fault.Message(err), "second") {
					t.Errorf("the restore answered %v, want a conflict naming the storage", err)
				}
				if got := n.read(c.at); string(got) != string(live) {
					t.Errorf("the record is %s, want it as it was, %s", got, live)
				}
			})
		}
	})
}

// TestALateOwnerWriteIsNotLeftForACopy guards a record whose write was
// answered as failed and landed later, on each database type. Landed before
// anything else, it is what the row says, so its installation goes on; a
// database copied before it landed cannot tell whether it wrote it, so its
// reconcile is refused. Landed while the next advance writes, it is written
// over at the new time, so the copy's tenant is fenced too.
func TestALateOwnerWriteIsNotLeftForACopy(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		n := newNamedPlaces(t, pg)
		n.advance()
		n.stopped()
		copied := n.row()
		late := func() { n.put("a", layout.OwnerKey, n.ownRecord(copied.Generation, copied.Written)) }
		before := n.read("a")

		late()
		n.serves("with its late record", nil)
		_ = n.st.Close()
		_ = n.m.Close()
		if _, err := ReconcileOnly(n.ctx, n.reconcileConfig()); fault.KindOf(err) != fault.Conflict ||
			!strings.Contains(fault.Message(err), "not yet known done") {
			t.Errorf("a copy's reconcile over the late record answered %v, want a conflict", err)
		}
		n.openMaster()
		n.openTenant()

		n.put("a", layout.OwnerKey, before)
		// The rival runs before the first row of the advance, the other
		// storage's, after every record was read.
		racing := &rivalBeforeOwner{ownersDB: n.st.(ownersDB), rival: late}
		if _, err := n.ownerCheck().Advance(n.ctx, tenantID, "lab", racing); fault.KindOf(err) != fault.Precondition {
			t.Fatalf("the advance beside the late write: %v, want it refused", err)
		}
		n.serves("after the advance refused", nil)
		if got := n.row(); got.Generation != copied.Generation || got.Pending || !got.Written.After(copied.Written) {
			t.Errorf("the row is %+v, want generation %d, written after %v", got, copied.Generation, copied.Written)
		}
		if err := n.st.(tenant.Restoring).SetStorageOwnerPending(n.ctx, "second", copied.Generation, copied.Written, copied.Previous); err != nil {
			t.Fatal(err)
		}
		if n.fence() == "" {
			t.Error("the copy's tenant is served over the record of its own late write")
		}
	})
}

// TestAFirstWriteThatLandsAfterTwoFailedOnesIsServed guards two advances
// whose writes failed, the first one landing after the second was tried,
// through the advance itself: the database keeps the times it tried, so the
// record that landed is known as its own, the tenant is served, and the next
// advance goes on.
func TestAFirstWriteThatLandsAfterTwoFailedOnesIsServed(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		n := newNamedPlaces(t, pg)
		n.advance()
		n.stopped()
		first := n.row()
		n.stopped()
		if second := n.row(); !second.Written.After(first.Written) {
			t.Fatalf("the second try wrote %v, want a time after the first's %v", second.Written, first.Written)
		}
		n.put("a", layout.OwnerKey, n.ownRecord(first.Generation, first.Written))
		n.serves("with the first try's record landed late", nil)
		n.advance()
		n.serves("after the next advance", nil)
	})
}
