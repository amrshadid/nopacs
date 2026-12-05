// SPDX-License-Identifier: Apache-2.0

package upload

import (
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
