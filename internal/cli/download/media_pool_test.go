// SPDX-License-Identifier: Apache-2.0

package download_test

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/download"
)

// TestMediaExplicitConvertsInAPoolAndARerunSkipsWhatWasConverted guards the
// two ways a long conversion stays workable: instances are converted at the
// same time, and one that failed leaves the copy another made recorded, so
// the rerun asks only for the rest. Without the recorded copy a rerun
// fetches the archived bytes again and converts both instances a second time.
func TestMediaExplicitConvertsInAPoolAndARerunSkipsWhatWasConverted(t *testing.T) {
	r := newMediaRig(t, map[string][]string{"pat-a/stu-1/ser-1": {"CT_small_implicit.dcm", "MR_small_RLE.dcm"}})
	copies := map[string][]byte{}
	var sops []string
	for _, name := range []string{"CT_small.dcm", "MR_small.dcm"} {
		b := corpus(t, name)
		sop, _ := idsOf(t, b)
		copies[sop] = b
		sops = append(sops, sop)
	}
	var failing atomic.Bool
	failing.Store(true)
	var served atomic.Int64
	var gate sync.WaitGroup
	gate.Add(2)
	var once [2]sync.Once
	r.fake.DICOMwebHandler = func(w http.ResponseWriter, q *http.Request) {
		body, ok := copies[q.URL.Path[strings.LastIndex(q.URL.Path, "/")+1:]]
		if !ok {
			http.NotFound(w, q)
			return
		}
		if failing.Load() {
			// Both requests must be in flight together: one at a time would
			// wait here until the timeout.
			i := 0
			if strings.HasSuffix(q.URL.Path, sops[1]) {
				i = 1
			}
			once[i].Do(gate.Done)
			done := make(chan struct{})
			go func() { gate.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				http.Error(w, "the other conversion never started", http.StatusInternalServerError)
				return
			}
			if i == 0 {
				http.Error(w, "busy", http.StatusServiceUnavailable)
				return
			}
		}
		served.Add(1)
		var accept string
		answerWith(body, &accept)(w, q)
	}
	dir := filepath.Join(t.TempDir(), "disc")
	opts := download.Options{Client: r.c, Tenant: "lab1", Refs: [][]string{{"pat-a"}}, Dir: dir, Layout: download.LayoutMedia,
		MediaExplicit: true, SelectionPath: dir + ".selection.json"}
	if _, err := download.Run(context.Background(), opts); err == nil {
		t.Fatal("the run with a failing conversion succeeded")
	}
	if served.Load() != 1 {
		t.Fatalf("%d instances were converted before the failure, want 1", served.Load())
	}
	failing.Store(false)
	res, err := download.Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if served.Load() != 2 {
		t.Errorf("the rerun asked for %d more copies, want 1: the converted one is skipped", served.Load()-1)
	}
	if res.Media == nil || res.Media.Converted != 1 || res.Media.Profile != "STD-GEN-CD" {
		t.Errorf("the media report %+v, want one conversion and the profile", res.Media)
	}
}

// TestATouchedConvertedCopyIsKeptAndAChangedOneFetchedAgain guards the rerun's
// check of a converted copy whose size or time no longer matches what the
// selection file recorded: it is hashed against the checksum recorded for the
// copy, so a copy only touched is kept, and one whose bytes changed is
// fetched again. Compared with the archived checksum a touched copy was
// always fetched and converted a second time.
func TestATouchedConvertedCopyIsKeptAndAChangedOneFetchedAgain(t *testing.T) {
	r := newMediaRig(t, map[string][]string{"pat-a/stu-1/ser-1": {"MR_small_RLE.dcm"}})
	explicit := corpus(t, "MR_small.dcm")
	var accept string
	r.fake.DICOMwebHandler = answerWith(explicit, &accept)
	dir := filepath.Join(t.TempDir(), "disc")
	opts := download.Options{Client: r.c, Tenant: "lab1", Refs: [][]string{{"pat-a"}}, Dir: dir, Layout: download.LayoutMedia,
		MediaExplicit: true, SelectionPath: dir + ".selection.json"}
	if _, err := download.Run(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "DICOM", "P0000001", "S0000001", "R0000001", "I0000001")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(file, later, later); err != nil {
		t.Fatal(err)
	}
	before := len(bytesRequested(r.fake))
	res, err := download.Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 1 || res.Files != 0 || len(bytesRequested(r.fake)) != before {
		t.Errorf("a touched copy: skipped %d, fetched %d, %d requests more, want it kept", res.Skipped, res.Files, len(bytesRequested(r.fake))-before)
	}
	changed := append([]byte{}, explicit...)
	changed[len(changed)-1] ^= 0xFF
	if err := os.WriteFile(file, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = download.Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 1 {
		t.Errorf("a changed copy: fetched %d, want 1", res.Files)
	}
	if got, _ := os.ReadFile(file); !bytes.Equal(got, explicit) { // #nosec G304 -- a test's own directory.
		t.Error("the changed copy was not replaced by the server's")
	}
}

// TestAResumedDownloadKeepsItsIdAndAnInvalidIdIsRefused guards the id the
// archive's audit shows for a download: a run continued from the selection
// file carries the first run's id, not a new one, and an id the server would
// ignore is refused before anything is read.
func TestAResumedDownloadKeepsItsIdAndAnInvalidIdIsRefused(t *testing.T) {
	r := newMediaRig(t, map[string][]string{"pat-a/stu-1/ser-1": {"MR_small.dcm"}})
	dir := filepath.Join(t.TempDir(), "out")
	opts := download.Options{Client: r.c, Tenant: "lab1", Refs: [][]string{{"pat-a"}}, Dir: dir, SelectionPath: dir + ".selection.json"}
	first, err := download.Run(context.Background(), opts)
	if err != nil || first.ID == "" {
		t.Fatalf("the first run: id %q, %v", first.ID, err)
	}
	again, err := download.Run(context.Background(), opts)
	if err != nil || again.ID != first.ID {
		t.Errorf("the resumed run's id is %q (%v), want the first run's %q", again.ID, err, first.ID)
	}
	opts.ID = "has space"
	if _, err := download.Run(context.Background(), opts); err == nil {
		t.Error("an id the server would ignore was accepted")
	}
}

// TestAnInvalidIdInASelectionFileIsReplaced guards the id read back from a
// selection file: one the server would ignore is dropped and a fresh one made,
// so the reads of the download still carry a mark.
func TestAnInvalidIdInASelectionFileIsReplaced(t *testing.T) {
	r := newMediaRig(t, map[string][]string{"pat-a/stu-1/ser-1": {"MR_small.dcm"}})
	dir := filepath.Join(t.TempDir(), "out")
	opts := download.Options{Client: r.c, Tenant: "lab1", Refs: [][]string{{"pat-a"}}, Dir: dir, SelectionPath: dir + ".selection.json"}
	first, err := download.Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(opts.SelectionPath) // #nosec G304 -- a test's own file.
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(opts.SelectionPath, bytes.Replace(b, []byte(first.ID), []byte("not a valid id"), 1), 0o600); err != nil { // #nosec G703 -- a test's own file.
		t.Fatal(err)
	}
	again, err := download.Run(context.Background(), opts)
	if err != nil || again.ID == "" || again.ID == "not a valid id" || again.ID == first.ID {
		t.Errorf("the run after an invalid id: %q (%v), want a fresh valid id", again.ID, err)
	}
}
