// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRemovedInstallationWebhookLeavesNoSecretInTheLog guards that the
// sealed secret of an installation webhook is gone from the master's
// write-ahead log once the webhook is removed: secure_delete zeroes the
// database's pages, but without a truncating checkpoint the frames that
// wrote the secret stay in the -wal file, which a copy of the database
// taken before an automatic checkpoint would still hold. The files are read
// raw, with the store open and no checkpoint of the test's own.
func TestRemovedInstallationWebhookLeavesNoSecretInTheLog(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "master.db")
	m, err := OpenMaster(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	if err := m.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	n := 0
	audit := func() master.AuditEntry {
		n++
		return master.AuditEntry{ID: fmt.Sprintf("a%07d", n), Time: at, KeyID: "K1234567890a", RemoteAddress: "192.0.2.10:50000",
			Method: "Test", Outcome: master.OutcomeDone, RequestID: "r1"}
	}
	cursor, err := m.EventCursor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	marker := strings.Repeat("WEBHOOK-SECRET-MARKER-0123456789-", 20)
	if _, err := m.AddInstallationWebhook(ctx, tenant.NewWebhook{Name: "feed", URL: "https://hooks.example/in", Cursor: cursor,
		Sealed: []byte(marker), Now: at}, audit(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	if !rawHolds(t, path, "WEBHOOK-SECRET-MARKER") {
		t.Fatal("the secret is in neither the database nor its log before the removal: the test reads nothing")
	}
	if _, err := m.RemoveInstallationWebhook(ctx, "feed", audit(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	if rawHolds(t, path, "WEBHOOK-SECRET-MARKER") {
		t.Error("the database or its log still holds the removed webhook's secret")
	}
}

// rawHolds reports whether the database file or its log holds text.
func rawHolds(t *testing.T, path, text string) bool {
	t.Helper()
	for _, name := range []string{path, path + "-wal"} {
		b, err := os.ReadFile(name)
		if err == nil && bytes.Contains(b, []byte(text)) {
			return true
		}
	}
	return false
}
