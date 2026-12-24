// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// TestSafeComponent guards the rules of versions 1 to 3 with the hard cases:
// Windows reserved characters and device names (superscript forms and with an
// extension), trailing dots and spaces, controls, separators, dot names,
// empty, non-ASCII, and the length cut. A package stored under one of those
// versions is made again with them, so no expected value may ever change.
func TestSafeComponent(t *testing.T) {
	tests := []struct{ in, want string }{
		{"", "_"},
		{".", "_"},
		{"..", "__"},
		{"...", "___"},
		{"a.", "a_"},
		{"a. ", "a._"},
		{"a b", "a_b"},
		{"a/b", "a_b"},
		{`a\b`, "a_b"},
		{"../../etc/passwd", ".._.._etc_passwd"},
		{"a:b*c?d\"e<f>g|h", "a_b_c_d_e_f_g_h"},
		{"tab\there\x00nul\x1f", "tab_here_nul_"},
		{"CON", "_CON"},
		{"con", "_con"},
		{"Nul.txt", "_Nul.txt"},
		{"AUX.tar.gz", "_AUX.tar.gz"},
		{"COM1", "_COM1"},
		{"lpt9.dcm", "_lpt9.dcm"},
		{"COM\u00b9", "_COM_"},
		{"LPT\u00b2.dcm", "_LPT_.dcm"},
		{"CON ", "_CON_"},
		{"COM10", "COM10"},
		{"CONSOLE", "CONSOLE"},
		{"xCON", "xCON"},
		{"Müller^Jörg", "M_ller_J_rg"},
		{"日本", "__"},
		{"e\u0301", "e_"}, // decomposed é: the same result as for a composed one
		{"\u00e9", "_"},
		{"1.2.840.10008.5.1.4.1.1.2", "1.2.840.10008.5.1.4.1.1.2"},
		{".hidden", ".hidden"},
		{strings.Repeat("a", 150), strings.Repeat("a", 100)},
		{strings.Repeat("é", 150), strings.Repeat("_", 100)},
		{strings.Repeat("a", 99) + ".b", strings.Repeat("a", 98) + ".b"}, // the extension survives the cut
		{strings.Repeat("a", 150) + ".dcm", strings.Repeat("a", 96) + ".dcm"},
		{strings.Repeat("a", 100) + ".", strings.Repeat("a", 100)},
	}
	for _, v := range []PathRules{1, 2, 3} {
		for _, tc := range tests {
			got := v.Component(tc.in)
			if got != tc.want {
				t.Errorf("version %d: Component(%q) = %q, want %q", v, tc.in, got, tc.want)
			}
			if again := v.Component(got); again != got && !isDevice(got) {
				t.Errorf("version %d: not idempotent: %q -> %q -> %q", v, tc.in, got, again)
			}
		}
	}
}

// TestSafePath guards the joined path: each component is made safe, a long path
// is shortened to the limit from its longest component with the extension
// kept, and a path that cannot fit is an error.
func TestSafePath(t *testing.T) {
	got, err := SafePath("Pat ient", "1.2.3", "CON", "IM:1.dcm")
	if err != nil || got != "Pat_ient/1.2.3/_CON/IM_1.dcm" {
		t.Fatalf("%q %v", got, err)
	}
	long := strings.Repeat("a", 100)
	got, err = SafePath(long, long, long+".dcm")
	if err != nil || len(got) != MaxPathLen || !strings.HasSuffix(got, ".dcm") || strings.Contains(got, "//") {
		t.Fatalf("len %d %q %v", len(got), got, err)
	}
	if again, _ := SafePath(long, long, long+".dcm"); again != got {
		t.Fatal("shortening is not deterministic")
	}
	comps := make([]string, 130)
	for i := range comps {
		comps[i] = "x"
	}
	if _, err := SafePath(comps...); err == nil {
		t.Fatal("a path of 130 components in 240 bytes accepted")
	}
	if _, err := SafePath(); err == nil {
		t.Fatal("no components accepted")
	}
}

// TestUniquePaths guards collision handling: a case-insensitive file system
// sees "A.dcm" and "a.dcm" as one file and "Dir" and "dir" as one folder, so
// later spellings are renamed or folded into the first, in input order, the
// same way on every run.
func TestUniquePaths(t *testing.T) {
	in := []string{
		"Study/a.dcm",
		"study/A.dcm",
		"STUDY/b.dcm",
		"Study/a.dcm",
		"Study/a-2.dcm",
		"x/noext",
		"x/NOEXT",
		"x/.hidden",
		"x/.HIDDEN",
		strings.Repeat("a", 100) + "/" + strings.Repeat("b", 100),
		strings.Repeat("a", 100) + "/" + strings.Repeat("b", 100),
	}
	want := []string{
		"Study/a.dcm",
		"Study/A-2.dcm",
		"Study/b.dcm",
		"Study/a-3.dcm",
		"Study/a-2-2.dcm",
		"x/noext",
		"x/NOEXT-2",
		"x/.hidden",
		"x/.HIDDEN-2",
		strings.Repeat("a", 100) + "/" + strings.Repeat("b", 100),
		strings.Repeat("a", 100) + "/" + strings.Repeat("b", 98) + "-2",
	}
	for run := 0; run < 3; run++ {
		got := UniquePaths(in)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("run %d:\n got %q\nwant %q", run, got, want)
		}
	}
	// No two results are the same file on a case-insensitive file system.
	seen := map[string]bool{}
	for _, p := range UniquePaths(in) {
		if seen[strings.ToLower(p)] {
			t.Fatalf("%q collides", p)
		}
		seen[strings.ToLower(p)] = true
	}
	// Many equal names get distinct numbered paths.
	many := make([]string, 50)
	for i := range many {
		many[i] = "s/IM.dcm"
	}
	got := UniquePaths(many)
	if got[0] != "s/IM.dcm" || got[1] != "s/IM-2.dcm" || got[49] != fmt.Sprintf("s/IM-%d.dcm", 50) {
		t.Fatalf("numbering: %q %q %q", got[0], got[1], got[49])
	}
}

// TestUniquePathsResolvesAFileThatIsAnotherMembersFolder guards the pair no
// file system can extract: "x" as a file and "x/y" under it. The later member
// takes the collision suffix on the conflicting component whichever comes
// first, every later member under a renamed folder follows it, a case
// difference counts as the same name, and the result is the same on every run
// and has no name that is both a file and a folder.
func TestUniquePathsResolvesAFileThatIsAnotherMembersFolder(t *testing.T) {
	in := []string{
		"s/x",       // a file first ...
		"s/x/y.dcm", // ... then its folder: the folder is renamed
		"s/X/z.dcm", // the same folder in another case follows the rename
		"s/x-2",     // a file already named like the rename: the folder skips to -3 next time
		"t/d/a.dcm", // a folder first ...
		"t/d",       // ... then a file of its name: the file is renamed
		"t/D",       // and again, in another case
		"u/q.dcm/k", // a folder named like a file with an extension
		"u/q.dcm",
	}
	want := []string{
		"s/x",
		"s/x-2/y.dcm",
		"s/x-2/z.dcm",
		"s/x-2-2",
		"t/d/a.dcm",
		"t/d-2",
		"t/D-3",
		"u/q.dcm/k",
		"u/q-2.dcm",
	}
	for run := 0; run < 3; run++ {
		got := UniquePaths(in)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("run %d:\n got %q\nwant %q", run, got, want)
		}
	}
	files, dirs := map[string]bool{}, map[string]bool{}
	for _, p := range UniquePaths(in) {
		parts := strings.Split(strings.ToLower(p), "/")
		for i := 1; i < len(parts); i++ {
			dirs[strings.Join(parts[:i], "/")] = true
		}
		files[strings.Join(parts, "/")] = true
	}
	for f := range files {
		if dirs[f] {
			t.Errorf("%q is both a file and a folder", f)
		}
	}
}

// TestUniquePathsKeepsARenamedFolderWithinTheBound guards the whole path
// when a folder takes the collision suffix: a path already at MaxPathLen
// whose folder is renamed stays within it, and so does a later member under
// the renamed folder, whose file name is shortened instead.
func TestUniquePathsKeepsARenamedFolderWithinTheBound(t *testing.T) {
	// A folder short enough to grow, under which a folder and a file name
	// fill the path to 240 bytes.
	folder, inner := strings.Repeat("f", 50), strings.Repeat("g", 100)
	file := strings.Repeat("a", MaxPathLen-len("s/"+folder+"/"+inner+"/")-len(".dcm")) + ".dcm"
	in := []string{
		"s/" + folder,                                 // a file first ...
		"s/" + folder + "/" + inner + "/" + file,      // ... then its folder, at the bound
		"s/" + folder + "/" + inner + "/b" + file[1:], // a later member under it, also at the bound
	}
	for _, p := range in {
		if len(p) > MaxPathLen {
			t.Fatalf("an input of %d bytes", len(p))
		}
	}
	got := UniquePaths(in)
	for i, p := range got {
		if len(p) > MaxPathLen {
			t.Errorf("path %d is %d bytes, past %d: %q", i, len(p), MaxPathLen, p)
		}
	}
	if got[0] != in[0] || !strings.HasSuffix(strings.Split(got[1], "/")[1], "-2") || strings.Split(got[1], "/")[1] != strings.Split(got[2], "/")[1] {
		t.Errorf("got %q, want the file unchanged and both members under one renamed folder", got)
	}
	if !strings.HasSuffix(got[1], ".dcm") || !strings.HasSuffix(got[2], ".dcm") || got[1] == got[2] {
		t.Errorf("got %q, want two distinct names that keep their extension", got)
	}

	// A short path renames the folder with room to spare; a later member
	// under it, at the bound before the rename, has its file name shortened.
	in = []string{"s/" + folder, "s/" + folder + "/x.dcm", "s/" + folder + "/" + inner + "/" + file}
	got = UniquePaths(in)
	if want := "s/" + folder + "-2/x.dcm"; got[1] != want {
		t.Errorf("the short path: %q, want %q", got[1], want)
	}
	if len(got[2]) > MaxPathLen || !strings.HasPrefix(got[2], "s/"+folder+"-2/"+inner+"/") || !strings.HasSuffix(got[2], ".dcm") {
		t.Errorf("the later member: %q (%d bytes), want it under the renamed folder, within %d, with its extension", got[2], len(got[2]), MaxPathLen)
	}
}
