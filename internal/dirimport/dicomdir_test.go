// SPDX-License-Identifier: Apache-2.0

package dirimport

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/fileset"

	"github.com/amrshadid/nopacs/internal/core/importpath"
	"github.com/amrshadid/nopacs/internal/dicomdir"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// mediaReceiver is the import receiver of a file-set: the dicomdir layout and
// the default naming rule.
func mediaReceiver() tenant.Receiver {
	return tenant.Receiver{Name: "media-import", Type: tenant.ReceiverImport, Enabled: true, Storage: "main",
		QuietPeriod: testReceiver().QuietPeriod, MaxOpenTime: testReceiver().MaxOpenTime, MaxFileBytes: 1 << 20,
		Import: tenant.ImportReceiver{Root: "old", Layout: importpath.DICOMDIR}}
}

// mediaEnv is an env with the file-set receiver, and the disc's folder.
func mediaEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t, "")
	if _, err := e.store.CreateReceiver(e.ctx, mediaReceiver(), e.clock.Now(), e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	return e
}

// mediaJob asks for the import of the folder disc with the file-set receiver.
func (e *env) mediaJob(path string) tenant.Job {
	e.t.Helper()
	j, err := e.store.CreateImportJob(e.ctx, tenant.NewImportJob{ID: "job" + strconv.FormatInt(e.seq.Add(1), 10) + "med",
		Receiver: "media-import", Path: path, FailuresKept: tenant.MinFailuresKept, Created: e.clock.Now()}, e.audit(), nil)
	if err != nil {
		e.t.Fatal(err)
	}
	return j
}

// discFile is a file of the test disc: the File ID its record gives, the
// corpus file whose header the record is made from, and where the file is on
// the disc ("" for a record whose file is not there).
type discFile struct {
	id     []string
	corpus string
	onDisc string
}

// writeDisc writes a file-set under e.tree/disc: each file at its place, the
// DICOMDIR made by go-dicom from the files' headers (allowing the File IDs
// of records the disc does not hold or breaks the rules), and returns the
// DICOMDIR's bytes.
func (e *env) writeDisc(files []discFile, indexName string) []byte {
	e.t.Helper()
	b := fileset.NewBuilder(fileset.DICOMDIROptions{FileSetID: "TESTDISC", AllowNonConformantFileIDs: true})
	for _, f := range files {
		full, err := os.ReadFile(filepath.Join(corpusDir, f.corpus)) // #nosec G304 -- a test's own file names.
		if err != nil {
			e.t.Fatal(err)
		}
		df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(full)), filereader.ReadOptions{SkipBulkData: true})
		if err != nil {
			e.t.Fatal(err)
		}
		if err := b.Add(f.id, df.GetDataset()); err != nil {
			e.t.Fatal(err)
		}
		if f.onDisc != "" {
			dst := filepath.Join(e.tree, "disc", filepath.FromSlash(f.onDisc))
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				e.t.Fatal(err)
			}
			if err := os.WriteFile(dst, full, 0o600); err != nil { // #nosec G703 -- a test's own paths.
				e.t.Fatal(err)
			}
		}
	}
	index, err := b.Bytes()
	if err != nil {
		e.t.Fatal(err)
	}
	if indexName != "" {
		if err := os.MkdirAll(filepath.Join(e.tree, "disc"), 0o700); err != nil {
			e.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(e.tree, "disc", indexName), index, 0o600); err != nil { // #nosec G703 -- a test's own paths.
			e.t.Fatal(err)
		}
	}
	return index
}

// TestADicomdirImportHandsInTheNamedFilesAndNothingElse guards the dicomdir
// layout end to end: a disc written the way real ones are (lowercase names,
// an ISO 9660 version suffix, a file no record names, a record whose file is
// not on the disc, a record whose File ID breaks the rules) hands in exactly
// the files its in-use leaf records name, archives each, and skips the rest
// with the contract's code for it, in the walk's order. Without the layout's
// walk every file under the path would be handed in, the unnamed one too.
func TestADicomdirImportHandsInTheNamedFilesAndNothingElse(t *testing.T) {
	e := mediaEnv(t)
	e.writeDisc([]discFile{
		{id: []string{"DICOM", "P0000001", "S0000001", "R0000001", "I0000001"}, corpus: "ct2n-6293.dcm", onDisc: "dicom/p0000001/s0000001/r0000001/i0000001"},
		{id: []string{"DICOM", "P0000001", "S0000001", "R0000001", "I0000002"}, corpus: "ct2n-6924.dcm", onDisc: "dicom/p0000001/s0000001/r0000001/i0000002;1"},
		{id: []string{"DICOM", "P0000001", "S0000002", "R0000001", "I0000001"}, corpus: "MR_small.dcm", onDisc: "dicom/p0000001/s0000002/r0000001/I0000001."},
		{id: []string{"DICOM", "P0000001", "S0000002", "R0000002", "I0000001"}, corpus: "SC_rgb_rle_2frame.dcm", onDisc: "dicom/p0000001/s0000002/R0000002/I0000001"},
		{id: []string{"DICOM", "P0000001", "S0000002", "R0000002", "I0000099"}, corpus: "rtplan.dcm"},
		{id: []string{"toolongcomponent", "x"}, corpus: "CT_small.dcm"},
	}, "dicomdir")
	for p, corpus := range map[string]string{"EXTRA/I0000009": "liver_1frame.dcm"} {
		e.writeFiles(map[string]string{"disc/" + p: corpus})
	}
	if err := os.WriteFile(filepath.Join(e.tree, "disc", "AUTORUN.INF"), []byte("[autorun]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := treeSums(t, e.tree)
	j := e.mediaJob("disc")
	s := e.start(e.config())
	ended := e.waitEnded(s, j.ID, importBound)
	c := ended.Import.Counts
	if msg := c.Reconcile(); msg != "" {
		t.Errorf("the counts do not reconcile: %s: %+v", msg, c)
	}
	if ended.State != tenant.JobPartial {
		t.Errorf("job %s (%q), want partial: a record names a file the disc lacks", ended.State, ended.Reason)
	}
	if c.HandedIn != 4 || c.Archived != 4 || c.Found != 8 {
		t.Errorf("counts %+v, want 4 handed in and archived of 8 entries", c)
		e.logFailedFiles(j.ID)
	}
	wantSkipped := map[tenant.ImportSkipCode]int64{tenant.SkipMissingFile: 1, tenant.SkipBadFileID: 1, tenant.SkipNotInDICOMDIR: 2}
	if !maps.Equal(c.Skipped, wantSkipped) {
		t.Errorf("skipped %v, want %v", c.Skipped, wantSkipped)
	}
	// A bad File ID and the files no record names share one row of their
	// folder, which each is counted in; a missing file has a row of its own.
	want := map[string]tenant.ImportSkipCode{
		"disc/DICOM/P0000001/S0000002/R0000002/I0000099": tenant.SkipMissingFile,
		"disc/EXTRA": tenant.SkipNotInDICOMDIR,
		"disc":       tenant.SkipNotInDICOMDIR,
	}
	got := e.listedSkips(j.ID)
	// "disc" holds the first of the bad File ID and the unnamed AUTORUN.INF;
	// its row keeps the code of the one recorded first.
	if got["disc"] != tenant.SkipBadFileID && got["disc"] != tenant.SkipNotInDICOMDIR {
		t.Errorf("the row of disc is %q, want bad_file_id or not_in_dicomdir", got["disc"])
	}
	delete(got, "disc")
	delete(want, "disc")
	if !maps.Equal(got, want) {
		t.Errorf("listed skips %v, want %v", got, want)
	}
	if after := treeSums(t, e.tree); !maps.Equal(before, after) {
		t.Errorf("the disc changed under the import")
	}
	if twice := e.sink.twice(); len(twice) > 0 {
		t.Errorf("files handed in more than once: %v", twice)
	}
}

// TestADicomdirThatCannotBeReadFailsTheJobBeforeAnyFile guards the failure of
// an unreadable index: a file that is not a DICOMDIR, and a folder without
// one, fail the job with the reason "dicomdir unreadable" and hand in no
// file, the files of the disc included. Without the check the layout would
// have nothing to name and would hand in nothing, ending the job done.
func TestADicomdirThatCannotBeReadFailsTheJobBeforeAnyFile(t *testing.T) {
	for name, index := range map[string][]byte{"text": []byte("not a DICOMDIR\n"), "absent": nil, "cut": nil} {
		t.Run(name, func(t *testing.T) {
			e := mediaEnv(t)
			whole := e.writeDisc([]discFile{
				{id: []string{"DICOM", "P0000001", "S0000001", "R0000001", "I0000001"}, corpus: "ct2n-6293.dcm", onDisc: "DICOM/P0000001/S0000001/R0000001/I0000001"},
			}, "")
			switch name {
			case "text":
				writeIndex(t, e, index)
			case "cut":
				writeIndex(t, e, whole[:len(whole)/2])
			}
			j := e.mediaJob("disc")
			s := e.start(e.config())
			ended := e.waitEnded(s, j.ID, importBound)
			if ended.State != tenant.JobFailed || ended.Reason != tenant.ImportReasonDICOMDIRUnreadable {
				t.Fatalf("job %s (%q), want failed with %q", ended.State, ended.Reason, tenant.ImportReasonDICOMDIRUnreadable)
			}
			c := ended.Import.Counts
			if c.HandedIn != 0 || c.Skipped[tenant.SkipDICOMDIRUnreadable] != 1 {
				t.Errorf("counts %+v, want nothing handed in and one dicomdir_unreadable", c)
			}
		})
	}
}

// writeIndex writes the DICOMDIR of the test disc.
func writeIndex(t *testing.T, e *env, b []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.tree, "disc", "DICOMDIR"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestAFileIDThatClimbsOutOfTheRootIsRefusedAndNothingOutsideIsOpened guards
// the hostile File ID: a record naming "../.." is skipped as bad_file_id, a
// file the record would reach is never handed in, and the sibling of the
// disc that it points at stays unread. The record is made with a same-length
// placeholder that the test then patches in the DICOMDIR's bytes, since no
// writer will write it.
func TestAFileIDThatClimbsOutOfTheRootIsRefusedAndNothingOutsideIsOpened(t *testing.T) {
	e := mediaEnv(t)
	index := e.writeDisc([]discFile{
		{id: []string{"DICOM", "P0000001", "S0000001", "R0000001", "I0000001"}, corpus: "ct2n-6293.dcm", onDisc: "DICOM/P0000001/S0000001/R0000001/I0000001"},
		{id: []string{"ZZ", "ZZ", "SECRET"}, corpus: "MR_small.dcm"},
	}, "")
	patched := bytes.Replace(index, []byte(`ZZ\ZZ\SECRET`), []byte(`..\..\SECRET`), 1)
	if bytes.Equal(index, patched) {
		t.Fatal("the placeholder File ID is not in the DICOMDIR's bytes")
	}
	writeIndex(t, e, patched)
	e.writeFiles(map[string]string{"SECRET": "MR_small.dcm"}) //nolint:gosec // G101: the name of a file outside the root the test plants, not a credential.
	j := e.mediaJob("disc")
	s := e.start(e.config())
	ended := e.waitEnded(s, j.ID, importBound)
	c := ended.Import.Counts
	if c.HandedIn != 1 || c.Skipped[tenant.SkipBadFileID] != 1 {
		t.Errorf("counts %+v, want one file handed in and one bad_file_id", c)
	}
	e.sink.mu.Lock()
	defer e.sink.mu.Unlock()
	for p := range e.sink.taken {
		if p != "disc/DICOM/P0000001/S0000001/R0000001/I0000001" {
			t.Errorf("a file was handed in that no valid record names: %q", p)
		}
	}
}

// TestFindingTheIndexAndReadingFileIDs guards how a disc's names are matched
// to File IDs: the DICOMDIR is found in any case and with an ISO 9660
// version suffix or trailing dot, and a File ID component matches a name
// without regard to case, the exact name winning when two spell alike.
func TestFindingTheIndexAndReadingFileIDs(t *testing.T) {
	if got := dicomdir.FindIndex([]string{"AUTORUN.INF", "dicomdir;1"}); got != "dicomdir;1" {
		t.Errorf("dicomdir.FindIndex = %q, want dicomdir;1", got)
	}
	if got := dicomdir.FindIndex([]string{"DICOM", "readme"}); got != "" {
		t.Errorf("dicomdir.FindIndex = %q, want none", got)
	}
	for in, want := range map[string]string{"i0000001;1": "I0000001", "I0000001.": "I0000001", "x.dcm;12": "X.DCM", "a;b": "A;B", ";1": ";1"} {
		if got := dicomdir.NormalName(in); got != want {
			t.Errorf("dicomdir.NormalName(%q) = %q, want %q", in, got, want)
		}
	}
	d := &listedDir{byName: map[string]string{"I1": "i1;1", "I2": "I2"}, exact: map[string]bool{"i1;1": true, "I2": true, "i2": true}}
	if n, ok := d.pick("I2"); !ok || n != "I2" {
		t.Errorf("pick(I2) = %q %v, want the exact name", n, ok)
	}
	if n, ok := d.pick("I1"); !ok || n != "i1;1" {
		t.Errorf("pick(I1) = %q %v, want i1;1", n, ok)
	}
	if _, ok := d.pick("I3"); ok {
		t.Error("pick(I3) found a name on a disc that has none")
	}
}
