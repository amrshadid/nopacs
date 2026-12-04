// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestDICOMwebAnswersAHeaderPastTheLineBound guards an instance whose data
// set is longer than a metadata file's line keeps (1 MiB): a search of
// instances answers its SOP Class UID and Instance Number, and matches it
// by them, and its metadata answers every attribute, the private sequence
// that made it long included. Before, the search answered it with its UIDs
// alone and the metadata with a 200 that listed only its UIDs, so a
// truncated answer looked whole.
func TestDICOMwebAnswersAHeaderPastTheLineBound(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	receiveArchive(t, f, [][]byte{hugeHeader(t, 17000, '5')})
	s := serveWeb(t, f.env)

	a := s.get(t, http.MethodGet, webPath("instances"), f.lab1Reader)
	got := results(t, a)
	if a.status != http.StatusOK || len(got) != 1 {
		t.Fatalf("search: status %d, %d results", a.status, len(got))
	}
	if value(got[0], "00080016") == "" || value(got[0], "00200013") == "" {
		t.Errorf("search: SOP Class UID %q and Instance Number %q, want both", value(got[0], "00080016"), value(got[0], "00200013"))
	}
	sop, study := value(got[0], "00080018"), value(got[0], "0020000D")
	a = s.get(t, http.MethodGet, webPath("instances?SOPClassUID="+value(got[0], "00080016")+"&InstanceNumber="+value(got[0], "00200013")), f.lab1Reader)
	if got := results(t, a); len(got) != 1 || value(got[0], "00080018") != sop {
		t.Errorf("search by SOP Class UID and Instance Number: %d results, want the instance", len(got))
	}

	a = s.get(t, http.MethodGet, webPath("studies/"+study+"/metadata"), f.lab1Reader)
	meta := results(t, a)
	if a.status != http.StatusOK || a.readErr != nil || len(meta) != 1 {
		t.Fatalf("metadata: status %d, read %v, %d results", a.status, a.readErr, len(meta))
	}
	for _, key := range []string{"00080016", "00200013", "00080020", "7FDF1010"} {
		if _, ok := meta[0][key]; !ok {
			t.Errorf("metadata lacks %s, which the file holds", key)
		}
	}
	if len(a.body) < 1<<20 || !strings.Contains(string(a.body), "00081155") {
		t.Errorf("metadata is %d bytes, want the whole header", len(a.body))
	}
}

// TestDICOMwebRefusesAHeaderPastTheHeaderLimit guards an instance whose
// header is longer than receiver.header-limit once the limit is lowered:
// a search of instances and the study's metadata are refused with 413 and
// the reason before their first byte, never a 200 that lists the instance
// by its UIDs alone, and never 429, which would invite a retry that cannot
// pass while the instance and the limit stay as they are.
func TestDICOMwebRefusesAHeaderPastTheHeaderLimit(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	receiveArchive(t, f, [][]byte{hugeHeader(t, 30000, '5')})
	s := serveWeb(t, f.env)
	got := results(t, s.get(t, http.MethodGet, webPath("instances"), f.lab1Reader))
	if len(got) != 1 {
		t.Fatalf("search: %d results, want the instance", len(got))
	}
	study := value(got[0], "0020000D")
	f.setSetting(installation(), settings.ReceiverHeaderLimit, "1MiB")
	for _, path := range []string{"instances", "studies/" + study + "/metadata"} {
		a := s.get(t, http.MethodGet, webPath(path), f.lab1Reader)
		if a.status != http.StatusRequestEntityTooLarge || a.readErr != nil || !strings.Contains(string(a.body), "header is") {
			t.Errorf("%s: status %d, read %v, body %q; want 413 saying the header is too long", path, a.status, a.readErr, clipBody(a.body))
		}
	}
}

// TestDICOMwebMetadataPastTheAnswerBound guards an instance whose DICOM JSON
// is longer than one answer holds: asked alone, or first, its metadata is
// refused with 413 before the first byte; met after another instance was
// sent, the answer is aborted, so the client reads a JSON array that never
// closes and a connection cut, never a 200 that looks whole, and the
// request is audited as failed with the reason.
func TestDICOMwebMetadataPastTheAnswerBound(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	// About 140 KiB and 280 KiB of DICOM JSON; the answer holds 200 KiB.
	receiveArchive(t, f, [][]byte{hugeHeader(t, 2000, '1'), hugeHeader(t, 4000, '2')})
	s := serveWeb(t, f.env)
	got := results(t, s.get(t, http.MethodGet, webPath("instances"), f.lab1Reader))
	if len(got) != 2 {
		t.Fatalf("search: %d results, want both instances", len(got))
	}
	api.SetWebMaxAnswer(s.h, 200<<10)
	study, series := value(got[0], "0020000D"), value(got[0], "0020000E")
	large := value(got[0], "00080018")
	if !strings.HasSuffix(large, "2") {
		large = value(got[1], "00080018")
	}
	a := s.get(t, http.MethodGet, webPath("studies/"+study+"/series/"+series+"/instances/"+large+"/metadata"), f.lab1Reader)
	if a.status != http.StatusRequestEntityTooLarge || a.readErr != nil || !strings.Contains(string(a.body), "too long") {
		t.Errorf("the large instance alone: status %d, read %v, body %q; want 413 with the reason", a.status, a.readErr, clipBody(a.body))
	}
	a = s.get(t, http.MethodGet, webPath("studies/"+study+"/metadata"), f.lab1Reader)
	if a.status != http.StatusOK || a.readErr == nil || len(a.body) < 64<<10 || json.Valid(a.body) {
		t.Errorf("the study: status %d, read %v, %d bytes, valid JSON %v; want a 200 cut after the first instance", a.status, a.readErr, len(a.body), json.Valid(a.body))
	}
	id := a.header.Get(api.RequestIDHeader)
	if en := entriesOf(f.tenantLog("lab1"), id); len(en) != 1 || en[0].Outcome != master.OutcomeFailed || !strings.Contains(en[0].Reason, "too long") {
		t.Errorf("the cut answer is audited as %+v", en)
	}
	if s.cut(id) == nil {
		t.Error("the answer was not aborted")
	}
}

// TestDICOMwebSearchReadsNoHeaderPastItsBound guards the read of a data set
// a metadata file's line omitted, by a search: one whose file is longer than
// what the search may still read has its header read within that rest, so
// the search stops at its bound and never counts a whole header past it; a
// header past receiver.header-limit is refused with 413; and one that fits
// is read and counted.
func TestDICOMwebSearchReadsNoHeaderPastItsBound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, path, held, line := storedInstance(t, corpusFile(t, "MR_small.dcm"))
	whole := api.MetaSearchLine(ctx, store, path, 1<<20, held, line, 1<<30, 0)
	if whole.Err != nil || whole.Dataset == 0 || whole.Read != whole.Dataset {
		t.Fatalf("within the bound: %v, %d bytes of data set, %d read", whole.Err, whole.Dataset, whole.Read)
	}
	const bound = 1 << 20
	near := api.MetaSearchLine(ctx, store, path, 1<<20, held, line, bound, bound-256)
	if !near.Bound || near.Read > bound || near.Dataset != 0 {
		t.Errorf("256 bytes from the bound: met %v, %d read of %d, %d bytes of data set; want the bound met and nothing past it", near.Bound, near.Read, bound, near.Dataset)
	}
	limited := api.MetaSearchLine(ctx, store, path, 512, held, line, 1<<30, 0)
	if limited.Status != http.StatusRequestEntityTooLarge {
		t.Errorf("a header past the header limit: status %d (%v), want 413", limited.Status, limited.Err)
	}
}
