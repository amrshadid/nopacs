// SPDX-License-Identifier: Apache-2.0

package incoming

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAMarkSaysOnlyWhatItWasWritten guards the mark that a transfer's file
// may be archived as received: written, it is read back whole; missing, cut
// short, a link, or not a file, it reads as no mark, so a file is never
// taken for one that may be archived as received on a word the disk does
// not give clearly. A mark is never written through a link. Scan reports it
// as a mark, not a file, and Remove takes it with its file.
func TestAMarkSaysOnlyWhatItWasWritten(t *testing.T) {
	a, dir := openArea(t)
	f, err := a.Land(context.Background(), "xfer", strings.NewReader("bytes"), 10)
	if err != nil {
		t.Fatal(err)
	}
	if a.MarkedAsReceived(f.Path) {
		t.Fatal("a file with no mark reads as marked")
	}
	if err := a.MarkAsReceived(f.Path); err != nil {
		t.Fatal(err)
	}
	if !a.MarkedAsReceived(f.Path) {
		t.Fatal("a file marked does not read as marked")
	}
	states := map[State]int{}
	if _, err := a.Scan(func(e Entry) error { states[e.State]++; return nil }); err != nil {
		t.Fatal(err)
	}
	if states[Landed] != 1 || states[Mark] != 1 || len(states) != 2 {
		t.Fatalf("scan gave %v, want the landed file and its mark", states)
	}
	mark := filepath.Join(dir, filepath.FromSlash(f.Path)) + asReceivedSuffix
	if err := os.WriteFile(mark, asReceivedMark[:len(asReceivedMark)-1], 0o600); err != nil {
		t.Fatal(err)
	}
	if a.MarkedAsReceived(f.Path) {
		t.Error("a mark cut short reads as marked")
	}
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	// A link to a file holding the mark's words is no mark, and a mark is
	// not written through it onto what it points at.
	words := filepath.Join(filepath.Dir(mark), "words")
	if err := os.WriteFile(words, asReceivedMark, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("words", mark); err != nil {
		t.Logf("no link was made, so that case is not tried: %v", err)
	} else {
		if a.MarkedAsReceived(f.Path) {
			t.Error("a link in place of the mark reads as marked")
		}
		if err := os.WriteFile(words, []byte("the file a link points at"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := a.MarkAsReceived(f.Path); err == nil {
			t.Error("a mark was written through a link")
		}
		if b, err := os.ReadFile(words); err != nil || string(b) != "the file a link points at" {
			t.Errorf("what the link points at became %q, %v", b, err)
		}
		if err := os.Remove(mark); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(words); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(mark, 0o700); err != nil {
		t.Fatal(err)
	}
	if a.MarkedAsReceived(f.Path) {
		t.Error("a directory in place of the mark reads as marked")
	}
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkAsReceived(f.Path); err != nil {
		t.Fatal(err)
	}
	if err := a.Remove(f.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); !os.IsNotExist(err) {
		t.Errorf("the mark stays after its file was removed: %v", err)
	}
}

// TestTheMarkOfADroppedFile guards the mark that a file's sender was told it
// is dropped: it is read back whole and is not the other mark, cut short it
// is none, and it goes with its file, or alone once its file is gone.
func TestTheMarkOfADroppedFile(t *testing.T) {
	a, dir := openArea(t)
	f, err := a.Land(context.Background(), "stow", strings.NewReader("bytes"), 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.MarkDropped(f.Path); err != nil || !a.MarkedDropped(f.Path) || a.MarkedAsReceived(f.Path) {
		t.Fatalf("marked (%v): read dropped %v, as received %v", err, a.MarkedDropped(f.Path), a.MarkedAsReceived(f.Path))
	}
	mark := filepath.Join(dir, filepath.FromSlash(f.Path)) + droppedSuffix
	if err := os.WriteFile(mark, droppedMark[1:], 0o600); err != nil {
		t.Fatal(err)
	}
	if a.MarkedDropped(f.Path) {
		t.Error("a mark cut short reads as marked")
	}
	if err := a.Remove(f.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); !os.IsNotExist(err) {
		t.Errorf("the mark stays after its file was removed: %v", err)
	}
	if err := a.MarkDropped(f.Path); err != nil {
		t.Fatal(err)
	}
	strangers, err := a.Scan(func(e Entry) error {
		if e.State != Mark || e.Path != f.Path {
			t.Errorf("found %+v, want the mark", e)
		}
		return a.RemoveMark(e)
	})
	if _, serr := os.Stat(mark); err != nil || strangers != 0 || !os.IsNotExist(serr) {
		t.Errorf("a mark with no file is still there: %v (%v), %d strangers", serr, err, strangers)
	}
}
