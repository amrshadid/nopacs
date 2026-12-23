// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/receive/incoming"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// transferAsReceived makes a receiver of type job that archives as
// received, keeps the database as it is then, hands the receiver one file
// a transfer did not require de-identified, and stops the pipeline once
// its row is written. It returns the function that puts the database back
// and the file's recorded path.
func (e *env) transferAsReceived(address string, b []byte) (putBack func(), path string) {
	e.t.Helper()
	if _, err := e.store.CreateReceiver(e.ctx, tenant.Receiver{Name: "xfer", Type: tenant.ReceiverJob, Enabled: true, Storage: "main",
		QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 30}, t0, e.audit(), nil); err != nil {
		e.t.Fatal(err)
	}
	putBack = e.rememberDatabase(address)
	if out := e.p.AcceptTransfer(e.ctx, Arrival{Receiver: "xfer", Body: bytes.NewReader(b)}); out.Status != Received {
		e.t.Fatalf("the transfer's file: %+v, want received", out)
	}
	// Its row is written and its name given before it is answered.
	if _, err := e.p.area.Scan(func(en incoming.Entry) error {
		if en.State == incoming.Recorded {
			path = en.Path
		}
		return nil
	}); err != nil {
		e.t.Fatal(err)
	}
	if path == "" {
		e.t.Fatal("the transfer's file has no recorded name")
	}
	e.recorded()
	return putBack, path
}

// TestATransferFileOutlivesItsLostRowAsReceived guards a file a transfer
// handed to a receiver of type job that archives as received, its sender
// answered, whose row was then lost with the commits of a database put back
// to an earlier time: the row alone said its transfer did not require it
// de-identified, and the mark written beside it before the row says so
// again. The next start archives it as received, byte for byte, and holds
// nothing; held as one that must be de-identified, it would be released
// only through a receiver that de-identifies, and its transfer would find
// it not there.
func TestATransferFileOutlivesItsLostRowAsReceived(t *testing.T) {
	onEachDatabase(t, func(t *testing.T, address string) {
		e := newEnv(t, envOptions{postgres: address})
		b := corpus(t, studyFiles[0])
		putBack, _ := e.transferAsReceived(address, b)
		putBack()
		e.start()
		// The start records or holds what it takes in before it returns.
		if held, rs := e.held(), e.receptions(); len(held) != 0 || len(rs) != 1 {
			t.Fatalf("held %+v, receptions %+v at the start; want the file recorded to be archived as received", held, rs)
		}
		rs := e.settle(1)
		if !done(rs[0]) || rs[0].Counts.FilesArchived != 1 {
			t.Fatalf("reception %+v, want the file archived", rs[0])
		}
		if held := e.held(); len(held) != 0 {
			t.Fatalf("held %+v, want nothing held", held)
		}
		checkArchive(t, e, rs[0], map[string][]byte{uidOf(t, b): b})
		// What the transfer's confirmation asks the target.
		found, err := e.store.FindTransferred(e.ctx, []string{uidOf(t, b)})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := found[uidOf(t, b)]; !ok {
			t.Fatalf("the transfer would find its file not there: %+v", found)
		}
		e.waitFor("the copy and its mark to go", time.Second, func() bool { return e.incomingFiles() == 0 && e.incomingMarks() == 0 })
	})
}

// TestALeftoverMarkIsRemovedAtStart guards a mark whose file is gone (a
// removal a crash cut off between the two): the start removes it, and holds
// or records nothing for it.
func TestALeftoverMarkIsRemovedAtStart(t *testing.T) {
	e := newEnv(t, envOptions{manual: true})
	path := incoming.PathOf("xfer", incoming.NewID())
	if err := os.MkdirAll(filepath.Dir(filepath.Join(e.cfg.IncomingRoot, "lab", filepath.FromSlash(path))), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := e.p.area.MarkAsReceived(path); err != nil {
		t.Fatal(err)
	}
	e.restart()
	if n := e.incomingMarks(); n != 0 || len(e.held()) != 0 || len(e.receptions()) != 0 {
		t.Fatalf("%d names stay, held %+v, receptions %+v; want nothing", n, e.held(), e.receptions())
	}
}

// TestATransferFileWhoseMarkCannotBeReadIsHeld guards the same file when
// the mark beside it does not say clearly that its transfer did not
// require it de-identified: cut short, or not a file. The requirement is
// then not known, and the file is held as one that must be de-identified,
// its bytes kept, never archived as received.
func TestATransferFileWhoseMarkCannotBeReadIsHeld(t *testing.T) {
	for name, spoil := range map[string]func(mark string) error{
		"cut short":  func(mark string) error { return os.WriteFile(mark, []byte("archive as"), 0o600) },
		"not a file": func(mark string) error { return errors.Join(os.Remove(mark), os.Mkdir(mark, 0o700)) },
	} {
		t.Run(name, func(t *testing.T) {
			onEachDatabase(t, func(t *testing.T, address string) { markSpoiled(t, address, spoil) })
		})
	}
}

// markSpoiled is TestATransferFileWhoseMarkCannotBeReadIsHeld on one
// database, with its mark spoiled by spoil.
func markSpoiled(t *testing.T, address string, spoil func(mark string) error) {
	// With the tenant's keys, so the hold is written at once rather than
	// waiting for them.
	e := newEnv(t, envOptions{postgres: address, deid: &deidOptions{asReceived: true}})
	b := corpus(t, studyFiles[0])
	putBack, path := e.transferAsReceived(address, b)
	putBack()
	if err := spoil(filepath.Join(e.cfg.IncomingRoot, "lab", filepath.FromSlash(path)) + ".as-received"); err != nil {
		t.Fatal(err)
	}
	// The start holds what it takes in and cannot archive before it
	// returns.
	e.start()
	held := e.held()
	if len(held) != 1 || held[0].Reason != tenant.QuarantineDeidFailed || !held[0].ContentKept || held[0].Incoming != path {
		t.Fatalf("held %+v, want the file held as deid_failed with its bytes", held)
	}
	for _, r := range e.receptions() {
		if r.Counts.FilesArchived != 0 {
			t.Fatalf("reception %+v archived the file", r)
		}
	}
}
