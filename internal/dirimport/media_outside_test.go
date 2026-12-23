// SPDX-License-Identifier: Apache-2.0

package dirimport

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// The variables of the file-set import's outside check, listed in
// docs/develop/testing.md: dcmtk's directory (dcmmkdir and dcmdump) and
// pydicom's test_files directory, whose dicomdirtests holds DICOMDIRs made by
// dcmmkdir and variants of it.
const (
	dcmtkEnv  = "NOPACS_DCMTK"
	corpusEnv = "NOPACS_PYDICOM_CORPUS"
)

// dcmtkTool runs one of dcmtk's programs in dir, or skips the test without
// dcmtk's directory.
func dcmtkTool(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	d := os.Getenv(dcmtkEnv)
	if d == "" {
		testkit.NoDcmtk(t, dcmtkEnv+" is not set; `make check-media` runs this check with dcmtk and pydicom's corpus")
	}
	cmd := exec.Command(filepath.Join(d, name), args...) // #nosec G204 G702 -- dcmtk's directory is the operator's own.
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return string(out)
}

// fileIDsOf is how many file IDs dcmtk's dcmdump reads from a DICOMDIR.
func fileIDsOf(t *testing.T, index string) int {
	t.Helper()
	return strings.Count(dcmtkTool(t, filepath.Dir(index), "dcmdump", "+P", "ReferencedFileID", filepath.Base(index)), "(0004,1500)")
}

// copyTree copies the files under src to dst, leaving out the names skip lists
// at the top.
func copyTree(t *testing.T, src, dst string, skip func(name string) bool) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error { // #nosec G703 -- the operator's corpus and the test's own directory.
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "." {
			return nil
		}
		if skip(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		in, err := os.Open(p) // #nosec G304 G122 -- a public corpus the operator names.
		if err != nil {
			return err
		}
		defer func() { _ = in.Close() }()
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) // #nosec G304 -- under the test's temporary directory.
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			return err
		}
		return out.Close()
	})
	if err != nil {
		t.Fatal(err)
	}
}

// importDisc imports the folder disc of e as a file-set and returns the ended
// job's counts.
func importDisc(t *testing.T, e *env) tenant.ImportCounts {
	t.Helper()
	j := e.mediaJob("disc")
	ended := e.waitEnded(e.start(e.config()), j.ID, importBound)
	if msg := ended.Import.Counts.Reconcile(); msg != "" {
		t.Errorf("the counts do not reconcile: %s: %+v", msg, ended.Import.Counts)
	}
	return ended.Import.Counts
}

// TestFileSetsMadeByOutsideToolsImport guards the layout against file-sets
// that nopacs did not write: one made by dcmtk's dcmmkdir from corpus files is
// imported whole, and so are pydicom's dicomdirtests (a DICOMDIR made by
// dcmmkdir over 31 images in three patients' folders) with the index as
// dcmmkdir wrote it and with its variants whose offsets are left out, whose
// records are reordered, that are written in implicit or big-endian syntax or
// whose patient records are of an invalid type (which pydicom refuses and
// whose tree links only one file); each hands in as many files as dcmdump
// reads file IDs from the index and archives them all. Without the records
// the tree does not reach, the last variant would hand in one file and skip
// the other thirty as not in the DICOMDIR.
func TestFileSetsMadeByOutsideToolsImport(t *testing.T) {
	corpus := os.Getenv(corpusEnv)
	if corpus == "" {
		t.Skip(corpusEnv + " is not set; `make check-media` runs this check")
	}
	tests := filepath.Join(corpus, "dicomdirtests")
	t.Run("a file-set made by dcmmkdir", func(t *testing.T) {
		e := mediaEnv(t)
		disc := filepath.Join(e.tree, "disc")
		files := map[string]string{"DICOM/P1/S1/I0000001": "ct2n-6293.dcm", "DICOM/P1/S1/I0000002": "ct2n-6924.dcm", "DICOM/P2/S1/I0000001": "MR_small.dcm", "DICOM/P2/S2/I0000001": "liver_1frame.dcm"}
		for p, c := range files {
			e.writeFiles(map[string]string{"disc/" + p: c})
		}
		ids := make([]string, 0, len(files))
		for p := range files {
			ids = append(ids, p)
		}
		dcmtkTool(t, disc, "dcmmkdir", append([]string{"+id", ".", "+D", "DICOMDIR", "+F", "OUTSIDE", "-Pgp", "-W"}, ids...)...)
		want := fileIDsOf(t, filepath.Join(disc, "DICOMDIR"))
		c := importDisc(t, e)
		if want != len(files) || c.HandedIn != int64(want) || c.Archived != int64(want) || len(c.Skipped) != 0 {
			t.Errorf("dcmdump reads %d file IDs of %d files; counts %+v, want every file handed in and archived with no skip", want, len(files), c)
		}
	})
	for _, variant := range []string{"DICOMDIR", "DICOMDIR-nooffset", "DICOMDIR-reordered", "DICOMDIR-nopatient", "DICOMDIR-implicit", "DICOMDIR-bigEnd"} {
		t.Run("pydicom's dicomdirtests "+variant, func(t *testing.T) {
			if _, err := os.Stat(filepath.Join(tests, variant)); err != nil { // #nosec G703 -- a name of the test's own list under the operator's corpus.
				t.Skip(err.Error())
			}
			e := mediaEnv(t)
			disc := filepath.Join(e.tree, "disc")
			copyTree(t, tests, disc, func(name string) bool {
				return strings.HasPrefix(name, "DICOMDIR") || name == "README.txt" || strings.HasPrefix(name, "TINY_ALPHA")
			})
			in, err := os.ReadFile(filepath.Join(tests, variant)) // #nosec G304 G703 -- a public corpus the operator names.
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(disc, "DICOMDIR"), in, 0o600); err != nil { // #nosec G703 -- under the test's temporary directory.
				t.Fatal(err)
			}
			want := fileIDsOf(t, filepath.Join(disc, "DICOMDIR"))
			c := importDisc(t, e)
			if want == 0 || c.HandedIn != int64(want) || c.Skipped[tenant.SkipMissingFile] != 0 || c.Skipped[tenant.SkipBadFileID] != 0 {
				t.Errorf("dcmdump reads %d file IDs; counts %+v, want each handed in with no missing file or bad file ID", want, c)
			}
			if c.Archived+c.Skipped[tenant.SkipNotInDICOMDIR] == 0 {
				t.Errorf("nothing was archived: %+v", c)
			}
			t.Logf("%s: %d file IDs; handed in %d, archived %d, skipped %v", variant, want, c.HandedIn, c.Archived, c.Skipped)
		})
	}
}
