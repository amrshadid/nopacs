// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestScanReadsAFolderNamedThroughALink guards a folder named by a symbolic
// link: its files are read from where the link points and shown under the
// name given, while a link inside the folder is still left out.
func TestScanReadsAFolderNamedThroughALink(t *testing.T) {
	dir := t.TempDir()
	copyCorpus(t, dir, "CT_small.dcm=real/CT_small.dcm", "MR_small.dcm=elsewhere/MR_small.dcm")
	if err := os.Symlink(filepath.Join(dir, "elsewhere", "MR_small.dcm"), filepath.Join(dir, "real", "mr-link.dcm")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "scans")
	if err := os.Symlink(filepath.Join(dir, "real"), link); err != nil {
		t.Fatal(err)
	}
	p := planOf(t, link)
	if p.Files() != 1 || p.Studies[0].Files[0].Path != filepath.Join(link, "CT_small.dcm") {
		t.Fatalf("plan %+v, skipped %+v", p.Studies, p.Skipped)
	}
	if len(p.Skipped) != 1 || p.Skipped[0].Reason != SkipLink || p.Skipped[0].Path != filepath.Join(link, "mr-link.dcm") {
		t.Errorf("skipped %+v, want the link inside left out", p.Skipped)
	}
}

// TestScanRootReadsOnlyThroughTheFolder guards the scan of an open folder: a
// subfolder is scanned, files are found by their DICM prefix and not their
// name, a link inside is left out and one leading out is never read, and a
// subfolder that is absolute, climbs with "..", or runs through a link is
// refused.
func TestScanRootReadsOnlyThroughTheFolder(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "in")
	copyCorpus(t, dir, "CT_small.dcm=a/scan.bin")
	writeFile(t, filepath.Join(dir, "a", "notes.txt"), []byte("hello, this is a note and no DICOM file at all, long enough to be read as one: 0123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789"))
	copyCorpus(t, base, "MR_small.dcm=outside/mr.dcm")
	if err := os.Symlink(filepath.Join(base, "outside", "mr.dcm"), filepath.Join(dir, "a", "mr-link.dcm")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "outside"), filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	for _, sub := range []string{"", "a"} {
		p, err := ScanRoot(context.Background(), root, sub, ScanOptions{})
		if err != nil {
			t.Fatalf("sub %q: %v", sub, err)
		}
		if p.Files() != 1 || p.Studies[0].Files[0].Path != "a/scan.bin" {
			t.Errorf("sub %q: plan %+v", sub, p.Studies)
		}
		got := p.SkippedBy()
		if got[SkipLink] < 1 || got[SkipNotDICOM] != 1 {
			t.Errorf("sub %q: skipped %+v", sub, p.Skipped)
		}
		f := p.Studies[0].Files[0]
		if fh, err := f.openRead(); err != nil {
			t.Errorf("sub %q: the file cannot be read back through the folder: %v", sub, err)
		} else {
			_ = fh.Close()
		}
	}
	for _, sub := range []string{"..", "../outside", "a/../../outside", base, "out", "out/mr.dcm", "a/scan.bin", "nope"} {
		if _, err := ScanRoot(context.Background(), root, sub, ScanOptions{}); err == nil {
			t.Errorf("sub %q was scanned, want it refused", sub)
		}
	}
}
