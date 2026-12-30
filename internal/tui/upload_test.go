// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/amrshadid/go-dicom/dicomweb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
	"github.com/amrshadid/nopacs/internal/upload"
)

// The corpus's CT and MR files (internal/receive/testdata), one study each.
const (
	upCTStudy = "1.3.6.1.4.1.5962.1.2.1.20040119072730.12322"
	upMRStudy = "1.3.6.1.4.1.5962.1.2.4.20040826185059.5457"
	upMRFile  = "1.3.6.1.4.1.5962.1.1.4.1.1.20040826185059.5457"
)

// tuiSTOW is a STOW-RS service in memory: it takes every instance it is
// sent and answers with the server's clock at the rig's time, and records
// the SOP Instance UIDs it took.
type tuiSTOW struct {
	mu   sync.Mutex
	took []string
}

// Store reads each part's header and answers every instance stored.
func (s *tuiSTOW) Store(_ context.Context, _ string, next func() (io.Reader, error)) (upload.Answer, error) {
	res := &dicomweb.StoreResult{}
	for {
		part, err := next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return upload.Answer{}, err
		}
		b, err := io.ReadAll(part)
		// The real client closes a part that is a Closer once it is read;
		// left open, the file stays locked and Windows cannot remove the
		// test's directory.
		if c, ok := part.(io.Closer); ok {
			_ = c.Close()
		}
		if err != nil {
			return upload.Answer{}, err
		}
		id, err := header.Identify(b, true)
		if err != nil {
			return upload.Answer{}, err
		}
		res.Stored = append(res.Stored, dicomweb.StoredInstance{SOPClassUID: id.SOPClassUID, SOPInstanceUID: id.SOPInstanceUID})
		s.mu.Lock()
		s.took = append(s.took, id.SOPInstanceUID)
		s.mu.Unlock()
	}
	return upload.Answer{Status: 200, Result: res, Date: fixedNow}, nil
}

// uploadSetup is the lab with a STOW-RS receiver that lists the key k-up
// and archives as received, and the receptions the server made of the
// upload: the CT study archived, the MR study's file held.
func uploadSetup(f *fakeserver.Server) {
	addLab(f)
	f.CreateReceiver("lab1", &v1.Receiver{Name: "web", Storage: "main", Enabled: true,
		Type:             &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: []string{"k-up"}}},
		Deidentification: &v1.Receiver_AsReceived{AsReceived: &v1.AsReceived{}}})
	done := v1.ReceptionStep_RECEPTION_STEP_DONE
	f.AddReception("lab1", &v1.Reception{Id: "rc-ct", Receiver: "web", StudyInstanceUid: upCTStudy, Step: done, StartTime: timestamp(0), KeyIds: []string{"k-up"},
		PatientLabel: "pat-u7ltdkd4", StudyLabel: "stu-ct", Counts: &v1.ReceptionCounts{FilesReceived: 1, FilesArchived: 1}})
	f.AddReception("lab1", &v1.Reception{Id: "rc-mr", Receiver: "web", StudyInstanceUid: upMRStudy, Step: v1.ReceptionStep_RECEPTION_STEP_QUARANTINED, StartTime: timestamp(0), KeyIds: []string{"k-up"},
		Counts: &v1.ReceptionCounts{FilesReceived: 1, FilesQuarantined: 1}})
	f.AddQuarantined("lab1", &v1.QuarantinedFile{Id: "q-up1", Reception: "rc-mr", Receiver: "web", SopInstanceUid: upMRFile,
		Reason: v1.QuarantineReason_QUARANTINE_REASON_BURNED_IN_RISK, State: v1.QuarantineState_QUARANTINE_STATE_HELD, ContentKept: true, SizeBytes: 9000, QuarantineTime: timestamp(0)}, "")
}

// uploadFolder is a folder of the corpus's CT and MR files and a text
// file, which the scan leaves out.
func uploadFolder(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"CT_small.dcm", "MR_small.dcm"} {
		b, err := os.ReadFile(filepath.Join("..", "receive", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil { // #nosec G703 -- a name of the test's own list, in its temporary directory.
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("not an image\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// uploadRig is a rig whose uploads go through store as the key k-up.
func uploadRig(t *testing.T, store upload.Store, who upload.Caller) *rig {
	t.Helper()
	r := newRig(t, 140, 50, uploadSetup)
	r.m.c.uploadVia = func(context.Context, string) (upload.Store, upload.Caller, error) { return store, who, nil }
	return r
}

// TestUploadFromTheMenuToTheHeldFile guards the program's upload flow: from
// the tenant's screen the folder is scanned (the plan names both studies by
// date and modality, the text file left out with its reason, no patient's
// name), the one receiver that lists the key is offered, the upload sends
// both files and follows the archive, and the review says one file was
// archived and one held, and opens the held file's own screen, where it is
// released or rejected.
func TestUploadFromTheMenuToTheHeldFile(t *testing.T) {
	store := &tuiSTOW{}
	r := uploadRig(t, store, upload.Caller{KeyID: "k-up"})
	dir := uploadFolder(t)
	r.key("1", "enter")
	r.expect("Tenant lab1")
	r.chooseAction("U")
	r.expect("Upload files to lab1", "Folder")
	r.key("ctrl+u")
	r.typeText(dir)
	r.expect("a folder: every file in it")
	r.key("enter")
	r.expect("Upload plan for lab1", "Studies   2", "2004-01-19", "CT", "2004-08-26", "MR", "notes.txt: not a DICOM file", "web: archives as received")
	r.refuse("CompressedSamples", "Humerus")
	r.chooseAction("U")
	r.expect("Upload 2 files to lab1", "Receiver", "web")
	r.submitPicker()
	r.expect("Upload to lab1: review", "1 archived, 0 duplicate, 1 held in quarantine", "q-up1: burned in risk", "MR_small.dcm", "rc-ct: done: 1 archived; filed as pat-u7ltdkd4/stu-ct")
	if len(store.took) != 2 {
		t.Fatalf("the service took %v, want both files", store.took)
	}
	r.chooseAction("o")
	r.expect("Quarantined file q-up1")
	r.key("esc")
	r.expect("Upload to lab1: review")
	r.chooseAction("i")
	r.expect("Open a reception", "rc-ct")
}

// TestUploadAsTheLocalOperatorSaysWhy guards the plan for a caller with no
// key: the scan still shows what would go and how to connect by a key, and the
// upload, which no receiver would take, is not offered.
func TestUploadAsTheLocalOperatorSaysWhy(t *testing.T) {
	store := &tuiSTOW{}
	r := uploadRig(t, store, upload.Caller{})
	dir := uploadFolder(t)
	r.key("1", "enter")
	r.chooseAction("U")
	r.key("ctrl+u")
	r.typeText(dir)
	r.key("enter")
	r.expect("Upload plan for lab1", "local socket", "connect with a key")
	if acts := r.m.top().(detailScreen).actions; len(acts) != 0 {
		t.Errorf("the plan still offers %q", acts[0].help)
	}
	if len(store.took) != 0 {
		t.Fatalf("the service took %v before a key was used", store.took)
	}
}

// TestRecentUploadsOpenTheirReview guards the list of recent uploads: the
// receptions of the STOW-RS receivers alone (not the DICOM receiver's),
// newest first, each opening its review with the files it holds.
func TestRecentUploadsOpenTheirReview(t *testing.T) {
	r := newRig(t, 140, 50, func(f *fakeserver.Server) {
		uploadSetup(f)
		f.AddReception("lab1", &v1.Reception{Id: "rc-dimse", Receiver: "scanner1", Step: v1.ReceptionStep_RECEPTION_STEP_DONE, StartTime: timestamp(1)})
	})
	r.key("1", "enter")
	r.chooseAction("V")
	r.expect("Recent uploads to lab1", "rc-ct", "rc-mr")
	r.refuse("rc-dimse")
	r.key("/")
	r.typeText("rc-mr")
	r.key("enter", "enter")
	r.expect("Upload rc-mr: review", "q-up1: burned in risk", "next:")
}

// TestUploadOtherReceiverStartsFromTheWholePlan guards the choice of
// receiver on the confirming form: a receiver whose file bound leaves out
// every file is refused there, and choosing another then sends every file
// of the scan, since the first choice's cut was made on a copy of the plan.
func TestUploadOtherReceiverStartsFromTheWholePlan(t *testing.T) {
	store := &tuiSTOW{}
	r := newRig(t, 140, 50, func(f *fakeserver.Server) {
		uploadSetup(f)
		f.CreateReceiver("lab1", &v1.Receiver{Name: "small", Storage: "main", Enabled: true, MaxFileBytes: 1000,
			Type:             &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: []string{"k-up"}}},
			Deidentification: &v1.Receiver_AsReceived{AsReceived: &v1.AsReceived{}}})
	})
	r.m.c.uploadVia = func(context.Context, string) (upload.Store, upload.Caller, error) {
		return store, upload.Caller{KeyID: "k-up"}, nil
	}
	dir := uploadFolder(t)
	r.key("1", "enter")
	r.chooseAction("U")
	r.key("ctrl+u")
	r.typeText(dir)
	r.key("enter")
	r.chooseAction("U")
	r.expect("Upload 2 files to lab1", "Receiver")
	r.choose("Receiver", "small")
	r.submit()
	r.expect("every file is larger than the receiver small takes")
	r.choose("Receiver", "web")
	r.submit()
	r.expect("Upload to lab1: review")
	if len(store.took) != 2 {
		t.Fatalf("the service took %v, want both files", store.took)
	}
}
