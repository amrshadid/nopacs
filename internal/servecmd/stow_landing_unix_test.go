// SPDX-License-Identifier: Apache-2.0

//go:build unix

package servecmd_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSTOWPartTheIncomingAreaCannotKeepIsNotStored guards the moment a
// STOW-RS client may delete its copy: a part is listed as stored only once
// its file is synced in the incoming area. In a real server process, with
// the tenant's incoming directory made read-only (a failed or full disk acts
// the same), a request of one CT instance is answered 409, the instance in
// the Failed SOP Sequence with Failure Reason A700H (PS3.18 Table I.2-2):
// the client keeps its copy and sends it again. Once the directory can be
// written again the same request is answered 200 and the instance is
// archived.
func TestSTOWPartTheIncomingAreaCannotKeepIsNotStored(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process and stores over the network; left out under -short")
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	s := newSTOWSite(t, 1<<20)
	area := filepath.Join(s.dataDir, "incoming", s.tenant)
	if _, err := os.Stat(area); err != nil {
		t.Fatalf("the tenant's incoming area: %v", err)
	}
	if err := os.Chmod(area, 0o500); err != nil { // #nosec G302 -- the test's own directory, made read-only: a directory needs its execute bit to be entered.
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(area, 0o700) }) // #nosec G302 -- the test's own directory, given back.
	ctUID := `"` + uidOfFile(t, ctStudy[0]) + `"`
	status, body := s.store(s.key, "studies", stowPart{file: ctStudy[0]})
	stored, failed := stowItems(t, body)
	if status != http.StatusConflict || len(stored) != 0 || len(failed) != 1 ||
		!strings.Contains(failed[0], ctUID) || !strings.Contains(failed[0], `[42752]`) {
		t.Fatalf("a part the incoming area cannot keep: %d %s, want 409 with A700H", status, body)
	}
	if got := s.incomingFiles(); len(got) != 0 {
		t.Fatalf("the incoming area holds %v", got)
	}

	if err := os.Chmod(area, 0o700); err != nil { // #nosec G302 -- the test's own directory, given back.
		t.Fatal(err)
	}
	status, body = s.store(s.key, "studies", stowPart{file: ctStudy[0]})
	if stored, _ := stowItems(t, body); status != http.StatusOK || len(stored) != 1 || !strings.Contains(stored[0], ctUID) {
		t.Fatalf("the same request once the area was mended: %d %s", status, body)
	}
	if n := s.waitArchived(); n != 1 {
		t.Fatalf("%d files archived, want 1", n)
	}
}
