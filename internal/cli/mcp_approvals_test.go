// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestApprovalFile guards the gateway's file of approvals: it lies beside
// the key file, is read as nothing before the first save, is replaced whole
// on each save, is private to the person (mode 0600), and leaves no
// temporary file behind.
func TestApprovalFile(t *testing.T) {
	dir := t.TempDir()
	path := approvalsPath(filepath.Join(dir, "mcp-gateway.key"))
	if path != filepath.Join(dir, "mcp-gateway.approvals") {
		t.Errorf("the file's path: %s", path)
	}
	f := approvalFile{path: path}
	if doc, err := f.Load(); doc != nil || err != nil {
		t.Errorf("before the first save: %q %v", doc, err)
	}
	for _, doc := range []string{"first table", "second"} {
		if err := f.Save([]byte(doc)); err != nil {
			t.Fatal(err)
		}
		if got, err := f.Load(); string(got) != doc || err != nil {
			t.Errorf("after saving %q: %q %v", doc, got, err)
		}
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("the file's mode: %v %v", fi.Mode(), err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("the directory holds %d files, not the table alone", len(entries))
	}
}
