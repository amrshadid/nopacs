// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestEndedRetrieveLeavesNoSelectionBytes guards that the bytes of a retrieve
// job's sealed selection are not left in the database file, nor in its log,
// once the job ends: setting the column to NULL alone frees the cell to
// the page's free space with its content, which a copy of the file would
// still hold. The selection here is a recognizable marker, one that spans
// overflow pages, read from the raw files after a full checkpoint.
func TestEndedRetrieveLeavesNoSelectionBytes(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tenant.db")
	s, err := OpenTenant(ctx, path, "lab")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	n := 0
	audit := func() master.AuditEntry {
		n++
		return master.AuditEntry{ID: fmt.Sprintf("a%03d", n), Time: at, KeyID: "K1234567890a", RemoteAddress: "192.0.2.10:50000",
			Method: "Test", TenantName: "lab", Outcome: master.OutcomeDone, RequestID: "r1"}
	}
	if _, err := s.CreateStorage(ctx, tenant.Storage{Name: "store", Type: tenant.StorageDirectory,
		Directory: tenant.DirectoryStorage{Root: "fast", Path: "store"}, Tier: tenant.TierOnline}, at, audit(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateReceiver(ctx, tenant.Receiver{Name: "scanner", Type: tenant.ReceiverDIMSE, Storage: "store",
		DIMSE: tenant.DIMSEReceiver{Port: 11112, AETitle: "ARCHIVE"}, QuietPeriod: tenant.DefaultQuietPeriod,
		MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes}, at, audit(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddNode(ctx, tenant.Node{Name: "pacs", Type: tenant.NodeDIMSE, Receiver: "scanner", AllowIdentified: true,
		DIMSE: tenant.DIMSENode{Host: "pacs.example", Port: 104, CalledAETitle: "PACS", CallingAETitle: "NOPACS"}}, at, audit(), nil); err != nil {
		t.Fatal(err)
	}
	marker := strings.Repeat("SELECTION-MARKER-0123456789-", 400)
	if _, err := s.QueueRetrieve(ctx, tenant.RetrieveQueue{ID: "job-1", Node: "pacs", Receiver: "scanner", Method: tenant.NodeMove,
		Reason: "second reading", KeyID: "k-op", Selection: []byte(marker), Expected: []int64{1},
		StudyKeys: []string{strings.Repeat("a", 64)}, Now: at}, audit(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CancelJob(ctx, "job-1", at.Add(time.Minute), audit(), nil); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, path + "-wal"} {
		b, err := os.ReadFile(name)
		if err != nil {
			continue
		}
		if bytes.Contains(b, []byte("SELECTION-MARKER")) {
			t.Errorf("%s still holds the selection's bytes after the job ended", filepath.Base(name))
		}
	}
}
