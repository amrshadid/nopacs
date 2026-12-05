// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/cli"
)

// editorRig makes an editor for "profile edit": a shell script that, on its
// Nth run, writes the Nth of steps over the file it is given, and leaves the
// file as it is past the last step. It returns the rig's environment with
// EDITOR set to it, and points the temporary directory at one of the test's
// own so the edited files can be counted.
func editorRig(t *testing.T, r *rig, steps ...string) (env map[string]string, tmp string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the test's editor is a shell script")
	}
	dir := t.TempDir()
	for i, s := range steps {
		writeFile(t, dir, "step"+string(rune('1'+i))+".json", s)
	}
	script := "#!/bin/sh\nn=$(cat " + dir + "/count 2>/dev/null || echo 0)\nn=$((n+1))\necho $n > " + dir + "/count\n" +
		"if [ -f " + dir + "/step$n.json ]; then cat " + dir + "/step$n.json > \"$1\"; fi\n"
	editor := filepath.Join(dir, "editor.sh")
	if err := os.WriteFile(editor, []byte(script), 0o700); err != nil { // #nosec G306 -- the test's editor must run.
		t.Fatal(err)
	}
	tmp = t.TempDir()
	t.Setenv("TMPDIR", tmp)
	env = map[string]string{}
	for k, v := range r.env {
		env[k] = v
	}
	env["EDITOR"] = editor
	return env, tmp
}

// editedFiles lists the files "profile edit" left in dir: the files in each
// directory it made, and the directory itself when it is empty, so a directory
// left behind is counted as well.
func editedFiles(t *testing.T, dir string) []string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(dir, "nopacs-profile-*"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range dirs {
		inside, err := os.ReadDir(d)
		if err != nil || len(inside) == 0 {
			got = append(got, d)
			continue
		}
		for _, f := range inside {
			got = append(got, filepath.Join(d, f.Name()))
		}
	}
	return got
}

// TestProfileEditStoresTheNextVersion guards the edit's flow on a terminal:
// the latest document is opened in the editor, a document with a problem
// lists it and the editor opens again on what was written, the valid one is
// compared line by line with the version it came from, and stored on
// confirmation with the note asked for, as the next version only if the
// version read is still the latest; the edited file is removed after.
func TestProfileEditStoresTheNextVersion(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("profile", "create", "lab1", "research", "--document", writeFile(t, t.TempDir(), "basic.json", basicJSON), "--note", "first")
	env, tmp := editorRig(t, r, `{"bases": ["annex-e/basic:2026d", "annex-e/nothing:2026d"]}`, keepStudyIDJSON)

	res := typed(env, "\ny\nkeep the study id\n", "profile", "edit", "lab1", "research")
	if res.code != 0 {
		t.Fatalf("profile edit: %+v", res)
	}
	for _, want := range []string{"bases[2]", "the document has 1 problem(s)", "Open the editor again? [Y/n]", "Store this as version 2 of research? [y/N]", "Note (why this version is made):"} {
		if !strings.Contains(res.stderr, want) {
			t.Errorf("standard error lacks %q:\n%s", want, res.stderr)
		}
	}
	for _, want := range []string{"Changes from research@1:\n@@ line ", "+ ", `"keep-study-id"`, "Version:        2\n", "Note:           keep the study id\n"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("standard output lacks %q:\n%s", want, res.stdout)
		}
	}
	got, _ := r.fake.LastRequest(nopacsv1connect.ProfileServiceCreateProfileVersionProcedure).(*v1.CreateProfileVersionRequest)
	if got.GetExpectedLatestVersion() != 1 || got.GetNote() != "keep the study id" || len(got.GetDocument().GetRules()) != 1 {
		t.Errorf("the version stored: %v", got)
	}
	if left := editedFiles(t, tmp); len(left) != 0 {
		t.Errorf("the edited file was left behind: %v", left)
	}
}

// TestProfileEditStoresNothingUnasked guards what stores nothing: a
// document saved unchanged (and its file removed), an edit declined (its
// file kept and named, holding what was written), no terminal without --yes
// and --note, and no editor named. Without a terminal, --yes and --note
// store the version.
func TestProfileEditStoresNothingUnasked(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("profile", "create", "lab1", "research", "--document", writeFile(t, t.TempDir(), "basic.json", basicJSON), "--note", "first")

	env, tmp := editorRig(t, r)
	if res := typed(env, "", "profile", "edit", "lab1", "research"); res.code != 0 || !strings.Contains(res.stderr, "the document is unchanged; no version was made") {
		t.Errorf("an unchanged document: %+v", res)
	}
	if left := editedFiles(t, tmp); len(left) != 0 {
		t.Errorf("an unchanged edit left %v", left)
	}

	env, tmp = editorRig(t, r, keepStudyIDJSON)
	res := typed(env, "n\n", "profile", "edit", "lab1", "research")
	left := editedFiles(t, tmp)
	if res.code != 2 || !strings.Contains(res.stderr, "nothing was stored; the edited document is kept in ") || len(left) != 1 {
		t.Fatalf("a declined edit: %+v, files %v", res, left)
	}
	if b, err := os.ReadFile(left[0]); err != nil || string(b) != keepStudyIDJSON {
		t.Errorf("the kept file holds %q (%v)", b, err)
	}

	if res := runWith(env, "profile", "edit", "lab1", "research"); res.code != 2 || !strings.Contains(res.stderr, "give --yes and --note") {
		t.Errorf("no terminal: %+v", res)
	}
	delete(env, "EDITOR")
	if res := typed(env, "", "profile", "edit", "lab1", "research"); res.code != 5 || !strings.Contains(res.stderr, "set VISUAL or EDITOR") {
		t.Errorf("no editor: %+v", res)
	}

	env, _ = editorRig(t, r, keepStudyIDJSON)
	if res := runWith(env, "profile", "edit", "lab1", "research", "--yes", "--note", "scripted"); res.code != 0 || !strings.Contains(res.stdout, "Version:        2\n") {
		t.Errorf("no terminal with --yes and --note: %+v", res)
	}
}

// TestProfileEditLeavesNoCopyUnseen guards what the edit keeps: a document
// whose spaces, line breaks and key order alone changed is unchanged (the
// same document, formatted again) and stores nothing; a check the server
// cannot answer keeps the edited file and names it, with the failure's exit
// code, so an unreachable server costs no edit; and an
// answer piped to the command never reaches the editor, which is given a
// standard input only when it is a terminal.
func TestProfileEditLeavesNoCopyUnseen(t *testing.T) {
	// Two rigs, made before an editor rig moves the temporary directory
	// (where a rig's socket lies) somewhere longer: the second has no
	// failure injected.
	var rigs [2]*rig
	for i := range rigs {
		rigs[i] = newRig(t)
		rigs[i].must("tenant", "create", "lab1")
		rigs[i].must("profile", "create", "lab1", "research", "--document", writeFile(t, t.TempDir(), "basic.json", basicJSON), "--note", "first")
	}
	r := rigs[0]

	env, tmp := editorRig(t, r, "{\r\n    \"bases\" :   [ \"annex-e/basic:2026d\" ]\r\n}\r\n\r\n")
	if res := typed(env, "", "profile", "edit", "lab1", "research"); res.code != 0 || !strings.Contains(res.stderr, "the document is unchanged; no version was made") {
		t.Errorf("a document only formatted again: %+v", res)
	}
	if left := editedFiles(t, tmp); len(left) != 0 {
		t.Errorf("a document only formatted again left %v", left)
	}

	r.fake.FailWith(nopacsv1connect.ProfileServiceValidateProfileProcedure, connect.CodeUnavailable, "the server is restarting")
	env, tmp = editorRig(t, r, keepStudyIDJSON)
	if res := typed(env, "y\nnote\n", "profile", "edit", "lab1", "research"); res.code != 9 || !strings.Contains(res.stderr, "nothing was stored; your edit is kept in ") {
		t.Errorf("a check the server could not answer: %+v", res)
	}
	if left := editedFiles(t, tmp); len(left) != 1 {
		t.Errorf("a check the server could not answer left %v, want the edited file", left)
	} else if b, err := os.ReadFile(left[0]); err != nil || !strings.Contains(string(b), "keep-study-id") {
		t.Errorf("the kept file holds %q (%v)", b, err)
	}

	env, _ = editorRig(t, rigs[1], keepStudyIDJSON)
	seen := filepath.Join(t.TempDir(), "seen")
	script := "#!/bin/sh\ncat > " + seen + "\ncat " + filepath.Join(filepath.Dir(env["EDITOR"]), "step1.json") + " > \"$1\"\n"
	if err := os.WriteFile(env["EDITOR"], []byte(script), 0o700); err != nil { // #nosec G306 -- the test's editor must run.
		t.Fatal(err)
	}
	in, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString("answers for the command\n")
	_ = w.Close()
	defer func() { _ = in.Close() }()
	var stdout, stderr strings.Builder
	code := cli.Run(t.Context(), []string{"profile", "edit", "lab1", "research", "--yes", "--note", "piped"}, cli.Env{
		Stdout: &stdout, Stderr: &stderr, Stdin: in, Getenv: func(k string) string { return env[k] },
		Now: func() time.Time { return fixedNow }, Location: zone,
	})
	if b, _ := os.ReadFile(seen); code != 0 || len(b) != 0 {
		t.Errorf("piped answers: exit %d, the editor read %q from standard input\n%s", code, b, stderr.String())
	}
}
