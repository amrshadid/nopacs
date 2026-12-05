// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"runtime/metrics"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/receive/frames"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// longHeaders returns n copies of a corpus file, each its own instance of
// one series, with private text elements of about 840 KB before its pixel
// data, so each instance's line holds a data set near the longest a line
// keeps.
func longHeaders(t *testing.T, n int) [][]byte {
	t.Helper()
	extra := explicitShort(0x7FDF, 0x0010, "LO", []byte("NOPACS TEST "))
	for e := range 14 {
		extra = append(extra, explicitLong(0x7FDF, uint16(0x1001+e), "UT", bytes.Repeat([]byte("abcdefgh"), 7500))...) //nolint:gosec // G115: e < 14.
	}
	base := insertBeforePixelData(t, corpusFile(t, "MR_small.dcm"), extra)
	sop := uidsOfFile(t, base).sop
	out := make([][]byte, n)
	for i := range n {
		out[i] = bytes.ReplaceAll(base, []byte(sop), []byte(sop[:len(sop)-4]+fmt.Sprintf("%04d", 1000+i)))
	}
	return out
}

// heldWhileStalled asks for an answer with open and reads its body to its
// end, stopping after every step bytes as a slow client does, and returns
// how far the live heap stood above where it was before the request, at
// the highest of those stops, and the bytes read. At each stop the server,
// its socket's buffers full, waits in a write holding what it holds
// between two results; two collections then leave only what is reachable.
// The live heap a sampler reads while the server runs is not that: an
// object made during a collection's mark is counted live for that cycle,
// so it also counts the garbage of the results made while the collector
// ran, which grows with how slow the runner is (27 MiB on one runner, 7 on
// a faster one, for the same answer) and says nothing of what the server
// holds.
func heldWhileStalled(open func() io.ReadCloser, step int64) (uint64, int64, error) {
	sample := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	live := func() uint64 {
		runtime.GC()
		runtime.GC()
		metrics.Read(sample)
		return sample[0].Value.Uint64()
	}
	base := live()
	body := open()
	defer func() { _ = body.Close() }()
	var high uint64
	var read int64
	for {
		n, err := io.CopyN(io.Discard, body, step)
		read += n
		if errors.Is(err, io.EOF) {
			return high - min(high, base), read, nil
		}
		if err != nil {
			return 0, read, err
		}
		// The server fills the socket's buffers and stops in its write in
		// well under this.
		time.Sleep(20 * time.Millisecond)
		high = max(high, live())
	}
}

// TestDICOMwebSearchStreamsItsAnswer guards the memory of a search of
// instances with includefield=all, whose results each hold a data set of
// up to a megabyte: the answer is written one result at a time, as a JSON
// array that is whole and valid, so the heap does not grow with the
// answer; 48 results of about 840 KB each (about 38 MiB) never raise the
// live heap, measured where the server waits on a slow client, by more
// than a few of them, well below the whole answer.
func TestDICOMwebSearchStreamsItsAnswer(t *testing.T) {
	const n = 48
	f := newPlaceFixture(t)
	ar := receiveArchive(t, f, longHeaders(t, n))
	s := serveWeb(t, f.env)
	path := webPath("instances?includefield=all&limit=1000")
	a := s.get(t, http.MethodGet, path, f.lab1Reader)
	if a.status != http.StatusOK || a.readErr != nil || a.header.Get("Content-Length") != "" {
		t.Fatalf("status %d, Content-Length %q, read %v", a.status, a.header.Get("Content-Length"), a.readErr)
	}
	if got := results(t, a); len(got) != n || len(a.body) < n*800_000 {
		t.Fatalf("%d results in %d bytes, want %d of about 840 KB", len(got), len(a.body), n)
	}
	// The receiving pipeline is stopped first: its passes over the archived
	// series run on after the files are archived, and what one holds when
	// the heap is read would be counted as the search's.
	if err := ar.pipe.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The same search again, its body counted and let go as it arrives, so
	// what the heap holds is the server's.
	status := 0
	rise, read, err := heldWhileStalled(func() io.ReadCloser {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, s.url+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+f.lab1Reader.key)
		res, err := s.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		status = res.StatusCode
		return res.Body
	}, 2<<20)
	if err != nil || status != http.StatusOK {
		t.Fatalf("status %d, read %v", status, err)
	}
	if read != int64(len(a.body)) {
		t.Fatalf("the second answer held %d bytes, the first %d", read, len(a.body))
	}
	t.Logf("the heap rose by %.1f MiB during a search of %d MiB of results", float64(rise)/(1<<20), read>>20)
	// Twelve MiB is about fourteen results: the result being written, the
	// copies its encoding makes and the encoder's pooled buffers, with room
	// for a runner's own (2 to 5 MiB measured), and under a third of
	// the answer, so a server that kept a large part of it fails it.
	if rise > 12<<20 {
		t.Errorf("the heap rose by %d MiB during a search of %d MiB of results, want under 12 MiB", rise>>20, read>>20)
	}
}

// TestDICOMwebSearchHoldsAnOpenRead guards that a search counts as one of
// the open reads the server serves at once, as a retrieve does: with every
// one held, a search is refused with 429 and reads nothing, and once one
// is free it is answered.
func TestDICOMwebSearchHoldsAnOpenRead(t *testing.T) {
	t.Parallel()
	w := newWebFixture(t)
	release := api.HoldServerReads(w.s.h)
	for _, rest := range []string{"studies", "series", "instances?PatientName=nobody"} {
		if a := w.get(t, rest); a.status != http.StatusTooManyRequests {
			t.Errorf("%s with every open read held: %d %s", rest, a.status, clipBody(a.body))
		}
	}
	release()
	if a := w.get(t, "studies"); a.status != http.StatusOK {
		t.Errorf("a search once the reads are free: %d %s", a.status, clipBody(a.body))
	}
}

// TestOpenReadsAreSharedWithSenders guards the server's one bound on reads
// of archived bytes: with every read of the count the handlers are given
// held elsewhere (as the senders hold theirs, under their own owner names),
// a search is refused with 429, and once one is free it is answered.
func TestOpenReadsAreSharedWithSenders(t *testing.T) {
	t.Parallel()
	w := newWebFixture(t)
	reads := &checkedread.Slots{}
	s := serveWebWith(t, w.f.env, reads)
	var releases []func()
	for i := range api.MaxServerReads {
		release, err := reads.Take("send:lab1/s" + strconv.Itoa(i/checkedread.MaxOpenReads) + "-" + strconv.Itoa(i))
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	if a := s.get(t, http.MethodGet, webPath("studies"), w.f.lab1Reader); a.status != http.StatusTooManyRequests {
		t.Errorf("a search with every read held by senders: %d %s", a.status, clipBody(a.body))
	}
	releases[0]()
	if a := s.get(t, http.MethodGet, webPath("studies"), w.f.lab1Reader); a.status != http.StatusOK {
		t.Errorf("a search once a read is free: %d %s", a.status, clipBody(a.body))
	}
	for _, r := range releases[1:] {
		r()
	}
}

// TestDICOMwebFrameListIsBounded guards the list of frames a request may
// name: a frame named twice is refused with 400, a list of more frames than
// the instance has is refused with 400 naming both counts, and a list of
// each frame once is answered.
func TestDICOMwebFrameListIsBounded(t *testing.T) {
	t.Parallel()
	w := newWebFixture(t)
	u := uidsOfFile(t, corpusFile(t, "jpeg_3frame_nobot.dcm"))
	base := "studies/" + u.studyUID + "/series/" + u.seriesUID + "/instances/" + u.sop + "/frames/"
	if a := w.get(t, base+"1,2,1"); a.status != http.StatusBadRequest || !strings.Contains(string(a.body), "frame 1 is named twice") {
		t.Errorf("a frame named twice: %d %s", a.status, clipBody(a.body))
	}
	if a := w.get(t, base+"1,2,3,4"); a.status != http.StatusBadRequest || !strings.Contains(string(a.body), "names 4 frames; the instance has 3") {
		t.Errorf("more frames than the instance has: %d %s", a.status, clipBody(a.body))
	}
	if parts := partsOf(t, w.get(t, base+"3,2,1"), "image/jpeg"); len(parts) != 3 {
		t.Errorf("each frame once: %d parts", len(parts))
	}
}

// TestDICOMwebFramesCutAChangedFrame guards the check of each frame against
// the SHA-256 its line records: a frame whose stored bytes were changed
// after it was archived (the file's size the same) is never sent as whole.
// The frames before it are held with the answer's first bytes, so the
// failure is answered 500 before any of them reaches the client; had the
// answer begun, they would be sent whole and the body cut before its
// closing boundary, as a changed instance is.
func TestDICOMwebFramesCutAChangedFrame(t *testing.T) {
	t.Parallel()
	w := newWebFixture(t)
	file := corpusFile(t, "jpeg_3frame_nobot.dcm")
	u := uidsOfFile(t, file)
	h, err := header.Read(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	table, err := frames.Table(h, bytes.NewReader(file))
	if err != nil || len(table) != 3 {
		t.Fatalf("the file's frame table: %d frames, %v", len(table), err)
	}
	var in tenant.SeriesInstance
	for _, held := range w.a.held(t, seriesPathOf(t, w.a, u)) {
		if held.SOPInstanceUID == u.sop {
			in = held
		}
	}
	last := table[1][len(table[1])-1]
	changed := slices.Clone(w.a.sent[u.sop])
	at := last.Offset + last.Length/2
	changed[at] ^= 0xFF
	if _, err := w.a.store.Put(context.Background(), in.Key, bytes.NewReader(changed)); err != nil {
		t.Fatal(err)
	}
	a := w.get(t, "studies/"+u.studyUID+"/series/"+u.seriesUID+"/instances/"+u.sop+"/frames/1,2")
	if a.status == http.StatusOK && a.readErr == nil && bytes.HasSuffix(bytes.TrimSpace(a.body), []byte("--")) {
		t.Error("a changed frame was sent in a body that looks whole")
	}
	var frame1 []byte
	for _, r := range table[0] {
		frame1 = append(frame1, file[r.Offset:r.Offset+r.Length]...)
	}
	if a.status != http.StatusInternalServerError || bytes.Contains(a.body, frame1) {
		t.Errorf("a changed frame within the bytes an answer holds: %d, %d bytes; want 500 with no frame", a.status, len(a.body))
	}
	if bytes.Contains(a.body, changed[at-16:at+1]) {
		t.Error("the changed bytes reached the client")
	}
}
