// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/amrshadid/go-dicom/dicomweb"

	"github.com/amrshadid/nopacs/internal/receive/header"
)

// step is what a scriptedStore does with one request: read the first
// parts of it (all when parts is negative), then give the answer or the
// error.
type step struct {
	parts int
	ans   Answer
	err   error
}

// scriptedStore plays its steps one request at a time, then takes every
// request whole and answers each instance stored, as a working server.
type scriptedStore struct {
	mu    sync.Mutex
	steps []step
	calls int
	// sizes are the parts of each request that read every part.
	sizes []int
}

// Store plays the next step.
func (s *scriptedStore) Store(_ context.Context, _ string, next func() (io.Reader, error)) (Answer, error) {
	s.mu.Lock()
	s.calls++
	var st step
	scripted := len(s.steps) > 0
	if scripted {
		st, s.steps = s.steps[0], s.steps[1:]
	}
	s.mu.Unlock()
	if !scripted {
		st = step{parts: -1}
	}
	res := &dicomweb.StoreResult{}
	n := 0
	for st.parts < 0 || n < st.parts {
		r, err := next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Answer{}, err
		}
		b, err := io.ReadAll(r)
		if c, ok := r.(io.Closer); ok {
			_ = c.Close()
		}
		if err != nil {
			return Answer{}, err
		}
		n++
		if id, err := header.Identify(b, true); err == nil {
			res.Stored = append(res.Stored, dicomweb.StoredInstance{SOPClassUID: id.SOPClassUID, SOPInstanceUID: id.SOPInstanceUID})
		}
	}
	if scripted {
		return st.ans, st.err
	}
	s.mu.Lock()
	s.sizes = append(s.sizes, n)
	s.mu.Unlock()
	return Answer{Status: http.StatusOK, Result: res}, nil
}

// threeFiles is the plan of one study of three corpus files, sent one
// request.
func threeFiles(t *testing.T) *Plan {
	t.Helper()
	dir := t.TempDir()
	copyCorpus(t, dir, "ct2n-6293.dcm", "ct2n-6924.dcm", "ct5n-2062.dcm")
	p := planOf(t, dir)
	if len(p.Studies) != 1 || p.Files() != 3 {
		t.Fatalf("plan %+v", p.Studies)
	}
	return p
}

// TestSendSendsAgainTheFilesARequestNeverReached guards a request that
// ends before it asked for every part: a connection cut after the first
// part, and a server that answers 503 after reading one. The files the
// request never opened are sent again with the others, so every file ends
// stored, none left without an outcome.
func TestSendSendsAgainTheFilesARequestNeverReached(t *testing.T) {
	for name, first := range map[string]step{
		"cut":  {parts: 1, err: errors.New("connection reset by peer")},
		"busy": {parts: 1, ans: Answer{Status: http.StatusServiceUnavailable}},
		"none": {parts: 0, ans: Answer{Status: http.StatusTooManyRequests}},
	} {
		t.Run(name, func(t *testing.T) {
			p := threeFiles(t)
			o := SendOptions{}
			o.test.wait = (&waits{}).wait
			st := &scriptedStore{steps: []step{first}}
			sent, err := Send(t.Context(), st, p, o)
			if err != nil {
				t.Fatal(err)
			}
			want := "ct2n-6293.dcm=stored ct2n-6924.dcm=stored ct5n-2062.dcm=stored"
			if got := outcomes(p, sent); got != want {
				t.Errorf("outcomes %s, want %s", got, want)
			}
		})
	}
}

// TestSendSettlesUnreachedFilesWhenTheKeyIsRefused guards a refused key
// answered before the request read every part: the files it never opened
// are reported not sent with the refusal's reason, not left blank.
func TestSendSettlesUnreachedFilesWhenTheKeyIsRefused(t *testing.T) {
	p := threeFiles(t)
	o := SendOptions{}
	o.test.wait = (&waits{}).wait
	st := &scriptedStore{steps: []step{{parts: 1, ans: Answer{Status: http.StatusForbidden}}}}
	sent, err := Send(t.Context(), st, p, o)
	if err == nil {
		t.Fatal("a refused key ended no send")
	}
	for i, r := range sent.Results[0] {
		if r.Outcome != NotSent || !strings.Contains(r.Detail, "refused the key") {
			t.Errorf("file %d: %+v", i, r)
		}
	}
}

// TestADroppedFileIsNotRefusedAndNotSentAgain guards the answer D001H, by
// which the server says a rule of the receiver drops the file: the file has
// an outcome and a count of its own, no file is sent a second time, and an
// upload whose other files were stored, or none of whose files were (a 409
// that names them), leaves nothing for a person. Another failure beside it
// still does.
func TestADroppedFileIsNotRefusedAndNotSentAgain(t *testing.T) {
	for name, c := range map[string]struct {
		dropped int
		other   uint16
		status  int
		whole   bool
	}{
		"one":           {dropped: 1, status: http.StatusAccepted, whole: true},
		"all":           {dropped: 3, status: http.StatusConflict, whole: true},
		"and a failure": {dropped: 1, other: 0xC000, status: http.StatusAccepted},
	} {
		t.Run(name, func(t *testing.T) {
			p, f := threeFiles(t), newFakeSTOW(t)
			f.answer = func(_ int, parts []stowPart, w http.ResponseWriter, _ *http.Request) bool {
				if parts == nil {
					return false
				}
				failed := map[string]uint16{}
				for i, x := range parts {
					if i < c.dropped {
						failed[x.uid] = 0xD001
					} else if i == c.dropped && c.other != 0 {
						failed[x.uid] = c.other
					}
				}
				writeAnswer(w, c.status, parts[len(failed):], failed)
				return true
			}
			o := SendOptions{}
			o.test.wait = (&waits{}).wait
			sent, err := Send(t.Context(), f.store(t), p, o)
			if err != nil {
				t.Fatal(err)
			}
			r := Build("lab1", Receiver{}, p, sent, nil)
			refused := 0
			if c.other != 0 {
				refused = 1
			}
			if tt := r.Totals; tt.Dropped != c.dropped || tt.Refused != refused || tt.Stored != 3-c.dropped-refused || r.Whole() != c.whole || len(f.requests()) != 1 {
				t.Fatalf("totals %+v, whole %v, %d requests", tt, r.Whole(), len(f.requests()))
			}
			if is := r.Studies[0].Issues[0]; is.Outcome != Dropped || !strings.Contains(is.Detail, "dropped by a rule of the receiver") || !strings.Contains(is.Detail, "(D001H)") {
				t.Errorf("issue %+v", is)
			}
		})
	}
}

// TestSendSplitsARequestTheServerFindsTooLarge guards a 413: the request is
// sent again in halves until each fits, so every file is stored; a single
// file the server still finds too large is refused with the status, not
// sent for ever.
func TestSendSplitsARequestTheServerFindsTooLarge(t *testing.T) {
	p := threeFiles(t)
	o := SendOptions{}
	o.test.wait = (&waits{}).wait
	tooLarge := step{parts: -1, ans: Answer{Status: http.StatusRequestEntityTooLarge}}
	st := &scriptedStore{steps: []step{tooLarge}}
	sent, err := Send(t.Context(), st, p, o)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := outcomes(p, sent), "ct2n-6293.dcm=stored ct2n-6924.dcm=stored ct5n-2062.dcm=stored"; got != want {
		t.Errorf("outcomes %s, want %s", got, want)
	}
	for _, n := range st.sizes {
		if n > 2 {
			t.Errorf("a request after the 413 held %d files: %v", n, st.sizes)
		}
	}

	one := threeFiles(t)
	one.Studies[0].Files = one.Studies[0].Files[:1]
	st = &scriptedStore{steps: []step{tooLarge, tooLarge, tooLarge}}
	sent, err = Send(t.Context(), st, one, o)
	if err != nil {
		t.Fatal(err)
	}
	if r := sent.Results[0][0]; r.Outcome != Refused || !strings.Contains(r.Detail, "HTTP 413") || st.calls != 1 {
		t.Errorf("a single file too large: %+v after %d requests", r, st.calls)
	}
}

// TestRefusalWordsCutAtACharacter guards the cut of a long refusal: it
// never splits a UTF-8 character, so the detail stays valid text.
func TestRefusalWordsCutAtACharacter(t *testing.T) {
	body := strings.Repeat("a", 199) + "é and more"
	got := refusalWords(body)
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "...") || len(got) > 2+200+3 {
		t.Errorf("refusalWords cut to %q", got)
	}
}

// TestSendStopsWaitingWhenTheKeyIsRefused guards two requests at once: one
// told by a busy server to wait a minute, the other refused the key. The
// wait ends as soon as the key is refused, so the send ends in moments
// with every file reported not sent for the refusal, not a minute later.
func TestSendStopsWaitingWhenTheKeyIsRefused(t *testing.T) {
	p := threeFiles(t)
	o := SendOptions{MaxParts: 1, Parallel: 2}
	st := &scriptedStore{steps: []step{
		{parts: -1, ans: Answer{Status: http.StatusTooManyRequests, RetryAfter: time.Minute}},
		{parts: -1, ans: Answer{Status: http.StatusForbidden}},
	}}
	began := time.Now()
	sent, err := Send(t.Context(), st, p, o)
	if took := time.Since(began); err == nil || took > 20*time.Second {
		t.Fatalf("the send ended after %s with %v", took, err)
	}
	for i, r := range sent.Results[0] {
		if r.Outcome != NotSent || !strings.Contains(r.Detail, "refused the key") {
			t.Errorf("file %d: %+v", i, r)
		}
	}
}
