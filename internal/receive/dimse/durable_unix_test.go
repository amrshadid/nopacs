// SPDX-License-Identifier: Apache-2.0

//go:build unix

package dimse_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestAStoreTheIncomingAreaCannotKeepIsNotAnsweredSuccess guards the moment
// a sender may delete its copy: a C-STORE is answered success only once its
// file is synced in the incoming area, which is also where a file held in
// quarantine stays. With the tenant's incoming directory made read-only, so
// no file can be made there (a failed or full disk acts the same),
// pynetdicom's store is answered A700H, out of resources (PS3.4 B.2.3,
// Table B.2-1), and nothing is counted landed, recorded or held: the sender
// keeps its copy. Once the directory can be written again, dcmtk's storescu
// sends the same file, is answered success, and the file is archived.
func TestAStoreTheIncomingAreaCannotKeepIsNotAnsweredSuccess(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	py := python(t)
	storescu := tool(t, "storescu")
	r := row()
	a := newArchive(t, r)
	s := listen(t, r, a.p, nil)
	area := filepath.Join(a.dataDir, "incoming", "lab")
	if err := os.Chmod(area, 0o500); err != nil { // #nosec G302 -- the test's own directory, made read-only: a directory needs its execute bit to be entered.
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(area, 0o700) }) // #nosec G302 -- the test's own directory, given back.

	res := scu(t, py, s, "store", "SCANNER", "ARCHIVE", corpusPath("MR_small.dcm"))
	if len(res.Statuses) != 1 || !isStatus(res.Statuses[0], statusOutOfResources) {
		t.Fatalf("a store the incoming area cannot keep was answered %+v, want A700", res)
	}
	if n := a.p.Stats().Landed.Load(); n != 0 {
		t.Fatalf("%d files counted landed", n)
	}
	if n := a.p.Stats().Refused.Load(); n != 1 {
		t.Fatalf("%d files counted refused, want 1", n)
	}
	if rs := a.receptions(); len(rs) != 0 {
		t.Fatalf("receptions %+v", rs)
	}
	qs, _, err := a.store.ListQuarantined(a.ctx, tenant.QuarantineFilter{}, master.Page{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(qs) != 0 {
		t.Fatalf("quarantine %+v", qs)
	}

	if err := os.Chmod(area, 0o700); err != nil { // #nosec G302 -- the test's own directory, given back.
		t.Fatal(err)
	}
	out, err := command(t, storescu, "-v", "-aet", "SCANNER", "-aec", "ARCHIVE", s.host, s.port, corpusPath("MR_small.dcm")).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "Received Store Response (Success)") {
		t.Fatalf("storescu after the area was mended: %v\n%s", err, out)
	}
	rs := a.settle(1)
	if len(rs) != 1 || rs[0].Counts.FilesArchived != 1 {
		t.Fatalf("receptions %+v", rs)
	}
	if _, ok := a.archived(rs[0])[uidOf(t, corpusBytes(t, "MR_small.dcm"))]; !ok {
		t.Fatal("the file sent again is not on the storage")
	}
}
