// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// interrupted lays out what a download stopped midway leaves: one file whole,
// and the first 500 bytes of the next with the record of the file they start.
func interrupted(t *testing.T) (out string) {
	t.Helper()
	out = filepath.Join(t.TempDir(), "out")
	dir := filepath.Join(out, "pat-a", "stu-1", "ser-1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	whole := inst("1.2.3.1.2", 1300)
	for name, data := range map[string][]byte{
		"1.2.3.1.1.dcm":             inst("1.2.3.1.1", 700).Data,
		"1.2.3.1.2.dcm.part":        whole.Data[:500],
		"1.2.3.1.2.dcm.part.sha256": []byte(sum(whole.Data) + "\n"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// TestDownloadSummaryCountsTheResumedFile guards the summary line of a
// download that continues an interrupted one: the text says how many files
// were resumed, in the same words and order as the document's fields, and
// the counts of the text and the document agree (one resumed, one already
// complete, only the bytes of the rest received).
func TestDownloadSummaryCountsTheResumedFile(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)

	out := interrupted(t)
	res := r.run("dataset", "download", "lab1", "pat-a/stu-1/ser-1", "--out", out, "--quiet")
	expect(t, res, 0, "downloaded 1 file (800 B) to "+out+": 1 resumed, 1 already complete, 0 failed\n", "")

	// The same state read as the document: the counts the text shows.
	doc := document(t, r.run("dataset", "download", "lab1", "pat-a/stu-1/ser-1", "--out", interrupted(t), "--json"))
	if got := fmt.Sprintf("%v %v %v %v", doc["files"], doc["resumed"], doc["skipped"], len(doc["failed"].([]any))); got != "1 1 1 0" {
		t.Errorf("the document's files, resumed, skipped, failed: %s, want 1 1 1 0", got)
	}
}
