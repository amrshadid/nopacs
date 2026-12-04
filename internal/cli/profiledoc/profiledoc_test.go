// SPDX-License-Identifier: Apache-2.0

package profiledoc_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/profiledoc"
)

// TestPrivateFileIsTheOwnersAloneAndGoesAway guards the file a document is
// edited in by the interactive program: it sits in a directory of its own
// that only its owner may enter, is readable by its owner alone, holds the
// text given, and remove takes the file and the directory away, so a text
// list's terms are never left on the machine.
func TestPrivateFileIsTheOwnersAloneAndGoesAway(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	path, remove, err := profiledoc.PrivateFile("research", []byte("{}\n"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("the file is %v, want 0600", fi.Mode().Perm())
		}
		di, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if di.Mode().Perm() != 0o700 {
			t.Errorf("the directory is %v, want 0700", di.Mode().Perm())
		}
	}
	if b, _ := os.ReadFile(path); string(b) != "{}\n" { // #nosec G304 -- the test's own file.
		t.Errorf("the file holds %q", b)
	}
	if filepath.Base(path) != "research.json" {
		t.Errorf("the file is named %s, not for its profile", filepath.Base(path))
	}
	remove()
	remove()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the directory is still there after remove: %v", err)
	}
}

// TestReadEditedRefusesPastItsBound guards the read of an edited document: a
// file within the bound is read whole, and one a byte past it is refused with
// the bound and the file named, never read whole.
func TestReadEditedRefusesPastItsBound(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "doc.json")
	if err := os.WriteFile(path, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := profiledoc.ReadEdited(path, 10); err != nil || string(b) != "0123456789" {
		t.Fatalf("within the bound: %q, %v", b, err)
	}
	_, err := profiledoc.ReadEdited(path, 9)
	if err == nil || !strings.Contains(err.Error(), "larger than 9 bytes") || !strings.Contains(err.Error(), path) {
		t.Fatalf("past the bound: %v", err)
	}
}

// TestCanonicalAndForEditing guards the forms an edit is compared in: a
// document that differs only in spaces and comments is the same canonical
// text, a text that does not parse is left as it is, and a profile of bases
// alone opens on the commented template while one with rules opens as it is.
func TestCanonicalAndForEditing(t *testing.T) {
	bare := &v1.ProfileDocument{Bases: []string{"annex-e/basic:2026d"}}
	before, shown, err := profiledoc.ForEditing(bare)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(shown), "// A rule picks elements") {
		t.Errorf("a profile of bases alone opens without the template:\n%s", shown)
	}
	if got := profiledoc.Canonical(shown); string(got) != string(before) {
		t.Errorf("the template left as it is is a change:\n%s\nwant\n%s", got, before)
	}
	if got := profiledoc.Canonical([]byte("{ not json")); string(got) != "{ not json" {
		t.Errorf("a text that does not parse was changed: %q", got)
	}
	withRule := &v1.ProfileDocument{Bases: bare.GetBases(), Rules: []*v1.ProfileRule{{Name: "keep-desc",
		Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "StudyDescription"}},
		Action:   &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}}}}
	before, shown, err = profiledoc.ForEditing(withRule)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(shown) || strings.Contains(string(shown), "//") {
		t.Errorf("a profile with rules opens on something else:\n%s", shown)
	}
	diff := profiledoc.DiffText("research", 1, profiledoc.Canonical(profiledoc.Example(nil)), before)
	if !strings.HasPrefix(diff, "Changes from research@1:\n") || !strings.Contains(diff, "+ ") || !strings.Contains(diff, "StudyDescription") {
		t.Errorf("the comparison:\n%s", diff)
	}
}

// TestProblemNamesThePlaceOfAnUnknownField guards the wording of a refused
// document: a misspelled field is named with where it was written and the
// fields that place has, and the page on profiles is named.
func TestProblemNamesThePlaceOfAnUnknownField(t *testing.T) {
	raw := []byte(`{"rules": [{"selector": {"keywrd": "StudyID"}, "action": {"keep": {}}}]}`)
	_, err := profiledoc.Parse(raw)
	if err == nil {
		t.Fatal("a misspelled field was taken")
	}
	got := profiledoc.Problem(raw, err)
	for _, want := range []string{"rules[0].selector has the fields", "keyword", profiledoc.Guide} {
		if !strings.Contains(got, want) {
			t.Errorf("the problem %q does not hold %q", got, want)
		}
	}
}
