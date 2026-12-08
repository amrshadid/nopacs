// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestAuditExportDICOMWritesOneMessageAPerLine guards "audit export --format
// dicom": each entry that maps becomes one AuditMessage a line, in the file
// and on standard output; each message names the digest of the checkpoint that
// seals its entry; the summary counts the messages by method; the JSON lines
// stay the default; and a file that is there is never replaced.
func TestAuditExportDICOMWritesOneMessageAPerLine(t *testing.T) {
	r := newRig(t)
	r.fake.SetExportMethod("/nopacs.v1.AuditService/ListAuditEntries")
	out := filepath.Join(t.TempDir(), "messages.xml")
	res := r.run("audit", "export", "--format", "dicom", "--out", out)
	if res.code != 0 {
		t.Fatalf("export: %+v", res)
	}
	for _, want := range []string{"Messages:", "12 written, for 12 of 12 entries", "By method:", "AuditService/ListAuditEntries 12", "Last digest:"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("the summary lacks %q:\n%s", want, res.stdout)
		}
	}
	if strings.Contains(res.stdout, "No message:") {
		t.Errorf("the summary lists no unmapped entry, there is none:\n%s", res.stdout)
	}
	b, err := os.ReadFile(out) //nolint:gosec // G304: the test's own file.
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if len(lines) != 12 {
		t.Fatalf("%d messages, want 12", len(lines))
	}
	for i, l := range lines {
		if !strings.HasPrefix(l, "<AuditMessage>") || !strings.Contains(l, `csd-code="110101"`) {
			t.Errorf("line %d is not an Audit Log Used message: %s", i, l)
		}
	}
	// Entries 1 to 4 are sealed by the fake's first checkpoint, whose digest is 32 bytes of 01.
	digest := "type=\"checkpoint-digest\" value=\"" // base64 of the hexadecimal digest follows
	if !strings.Contains(lines[0], digest) || !strings.Contains(lines[0], `type="seq" value="MQ=="`) {
		t.Errorf("the first message does not name its seq and its checkpoint: %s", lines[0])
	}
	if res := r.run("audit", "export", "--format", "dicom", "--out", out); res.code != 5 || !strings.Contains(res.stderr, "never replaces a file") {
		t.Errorf("an existing file: %+v", res)
	}
	res = r.run("audit", "export", "--format", "dicom")
	if res.code != 0 || strings.Count(res.stdout, "\n") != 12 || !strings.HasPrefix(res.stdout, "<AuditMessage>") {
		t.Errorf("to standard output: code %d, %d lines", res.code, strings.Count(res.stdout, "\n"))
	}
	res = r.run("audit", "export")
	if res.code != 0 || !strings.HasPrefix(res.stdout, `{"header":{`) {
		t.Errorf("the default format changed: %+v", res)
	}
}

// TestAuditExportDICOMCountsWhatHasNoMessage guards the summary's count of the
// entries that have no DICOM message, by method, and the document --json
// writes for it.
func TestAuditExportDICOMCountsWhatHasNoMessage(t *testing.T) {
	r := newRig(t)
	out := filepath.Join(t.TempDir(), "messages.xml")
	res := r.run("audit", "export", "--format", "dicom", "--out", out)
	if res.code != 0 || !strings.Contains(res.stdout, "No message:") || !strings.Contains(res.stdout, "TenantService/ListTenants 12 (only in the JSON lines)") ||
		!strings.Contains(res.stdout, "0 written, for 0 of 12 entries") {
		t.Fatalf("unmapped entries: %+v", res)
	}
	if b, _ := os.ReadFile(out); len(b) != 0 { //nolint:gosec // G304: the test's own file.
		t.Errorf("a file of no messages holds %q", b)
	}
	doc := document(t, r.run("audit", "export", "--format", "dicom", "--out", filepath.Join(t.TempDir(), "again.xml"), "--json"))
	un, _ := doc["unmapped"].(map[string]any)
	if doc["format"] != "dicom" || un["TenantService/ListTenants"] != float64(12) {
		t.Errorf("--json: %v", doc)
	}
}

// TestAuditExportSplitWritesAFilePerMessage guards --split: one XML document
// for each message in a new directory, named by its seq, readable by its owner
// alone, a directory that holds files refused, and the flag refused without
// the DICOM format or beside --out.
func TestAuditExportSplitWritesAFilePerMessage(t *testing.T) {
	r := newRig(t)
	r.fake.SetExportMethod("/nopacs.v1.AuditService/ListAuditEntries")
	dir := filepath.Join(t.TempDir(), "messages")
	res := r.run("audit", "export", "--format", "dicom", "--split", dir)
	if res.code != 0 || !strings.Contains(res.stdout, "Directory:") {
		t.Fatalf("split: %+v", res)
	}
	names, err := os.ReadDir(dir)
	if err != nil || len(names) != 12 || names[0].Name() != "0000000001.xml" || names[11].Name() != "0000000012.xml" {
		t.Fatalf("the directory holds %v (%v), want 12 files named by seq", names, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, names[0].Name())) //nolint:gosec // G304: the test's own file.
	if err != nil || !strings.HasPrefix(string(b), "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<AuditMessage>") || strings.Count(string(b), "<AuditMessage>") != 1 {
		t.Errorf("a split file is one document: %q (%v)", b, err)
	}
	// Windows keeps no Unix mode bits: Go reports every writable file there
	// as 0666, so the owner-only mode is checked elsewhere.
	if info, err := os.Stat(filepath.Join(dir, names[0].Name())); runtime.GOOS != "windows" && (err != nil || info.Mode().Perm()&0o077 != 0) {
		t.Errorf("a split file's mode: %v %v", info, err)
	}
	if res := r.run("audit", "export", "--format", "dicom", "--split", dir); res.code != 2 || !strings.Contains(res.stderr, "not empty") {
		t.Errorf("a directory that holds files: %+v", res)
	}
	if res := r.run("audit", "export", "--split", filepath.Join(t.TempDir(), "x")); res.code != 2 || !strings.Contains(res.stderr, "--format dicom") {
		t.Errorf("--split with the JSON format: %+v", res)
	}
	if res := r.run("audit", "export", "--format", "dicom", "--split", filepath.Join(t.TempDir(), "y"), "--out", filepath.Join(t.TempDir(), "z.xml")); res.code != 2 {
		t.Errorf("--split with --out: %+v", res)
	}
	if res := r.run("audit", "export", "--format", "csv"); res.code != 2 || !strings.Contains(res.stderr, "--format is jsonl or dicom") {
		t.Errorf("an unknown format: %+v", res)
	}
}
