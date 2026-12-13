// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/dicomdir"
	"github.com/amrshadid/nopacs/internal/testkit/disc"
)

// TestUploadOfAFolderWhoseDICOMDIRCannotBeReadSendsTheFolder guards a plain
// upload of a folder that holds a DICOMDIR it cannot read (not a DICOM file,
// a symbolic link, past the size bound): no disc was asked for, so the folder
// is uploaded as a folder, its DICOM file planned and the reason told on
// standard error, instead of the upload ending with exit 2. Asked for a disc
// (--tree), the same reason ends the command.
func TestUploadOfAFolderWhoseDICOMDIRCannotBeReadSendsTheFolder(t *testing.T) {
	for name, tc := range map[string]struct {
		make func(t *testing.T, path string)
		why  string
	}{
		"not a DICOMDIR": {func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte(strings.Repeat("x", 400)), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "cannot be read as one"},
		"a symbolic link": {func(t *testing.T, path string) {
			other := filepath.Join(t.TempDir(), "elsewhere")
			if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(other, path); err != nil {
				t.Skipf("no symbolic links here: %v", err)
			}
		}, "symbolic link"},
		"past the bound": {func(t *testing.T, path string) {
			f, err := os.Create(path) // #nosec G304 -- the test's own temporary directory.
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			if err := f.Truncate(dicomdir.MaxBytes + 1); err != nil {
				t.Skipf("no sparse files here: %v", err)
			}
		}, "larger than"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newArchiveRig(t)
			dir := uploadFiles(t)
			tc.make(t, filepath.Join(dir, "DICOMDIR"))
			res := r.run("upload", "lab1", dir, "--dry-run")
			if res.code == 2 || !strings.Contains(res.stdout, "1 file in 1 study") {
				t.Errorf("the plain upload: exit %d:\n%s%s", res.code, res.stdout, res.stderr)
			}
			if !strings.Contains(res.stderr, "its DICOMDIR is not read") || !strings.Contains(res.stderr, tc.why) {
				t.Errorf("the reason is not told: %s", res.stderr)
			}
			if res := r.run("upload", "lab1", dir, "--tree"); res.code != 2 || !strings.Contains(res.stderr, tc.why) {
				t.Errorf("--tree: exit %d: %s", res.code, res.stderr)
			}
		})
	}
}

// TestUploadSelectTakesOnlyTheDiscsFolder guards --select beside other
// paths: a selection uploads chosen records of one disc, so another folder
// named with it is refused with exit 2 and the reason, rather than silently
// left out; the disc's folder named twice is still one disc.
func TestUploadSelectTakesOnlyTheDiscsFolder(t *testing.T) {
	r := newArchiveRig(t)
	dir := discFolder(t)
	res := r.run("upload", "lab1", dir, uploadFiles(t), "--select", "P1", "--dry-run")
	if res.code != 2 || !strings.Contains(res.stderr, "name only the disc's own folder") {
		t.Errorf("a selection beside another folder: exit %d:\n%s%s", res.code, res.stdout, res.stderr)
	}
	res = r.run("upload", "lab1", "--dicomdir", filepath.Join(dir, "DICOMDIR"), uploadFiles(t), "--select", "P1", "--dry-run")
	if res.code != 2 || !strings.Contains(res.stderr, "name only the disc's own folder") {
		t.Errorf("a selection by --dicomdir beside another folder: exit %d:\n%s%s", res.code, res.stdout, res.stderr)
	}
	res = r.run("upload", "lab1", dir, filepath.Join(dir, "."), "--dicomdir", dir, "--select", "P1", "--dry-run")
	if res.code != 3 || !strings.Contains(res.stdout, "2 files in 1 study") {
		t.Errorf("the disc named three ways: exit %d:\n%s%s", res.code, res.stdout, res.stderr)
	}
}

// TestUploadDicomdirBesideOtherPathsSendsTheDisc guards --dicomdir with
// other paths: the disc it names is uploaded with them, not only reported,
// and a disc both named by --dicomdir and among the paths is sent once.
func TestUploadDicomdirBesideOtherPathsSendsTheDisc(t *testing.T) {
	r := newArchiveRig(t)
	dir := discFolder(t)
	res := r.run("upload", "lab1", uploadFiles(t), "--dicomdir", filepath.Join(dir, "DICOMDIR"), "--dry-run")
	if res.code != 3 || !strings.Contains(res.stdout, "5 files in") || !strings.Contains(res.stdout, "4 records") {
		t.Errorf("--dicomdir beside a folder: exit %d:\n%s%s", res.code, res.stdout, res.stderr)
	}
	res = r.run("upload", "lab1", dir, "--dicomdir", filepath.Join(dir, "DICOMDIR"), "--dry-run")
	if res.code != 3 || !strings.Contains(res.stdout, "4 files in") || strings.Contains(res.stdout, "a copy of another file") {
		t.Errorf("the disc named twice: exit %d:\n%s%s", res.code, res.stdout, res.stderr)
	}
}

// TestUploadTreeShowsNoValueThatFailsItsCheck guards the command line's tree
// against a hostile index: a Study Date that holds a name is left out and a
// Modality that is no defined term of PS3.3 C.7.3.1.1.1 shows as "other",
// while the person still sees the study's UID.
func TestUploadTreeShowsNoValueThatFailsItsCheck(t *testing.T) {
	r := newArchiveRig(t)
	dir := t.TempDir()
	disc.Make(t, dir, []disc.File{{ID: "DICOM/I0000001", Source: filepath.Join("..", "receive", "testdata", "MR_small.dcm"), Set: []disc.Value{
		{Tag: tag.New(0x0008, 0x0020), VR: dataelem.DA, Text: "DOE^JANE"},
		{Tag: tag.New(0x0008, 0x0060), VR: dataelem.CS, Text: "SMITHJOHN"},
	}}})
	for _, args := range [][]string{{"--tree"}, {"--tree", "--json"}} {
		res := r.run(append([]string{"upload", "lab1", dir}, args...)...)
		if res.code != 0 || !strings.Contains(res.stdout, "other") || !strings.Contains(res.stdout, "P1.ST1") {
			t.Errorf("%v: exit %d:\n%s%s", args, res.code, res.stdout, res.stderr)
		}
		for _, s := range []string{"DOE", "JANE", "SMITHJOHN"} {
			if strings.Contains(res.stdout, s) {
				t.Errorf("%v shows %q:\n%s", args, s, res.stdout)
			}
		}
	}
}
