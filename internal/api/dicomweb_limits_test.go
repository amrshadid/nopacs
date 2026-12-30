// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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

// TestDICOMwebSearchStreamsItsAnswer guards that a search of instances with
// includefield=all, whose results each hold a data set of up to a megabyte,
// writes its answer one result at a time, as a JSON array that is whole and
// valid, so what it holds does not grow with the answer: with 48 results of
// about 840 KB (about 38 MiB) and a client that has read 2 MiB and waits,
// the search has made the results the client read and the few the
// connection's buffers hold, not the whole answer. A count, not the heap:
// the heap of a test process is shared with what else runs in it, and
// read the same search from 2 to 33 MiB on different runners.
func TestDICOMwebSearchStreamsItsAnswer(t *testing.T) {
	const n = 48
	f := newPlaceFixture(t)
	receiveArchive(t, f, longHeaders(t, n))
	s := serveWeb(t, f.env)
	path := webPath("instances?includefield=all&limit=1000")
	a := s.get(t, http.MethodGet, path, f.lab1Reader)
	if a.status != http.StatusOK || a.readErr != nil || a.header.Get("Content-Length") != "" {
		t.Fatalf("status %d, Content-Length %q, read %v", a.status, a.header.Get("Content-Length"), a.readErr)
	}
	if got := results(t, a); len(got) != n || len(a.body) < n*800_000 {
		t.Fatalf("%d results in %d bytes, want %d of about 840 KB", len(got), len(a.body), n)
	}

	var made atomic.Int64
	api.SetWebResultMade(s.h, func() { made.Add(1) })
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, s.url+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.lab1Reader.key)
	res, err := s.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if _, err := io.CopyN(io.Discard, res.Body, 2<<20); err != nil {
		t.Fatal(err)
	}
	// The search fills the connection's buffers and waits in a write; it
	// is given time enough to make every result if it held them.
	var stalled int64
	for range 50 {
		time.Sleep(20 * time.Millisecond)
		if m := made.Load(); m == stalled && m > 0 {
			break
		} else {
			stalled = m
		}
	}
	t.Logf("with 2 MiB read, the search had made %d of %d results", stalled, n)
	if stalled >= n/2 {
		t.Errorf("with 2 MiB of a %d-result answer read, the search had made %d results; want under %d: it holds results its client has not read", n, stalled, n/2)
	}
	rest, err := io.Copy(io.Discard, res.Body)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("status %d, read %v", res.StatusCode, err)
	}
	if got := rest + 2<<20; got != int64(len(a.body)) || made.Load() != n {
		t.Errorf("the second answer held %d bytes and %d results, the first %d bytes and %d", got, made.Load(), len(a.body), n)
	}
}

// TestDICOMwebSearchHoldsAnOpenRead guards that a search counts as one of
// the open reads the server serves at once, as a retrieve does: with every
// one held, a search is refused with 429 and Retry-After and reads
// nothing, and once one is free it is answered.
func TestDICOMwebSearchHoldsAnOpenRead(t *testing.T) {
	t.Parallel()
	w := newWebFixture(t)
	api.SetReadWait(w.s.h, -1)
	release := api.HoldServerReads(w.s.h)
	for _, rest := range []string{"studies", "series", "instances?PatientName=nobody"} {
		if a := w.get(t, rest); a.status != http.StatusTooManyRequests || a.header.Get("Retry-After") != "1" {
			t.Errorf("%s with every open read held: %d, Retry-After %q, %s", rest, a.status, a.header.Get("Retry-After"), clipBody(a.body))
		}
	}
	release()
	if a := w.get(t, "studies"); a.status != http.StatusOK {
		t.Errorf("a search once the reads are free: %d %s", a.status, clipBody(a.body))
	}
}

// TestDICOMwebReadsPastTheBoundWaitForOneToEnd guards a viewer's burst:
// forty reads asked at once while every open read is held, as a viewer asks
// for a series' frames, are each answered 200 once the reads ahead of them
// end, none refused with 429; and with a wait too short for any to end, the
// read is refused with 429 and Retry-After.
func TestDICOMwebReadsPastTheBoundWaitForOneToEnd(t *testing.T) {
	t.Parallel()
	w := newWebFixture(t)
	// Longer than the whole burst takes to arrive on a loaded machine: with
	// the server's own ten seconds, the first reads were refused there, and
	// rightly, before the last had come.
	api.SetReadWait(w.s.h, 5*time.Minute)
	release := api.HoldServerReads(w.s.h)
	const burst = 40
	answers := make(chan httpAnswer, burst)
	var wg sync.WaitGroup
	for range burst {
		wg.Go(func() { answers <- w.get(t, "studies") })
	}
	// Every read past the caller's bound must be seen waiting before the
	// reads ahead end, or the burst would pass without any wait.
	for deadline := time.Now().Add(2 * time.Minute); api.ReadsWaiting(w.s.h) < burst; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d of the burst's reads wait, want %d", api.ReadsWaiting(w.s.h), burst)
		}
	}
	release()
	wg.Wait()
	close(answers)
	for a := range answers {
		if a.status != http.StatusOK {
			t.Errorf("a read of the burst: %d, Retry-After %q, %s", a.status, a.header.Get("Retry-After"), clipBody(a.body))
		}
	}

	api.SetReadWait(w.s.h, 50*time.Millisecond)
	release = api.HoldServerReads(w.s.h)
	defer release()
	if a := w.get(t, "studies"); a.status != http.StatusTooManyRequests || a.header.Get("Retry-After") != "1" {
		t.Errorf("a read whose wait ended with none free: %d, Retry-After %q, %s", a.status, a.header.Get("Retry-After"), clipBody(a.body))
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
	api.SetReadWait(s.h, -1)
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
