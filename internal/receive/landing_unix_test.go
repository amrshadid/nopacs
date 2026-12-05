// SPDX-License-Identifier: Apache-2.0

//go:build unix

package receive

import (
	"os"
	"path/filepath"
	"testing"
)

// TestAcceptRefusesAFileTheIncomingAreaCannotKeep guards the answer a source
// gets when its file cannot be made durable: with the tenant's incoming
// directory read-only (a failed or full disk acts the same), Accept answers
// Refused, the temporary failure a sender keeps its copy for, never
// Received, and records nothing: no reception, no quarantine record. The
// incoming area is also where quarantine keeps its bytes, so a file that
// could only be held is refused the same way. Once the directory can be
// written again the same file is received and archived.
func TestAcceptRefusesAFileTheIncomingAreaCannotKeep(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	e := newEnv(t, envOptions{})
	area := filepath.Join(e.cfg.IncomingRoot, "lab")
	if err := os.Chmod(area, 0o500); err != nil { // #nosec G302 -- the test's own directory, made read-only: a directory needs its execute bit to be entered.
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(area, 0o700) }) // #nosec G302 -- the test's own directory, given back.
	b := corpus(t, studyFiles[0])
	if out := e.sendBytes(b, Refused); out.Reason != reasonNotKept {
		t.Errorf("reason %q, want %q", out.Reason, reasonNotKept)
	}
	if out := e.sendBytes([]byte("plain text that a sender called a DICOM file\n"), Refused); out.Reason != reasonNotKept {
		t.Errorf("a file that could only be held: reason %q, want %q", out.Reason, reasonNotKept)
	}
	if n := e.p.Stats().Landed.Load(); n != 0 {
		t.Fatalf("%d files counted landed", n)
	}
	if rs := e.receptions(); len(rs) != 0 {
		t.Fatalf("receptions %+v", rs)
	}
	if qs := e.held(); len(qs) != 0 {
		t.Fatalf("quarantine %+v", qs)
	}
	if err := os.Chmod(area, 0o700); err != nil { // #nosec G302 -- the test's own directory, given back.
		t.Fatal(err)
	}
	e.sendBytes(b, Received)
	if rs := e.settle(1); len(rs) != 1 || !done(rs[0]) || rs[0].Counts.FilesArchived != 1 {
		t.Fatalf("receptions %+v", rs)
	}
}
