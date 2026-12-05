// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// importSetup is a tenant with an import receiver, a job's worth of files and
// units for the first job the fake makes, and a DICOM receiver beside it.
func importSetup(f *fakeserver.Server) {
	addPeers(f)
	f.CreateReceiver("lab1", &v1.Receiver{Name: "old-tree", Storage: "main", Enabled: true,
		Type: &v1.Receiver_Importer{Importer: &v1.ImportReceiver{Root: "archive-a", Layout: v1.ImportLayout_IMPORT_LAYOUT_PLAIN}}})
	f.AddImportFile("lab1", "job_1", &v1.ImportFile{Path: "proj1/notes.txt", Kind: v1.ImportFileKind_IMPORT_FILE_KIND_SKIPPED,
		SkipCode: v1.ImportSkipCode_IMPORT_SKIP_CODE_NOT_PART10, Unit: "unit_1", SizeBytes: 120, Time: timestamp(-1)})
	f.AddImportFile("lab1", "job_1", &v1.ImportFile{Path: "proj1/a.dcm", Kind: v1.ImportFileKind_IMPORT_FILE_KIND_QUARANTINED,
		QuarantinedFile: "q_7", Unit: "unit_2", SizeBytes: 4096, Time: timestamp(-1)})
	f.AddImportUnit("lab1", "job_1", &v1.ImportUnit{Id: "unit_1", Folder: "", State: v1.ImportUnitState_IMPORT_UNIT_STATE_DONE,
		Counts: &v1.ImportCounts{Found: 3, HandedIn: 2, Archived: 2}})
	f.AddImportUnit("lab1", "job_1", &v1.ImportUnit{Id: "unit_2", Folder: "proj1", State: v1.ImportUnitState_IMPORT_UNIT_STATE_FAILED,
		Counts: &v1.ImportCounts{Found: 5, HandedIn: 4}, Reason: "the folder cannot be read"})
}

// TestImportStartsFromTheReceiverAndShowsFilesAndUnits guards the import flow
// at three sizes: the key on an import receiver opens a form with that
// receiver and its root chosen, the request carries the folder, the job opens
// live, and its files and units are listed with what became of each.
func TestImportStartsFromTheReceiverAndShowsFilesAndUnits(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, importSetup)
		r.key("1", "enter", "N")
		// Nodes: receivers by name, then senders; old-tree is the first row.
		r.key("enter")
		r.expect("Receiver old-tree")
		r.key("I")
		r.expect("Import files into lab1", "old-tree", "$ nopacs job import lab1 old-tree")
		r.put(lblImportPath, "proj1")
		r.submit()
		r.expect("Job job_1", "Imports", "proj1", "imports into receiver old-tree")
		var req v1.CreateJobRequest
		lastRequest(t, r, "CreateJob", &req)
		if ij := req.GetImportJob(); req.GetTenant() != "lab1" || ij.GetReceiver() != "old-tree" || ij.GetPath() != "proj1" {
			t.Errorf("the import sent is not what was chosen: %v", &req)
		}
		r.key("i")
		r.expect("Files of import job_1", "proj1/notes.txt", "proj1/a.dcm", "skipped", "q_7")
		r.key("esc", "n")
		r.expect("Units of import job_1", "(root)", "proj1", "done")
		r.key("down")
		r.expect("the folder cannot be read")
		r.key("enter")
		r.expect("Files of import job_1 in unit unit_2", "proj1/a.dcm")
		r.refuse("proj1/notes.txt")
	})
}

// TestImportCanStartFromTheJobListAndOnlyOnAnImportReceiver guards the other way
// in, the jobs list; a receiver that does not read folders is told so before
// any call.
func TestImportCanStartFromTheJobListAndOnlyOnAnImportReceiver(t *testing.T) {
	r := newRig(t, 100, 30, importSetup)
	r.key("1", "enter", "w")
	r.expect("Jobs of lab1")
	r.key("n")
	r.expect("Import files into lab1", "old-tree")
	r.submit()
	r.expect("job job_1 imports into receiver old-tree")
	r.key("esc", "esc", "N", "down", "enter", "I")
	r.expect("Receiver scanner1", "only an import receiver reads a folder")
	if got := r.calls("CreateJob"); got != 1 {
		t.Errorf("%d jobs were made, want the one", got)
	}
}
