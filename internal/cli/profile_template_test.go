// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestProfileRulesAreGuided guards the help given to a person writing rules:
// a refused document names where the unknown field was written and the
// fields that place has, points to the page that explains them, and never
// shows the library's "proto:" prefix; "profile export --example" writes a
// template with comments, which every command that reads a document accepts;
// and "profile edit" opens a profile that has no rules of its own on that
// template, which stores nothing when left as it is.
func TestProfileRulesAreGuided(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")

	bad := `{"bases": ["annex-e/basic:2026d"], "rules": [{"name": "x", "selector": {"keywrd": "StationName"}, "action": {"keep": {}}}]}`
	got := typed(r.env, bad, "profile", "validate", "lab1", "--document", "-")
	if got.code != 2 || strings.Contains(got.stderr, "proto:") || !strings.Contains(got.stderr, `unknown field "keywrd"`) ||
		!strings.Contains(got.stderr, "rules[0].selector has the fields tag, keyword, group, vr") || !strings.Contains(got.stderr, "docs/use/profiles.md") {
		t.Errorf("a document with an unknown field: %+v", got)
	}
	got = typed(r.env, `{"bases": ["annex-e/basic:2026d"], "rulez": []}`, "profile", "validate", "lab1", "--document", "-")
	if got.code != 2 || !strings.Contains(got.stderr, "the document has the fields bases") {
		t.Errorf("an unknown field at the top: %+v", got)
	}

	dir := t.TempDir()
	example := filepath.Join(dir, "research.json")
	r.must("profile", "export", "--example", "--out", example)
	text, err := os.ReadFile(example)
	if err != nil || !strings.Contains(string(text), "// A rule picks elements") || !strings.Contains(string(text), `"annex-e/basic:2026d"`) {
		t.Fatalf("the example: %v\n%s", err, text)
	}
	if got := r.run("profile", "validate", "lab1", "--document", example); got.code != 0 {
		t.Errorf("the example must be a valid document: %+v", got)
	}
	if got := r.run("profile", "create", "lab1", "research", "--document", example); got.code != 0 {
		t.Errorf("a document with comments must be stored: %+v", got)
	}
	if got := r.run("profile", "export", "--example"); got.code != 0 || !strings.HasPrefix(got.stdout, "{\n  // ") {
		t.Errorf("the example on standard output: %+v", got)
	}
	if got := r.run("profile", "export", "lab1"); got.code != 2 {
		t.Errorf("export with a name missing: %+v", got)
	}

	if runtime.GOOS == "windows" {
		t.Skip("the test's editor is a shell script")
	}
	seen := filepath.Join(dir, "seen.json")
	editor := filepath.Join(dir, "editor.sh")
	if err := os.WriteFile(editor, []byte("#!/bin/sh\ncp \"$1\" "+seen+"\n"), 0o700); err != nil { // #nosec G306 -- the test's editor must run.
		t.Fatal(err)
	}
	env := map[string]string{"EDITOR": editor}
	for k, v := range r.env {
		env[k] = v
	}
	got = typed(env, "", "profile", "edit", "lab1", "research")
	opened, _ := os.ReadFile(seen)
	if got.code != 0 || !strings.Contains(string(opened), "// A rule picks elements") || !strings.Contains(got.stderr, "unchanged") {
		t.Errorf("a profile with no rules opens on the template and stores nothing when it is left: %+v\n%s", got, opened)
	}
}
