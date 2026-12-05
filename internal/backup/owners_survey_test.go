// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestSurveyNamesEachStorage guards the survey a restore shows before it
// writes: a storage whose owner record is this tenant's at the generation
// held answers with no problem and its generation; one whose record names
// another installation answers with the reclaim's reason; one this tenant
// wrote a record on that is gone has the problem that says so; and a
// storage that cannot be opened is reported as not answering, rather than
// ending the survey with an error. Nothing is written.
func TestSurveyNamesEachStorage(t *testing.T) {
	r := newRig(t, false)
	c := r.ownerCheck()
	// Every record is written at the time the database records, as every
	// writer of a record writes both.
	written := time.Now().UTC().Truncate(time.Microsecond)
	put := func(o record.Owner) {
		t.Helper()
		o.Format, o.Written = record.Format, written
		b, err := record.EncodeOwner(o, r.keys)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.storage.Put(r.ctx, layout.OwnerKey, bytes.NewReader(b)); err != nil {
			t.Fatal(err)
		}
	}
	survey := func() StorageSurvey {
		t.Helper()
		got, err := c.Survey(r.ctx, tenantID, "lab", r.st)
		if err != nil || len(got) != 1 || got[0].Storage != "main" {
			t.Fatalf("survey: %+v, %v", got, err)
		}
		return got[0]
	}
	if err := r.st.(tenant.Restoring).SetStorageOwner(r.ctx, "main", 2, written); err != nil {
		t.Fatal(err)
	}
	put(record.Owner{Installation: r.id, Tenant: tenantID, Generation: 2})
	if got := survey(); !got.Answers || got.Problem != "" || got.Generation != 2 {
		t.Errorf("its own record: %+v", got)
	}
	put(record.Owner{Installation: "inst-B", Tenant: tenantID, Generation: 3})
	if got := survey(); !got.Answers || !strings.Contains(got.Problem, "inst-B") || got.Generation != 3 {
		t.Errorf("another installation's record: %+v", got)
	}
	if err := r.storage.Delete(r.ctx, layout.OwnerKey); err != nil {
		t.Fatal(err)
	}
	if got := survey(); !got.Answers || !strings.Contains(got.Problem, "removed") || got.Generation != 0 {
		t.Errorf("a record this tenant wrote, gone: %+v", got)
	}
	// The rig's own store holds its root directory open; Windows refuses to
	// rename a directory with an open handle. Close is idempotent, so the
	// rig's cleanup closing it again is harmless.
	if err := r.storage.Close(); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(r.root, "lab")
	if err := os.Rename(root, root+".away"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Rename(root+".away", root) })
	if got := survey(); got.Answers || got.Problem == "" {
		t.Errorf("a storage that cannot be opened: %+v", got)
	}
	held, err := r.st.(tenant.Restoring).StorageOwners(r.ctx)
	if err != nil || len(held) != 1 || held[0].Generation != 2 {
		t.Errorf("the survey changed the generation held: %+v, %v", held, err)
	}
}
