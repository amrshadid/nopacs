// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSendRefusesADiscFileSwappedSinceTheScan guards the send of a disc's
// files: each is opened through the disc's folder and must be the very file
// the scan looked at, so another file put at its path since, even one of the
// same size, is not sent (not_sent, the request sent without it) while the
// disc's other file is.
func TestSendRefusesADiscFileSwappedSinceTheScan(t *testing.T) {
	root, _ := discOf(t)
	d, err := OpenDisc(t.Context(), root, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	sel, err := d.Select([]string{"P1"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := ScanDiscs(t.Context(), nil, []*Disc{d}, sel, ScanOptions{})
	if err != nil || p.Files() != 2 {
		t.Fatalf("plan: %v, %v", p, err)
	}
	// The same bytes under a new file at the first file's path: its size is
	// unchanged, the file is not the one the scan saw.
	first := filepath.Join(root, "DICOM", "P0000001", "S0000001", "R0000001", "I0000001")
	b, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	writeFile(t, first, b)
	f := newFakeSTOW(t)
	sent, err := Send(t.Context(), f.store(t), p, SendOptions{Parallel: 1})
	if err != nil {
		t.Fatal(err)
	}
	got := outcomes(p, sent)
	if !strings.Contains(got, "I0000001=not_sent") || !strings.Contains(got, "I0000002=stored") {
		t.Errorf("outcomes %s, want the swapped file not sent and the other stored", got)
	}
}
