// SPDX-License-Identifier: Apache-2.0

package auditmsg

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Names of what the outside check needs, each a program or a directory.
const (
	outsidePythonEnv = "NOPACS_CHECK_AUDIT_DICOM_PYTHON"
	outsideJingEnv   = "NOPACS_CHECK_AUDIT_DICOM_JING"
	outsideTrangEnv  = "NOPACS_CHECK_AUDIT_DICOM_TRANG"
	outsideLintEnv   = "NOPACS_CHECK_AUDIT_DICOM_XMLLINT"
	outsideCacheEnv  = "NOPACS_CHECK_AUDIT_DICOM_CACHE"
)

// TestMessagesValidateAgainstTheStandard guards the messages' shape against
// the schema printed in PS3.15 A.5.1.1: the message of every mapping row,
// made from an entry that also carries a path, a secret and original patient
// values, is written out, and scripts/check/audit-dicom.py validates each
// with jing and with xmllint (on the schema converted by trang), shows both
// refuse a wrong message, and searches them for those values. It runs only
// when NOPACS_CHECK_AUDIT_DICOM_PYTHON names an interpreter.
func TestMessagesValidateAgainstTheStandard(t *testing.T) {
	python, asked := os.LookupEnv(outsidePythonEnv)
	if !asked {
		t.Skip(outsidePythonEnv + " is not set; run make check-audit-dicom")
	}
	if python == "" {
		t.Fatal(outsidePythonEnv + " is set but empty: name a Python interpreter")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "check", "audit-dicom.py"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	msgs := filepath.Join(dir, "messages")
	if err := os.Mkdir(msgs, 0o700); err != nil {
		t.Fatal(err)
	}
	forbidden := []string{"/srv/archive/main", "hunter2-secret", "DOE^JANE", "PATID-0042", "password=abc"}
	c := New(Options{InstallationID: "inst-1", Resolver: testResolver})
	for i, r := range rows {
		e := r.e
		e.Reason = "disk /srv/archive/main said hunter2-secret for DOE^JANE"
		e.Details = mergeDetails(e.Details, map[string]string{"path": forbidden[0], "credential": forbidden[1], "patient_name": forbidden[2],
			"patient_id": forbidden[3], "url": "https://x.example/?" + forbidden[4]})
		out := convert(t, c, e)
		name := fmt.Sprintf("%03d-%s.xml", i, strings.NewReplacer("/", "-", " ", "-", "{", "", "}", "", ".", "-").Replace(r.name))
		if err := os.WriteFile(filepath.Join(msgs, name), append([]byte(`<?xml version="1.0" encoding="UTF-8"?>`+"\n"), out...), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "forbidden.txt"), []byte(strings.Join(forbidden, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cache := os.Getenv(outsideCacheEnv)
	if cache == "" {
		cache = t.TempDir()
	}
	jing, trang, xmllint := envOr(outsideJingEnv, "jing"), envOr(outsideTrangEnv, "trang"), envOr(outsideLintEnv, "xmllint")
	cmd := exec.Command(python, "-I", script, dir, jing, trang, xmllint, cache) //nolint:gosec // G204: the interpreter and tools are named by the person running the check.
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatalf("audit-dicom.py: %v\n%s", err, out)
	}
	for _, want := range []string{"valid ", " jing", " xmllint", "refused 2 wrong messages", "none found"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the check's output lacks %q", want)
		}
	}
}

// envOr returns the value of an environment variable, or fallback when it is
// not set.
func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
