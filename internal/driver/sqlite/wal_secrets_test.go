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

// TestEndedRetrieveLeavesNoSelectionInTheLog guards the write-ahead log
// after a retrieve's sealed selection is let go: the frames the selection
// was written in stay in the -wal file until a checkpoint copies them and
// the log is written over, which on a quiet tenant may be never (the
// automatic checkpoint waits for 1000 pages of writes, and resets the log
// without clearing it), so a copy of the database with its log would still
// hold the selection. Both ways a retrieve ends, canceled and ended by its
// runner, leave the log without it, with no checkpoint of the test's own.
func TestEndedRetrieveLeavesNoSelectionInTheLog(t *testing.T) {
	for _, how := range []string{"cancel", "end"} {
		t.Run(how, func(t *testing.T) {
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
			if b, _ := os.ReadFile(path + "-wal"); !bytes.Contains(b, []byte("SELECTION-MARKER")) {
				t.Fatal("the log does not hold the selection after the retrieve is queued; the test shows nothing")
			}
			if how == "cancel" {
				_, err = s.CancelJob(ctx, "job-1", at.Add(time.Minute), audit(), nil)
			} else {
				_, err = s.EndRetrieve(ctx, "job-1", tenant.JobFailed, "no study could be retrieved", at.Add(time.Minute))
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{path, path + "-wal"} {
				if b, err := os.ReadFile(name); err == nil && bytes.Contains(b, []byte("SELECTION-MARKER")) {
					t.Errorf("%s still holds the selection's bytes once the job ended", filepath.Base(name))
				}
			}
		})
	}
}
