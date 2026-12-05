// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRecordsOfAReceiverWaitForANamespaceChange guards the order between a
// change of a receiver's namespace and the first record that names the
// receiver. The change locks the receiver's row and then asks whether any
// reception or quarantine record names it; under read committed that question
// cannot see a record whose writer has not committed, so the writers take a
// share lock on the row first and wait while the change holds it. The test
// holds the row as the change does and shows that a reception opening, and a
// quarantined file recorded for a receiver without a reception, each wait for
// it and then succeed.
func TestRecordsOfAReceiverWaitForANamespaceChange(t *testing.T) {
	e := newCenv(t, 2, 4)
	e.storage("store")
	e.receiver("a", "store", 11112)

	hold := func() func() {
		tx, err := e.db.Begin(e.ctx)
		e.ok("begin", err)
		_, err = tx.Exec(e.ctx, `SELECT 1 FROM receivers WHERE name = 'a' FOR NO KEY UPDATE`)
		e.ok("lock the receiver as a change of it does", err)
		return func() { e.ok("commit", tx.Commit(e.ctx)) }
	}
	for name, run := range map[string]func() error{
		"a reception opens": func() error {
			_, _, err := e.stores[0].OpenReception(e.ctx, "a", cUID(1, 1), "rc-1", cT0)
			return err
		},
		"a file is quarantined": func() error {
			q := tenant.QuarantinedFile{ID: e.id("q"), Reason: tenant.QuarantineBadLabel,
				Details: map[string]string{"label": "patient", "fault": tenant.FaultEmpty}, Receiver: "a",
				SOPInstanceUID: "2.25.9.1", StudyUID: cUID(1, 2), SeriesUID: "2.25.9.2", SOPClassUID: "1.2.840.10008.5.1.4.1.1.7",
				TransferSyntaxUID: "1.2.840.10008.1.2.1", SHA256: cSum(1), Size: 10, Incoming: "quarantine/x", ContentKept: true, Quarantined: cT0}
			_, err := e.stores[1].HoldFiles(e.ctx, []tenant.QuarantinedFile{q}, nil)
			return err
		},
	} {
		release := hold()
		done := make(chan error, 1)
		go func() { done <- run() }()
		e.waitBlocked(1)
		select {
		case err := <-done:
			t.Fatalf("%s while a namespace change held the receiver: %v; want it to wait", name, err)
		case <-time.After(100 * time.Millisecond):
		}
		release()
		select {
		case err := <-done:
			e.ok(name, err)
		case <-time.After(20 * time.Second):
			t.Fatalf("%s still waits after the change ended", name)
		}
	}
}
