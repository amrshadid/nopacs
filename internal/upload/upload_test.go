// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// The corpus's two CT studies and its MR study (internal/receive/testdata).
const (
	ctSmallStudy  = "1.3.6.1.4.1.5962.1.2.1.20040119072730.12322"
	ctSeriesStudy = "1.3.6.1.4.1.5962.1.1.0.0.0.1194734704.16302.0.1"
	mrStudy       = "1.3.6.1.4.1.5962.1.2.4.20040826185059.5457"
)

// TestScanGroupsStudiesAndSaysWhyEachFileIsLeftOut guards the scan: the
// DICOM files of a folder are grouped by Study Instance UID with their
// date, modality and series, in date order, and every other file is
// listed with its reason: a text file, an empty file, a file cut short, a
// DICOMDIR, a second copy of a file (sent once), a file with another's
// SOP Instance UID and other bytes, and a symbolic link, which is not
// followed. No patient name or ID is in the plan.
func TestScanGroupsStudiesAndSaysWhyEachFileIsLeftOut(t *testing.T) {
	dir := t.TempDir()
	copyCorpus(t, dir, "CT_small.dcm", "ct2n-6293.dcm=series/a.dcm", "ct2n-6924.dcm=series/b.dcm", "ct5n-2062.dcm=series/c.dcm",
		"MR_small.dcm=mr/one.dcm", "MR_small_changed.dcm=mr/two.dcm", "CT_small.dcm=copies/CT_small.dcm", "MR_truncated.dcm")
	writeFile(t, filepath.Join(dir, "notes.txt"), []byte("not a DICOM file, just some text that is long enough to be read as one.......................................................................................................\n"))
	writeFile(t, filepath.Join(dir, "empty.dcm"), nil)
	if b, err := os.ReadFile(filepath.Join(pydicomFiles, "dicomdirtests", "DICOMDIR")); err == nil {
		writeFile(t, filepath.Join(dir, "media", "DICOMDIR"), b)
	}
	if err := os.Symlink(filepath.Join(dir, "CT_small.dcm"), filepath.Join(dir, "link.dcm")); err != nil {
		t.Fatal(err)
	}
	p := planOf(t, dir)

	var got []string
	for _, s := range p.Studies {
		got = append(got, s.Date+" "+strings.Join(s.Modalities, ",")+" "+s.UID)
	}
	want := []string{"20010101 CT " + ctSeriesStudy, "20040119 CT " + ctSmallStudy, "20040826 MR " + mrStudy}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("studies %q, want %q", got, want)
	}
	if n := len(p.Studies[0].Files); n != 3 || p.Studies[0].Series != 2 {
		t.Errorf("the CT series study holds %d files in %d series, want 3 in 2", n, p.Studies[0].Series)
	}
	if p.Files() != 5 {
		t.Errorf("the plan sends %d files, want 5", p.Files())
	}
	skipped := map[string]SkipReason{}
	for _, k := range p.Skipped {
		rel, _ := filepath.Rel(dir, k.Path)
		skipped[filepath.ToSlash(rel)] = k.Reason
	}
	wantSkipped := map[string]SkipReason{
		"notes.txt": SkipNotDICOM, "empty.dcm": SkipEmpty, "MR_truncated.dcm": SkipNotDICOM,
		"copies/CT_small.dcm": SkipRepeated, "mr/two.dcm": SkipConflicting, "link.dcm": SkipLink,
	}
	if _, err := os.Stat(filepath.Join(dir, "media", "DICOMDIR")); err == nil {
		wantSkipped["media/DICOMDIR"] = SkipDICOMDIR
	}
	if !reflect.DeepEqual(skipped, wantSkipped) {
		t.Errorf("skipped %v, want %v", skipped, wantSkipped)
	}
	for _, k := range p.Skipped {
		if k.Reason == SkipRepeated && filepath.Base(k.Other) != "CT_small.dcm" {
			t.Errorf("the repeated file names %q as its original", k.Other)
		}
	}
	// The corpus CT names its patient; the plan holds none of it.
	for _, s := range p.Studies {
		if strings.Contains(s.Description+s.Date, "Doe") || strings.Contains(s.Description, "^") {
			t.Errorf("a study shows a person's name: %+v", s)
		}
	}
}

// TestScanRefusesAPathThatIsNotThere guards the scan's one hard error: a
// path that names nothing is Invalid, so a mistyped folder is not taken
// for an empty one.
func TestScanRefusesAPathThatIsNotThere(t *testing.T) {
	_, err := Scan(t.Context(), []string{filepath.Join(t.TempDir(), "missing")}, ScanOptions{})
	if fault.KindOf(err) != fault.Invalid || !strings.Contains(err.Error(), "no such file or folder") {
		t.Fatalf("a missing path: %v", err)
	}
}

// TestFitLeavesOutFilesTheReceiverWouldNotKeep guards Fit: a file larger
// than the receiver's file bound is skipped as too_large, and a study left
// with no file leaves the plan.
func TestFitLeavesOutFilesTheReceiverWouldNotKeep(t *testing.T) {
	dir := t.TempDir()
	copyCorpus(t, dir, "CT_small.dcm", "ct2n-6293.dcm")
	p := planOf(t, dir)
	ctSize := p.Studies[1].Files[0].Size
	p.Fit(ctSize - 1)
	if len(p.Studies) != 1 || p.Studies[0].UID != ctSeriesStudy {
		t.Fatalf("after Fit the studies are %+v", p.Studies)
	}
	if len(p.Skipped) != 1 || p.Skipped[0].Reason != SkipTooLarge {
		t.Fatalf("after Fit the skipped files are %+v", p.Skipped)
	}
	if b := (Receiver{MaxFileBytes: 1 << 30, MaxRequestBytes: 1 << 20}).FileBound(); b != 1<<20-requestOverhead {
		t.Errorf("a request bound below the file bound bounds a file to %d", b)
	}
}

// TestRequestsSplitByBytesAndParts guards the splitting of a study into
// requests: never more parts or bytes than the bounds, in order, and a
// file larger than the byte bound alone in its own request.
func TestRequestsSplitByBytesAndParts(t *testing.T) {
	files := []File{{Size: 40}, {Size: 40}, {Size: 40}, {Size: 500}, {Size: 10}, {Size: 10}, {Size: 10}}
	got := Requests(files, 100, 2)
	want := [][]int{{0, 1}, {2}, {3}, {4, 5}, {6}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("requests %v, want %v", got, want)
	}
	if got := Requests(files, 1000, 10); !reflect.DeepEqual(got, [][]int{{0, 1, 2, 3, 4, 5, 6}}) {
		t.Fatalf("one request: %v", got)
	}
	if got := Requests(nil, 100, 2); got != nil {
		t.Fatalf("no file: %v", got)
	}
}

// TestSendSendsEachStudyWithTheKey guards a plain send through the STOW-RS
// client: each study goes to its own resource in requests within the
// bounds, every request carries the key as a bearer token, every file
// arrives whole and is reported stored, and the server's clock is read
// from the answer.
func TestSendSendsEachStudyWithTheKey(t *testing.T) {
	dir := t.TempDir()
	copyCorpus(t, dir, "CT_small.dcm", "ct2n-6293.dcm", "ct2n-6924.dcm", "ct5n-2062.dcm", "MR_small.dcm")
	p := planOf(t, dir)
	f := newFakeSTOW(t)
	var studies []string
	f.answer = func(_ int, parts []stowPart, w http.ResponseWriter, r *http.Request) bool {
		if parts != nil {
			studies = append(studies, strings.TrimPrefix(r.URL.Path, "/tenants/lab1/dicom-web/studies/"))
		}
		return false
	}
	sent, err := Send(t.Context(), f.store(t), p, SendOptions{MaxParts: 2, Parallel: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomes(p, sent); strings.Count(got, "=stored") != 5 {
		t.Fatalf("outcomes: %s", got)
	}
	reqs := f.requests()
	if len(reqs) != 4 || sent.Requests != 4 || sent.Retries != 0 {
		t.Fatalf("%d requests (%d counted, %d retries), want 4: two of the CT series, one CT, one MR", len(reqs), sent.Requests, sent.Retries)
	}
	for _, k := range f.keys {
		if k != "Bearer nopacs_k00000000001_SSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSS" {
			t.Errorf("a request carried the key header %q", k)
		}
	}
	for i, st := range p.Studies {
		for _, fl := range st.Files {
			found := false
			for _, r := range reqs {
				for _, part := range r {
					found = found || (part.uid == fl.SOPInstanceUID && int64(part.size) == fl.Size)
				}
			}
			if !found {
				t.Errorf("study %d: %s did not arrive whole", i, filepath.Base(fl.Path))
			}
		}
	}
	if want := []string{ctSeriesStudy, ctSeriesStudy, ctSmallStudy, mrStudy}; !reflect.DeepEqual(studies, want) {
		t.Errorf("requests went to studies %v, want %v", studies, want)
	}
	if sent.Since.IsZero() || time.Since(sent.Since) > time.Minute || sent.Since.After(time.Now()) {
		t.Errorf("the server's clock read as %v", sent.Since)
	}
}

// TestSendWaitsOutABusyServer guards the waits a server asks for: a 503
// with Retry-After 7 and a 429 with Retry-After 3 are each waited out for
// exactly that long, and the request is sent again until it is stored; a
// wait longer than MaxWait (two days asked) is cut to it, never read as no
// wait.
func TestSendWaitsOutABusyServer(t *testing.T) {
	dir := t.TempDir()
	copyCorpus(t, dir, "CT_small.dcm")
	p := planOf(t, dir)
	f := newFakeSTOW(t)
	f.answer = func(n int, parts []stowPart, w http.ResponseWriter, _ *http.Request) bool {
		if parts != nil {
			return false
		}
		switch n {
		case 0:
			w.Header().Set("Retry-After", "7")
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return true
		case 1:
			w.Header().Set("Retry-After", "3")
			http.Error(w, "too many", http.StatusTooManyRequests)
			return true
		case 2:
			w.Header().Set("Retry-After", "172800")
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return true
		}
		return false
	}
	w := &waits{}
	o := SendOptions{MaxWait: time.Minute}
	o.test.wait = w.wait
	sent, err := Send(t.Context(), f.store(t), p, o)
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomes(p, sent); got != "CT_small.dcm=stored" {
		t.Fatalf("outcome: %s", got)
	}
	if got := w.all(); got != "[7s 3s 1m0s]" {
		t.Errorf("waits %s, want [7s 3s 1m0s]", got)
	}
	if sent.Retries != 3 || len(f.requests()) != 4 {
		t.Errorf("%d retries over %d requests, want 3 over 4", sent.Retries, len(f.requests()))
	}
}

// TestSendRepeatsARequestAfterACutConnection guards an interrupted upload:
// a connection cut in the middle of a request's body is not taken as an
// answer; the same files are sent again, whole, and stored, and the cut
// request kept nothing at the server.
func TestSendRepeatsARequestAfterACutConnection(t *testing.T) {
	dir := t.TempDir()
	copyCorpus(t, dir, "ct2n-6293.dcm", "ct2n-6924.dcm", "ct5n-2062.dcm")
	p := planOf(t, dir)
	f := newFakeSTOW(t)
	f.answer = func(n int, parts []stowPart, w http.ResponseWriter, r *http.Request) bool {
		if parts == nil && n == 0 {
			cut(w, r)
			return true
		}
		return false
	}
	w := &waits{}
	o := SendOptions{}
	o.test.wait = w.wait
	sent, err := Send(t.Context(), f.store(t), p, o)
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomes(p, sent); strings.Count(got, "=stored") != 3 {
		t.Fatalf("outcomes: %s", got)
	}
	reqs := f.requests()
	if len(reqs) != 2 || len(reqs[0]) != 0 || len(reqs[1]) != 3 || sent.Retries != 1 {
		t.Fatalf("requests %v with %d retries: want a cut one that kept nothing, then the three files", reqs, sent.Retries)
	}
	if got := w.all(); got != "[1s]" {
		t.Errorf("waits before sending again: %s", got)
	}
}

// TestSendGivesUpOnAServerThatNeverAnswers guards the bound on repeats: a
// request whose connection is cut every time is sent DefaultAttempts times
// and its files are reported unconfirmed with the reason, never lost.
func TestSendGivesUpOnAServerThatNeverAnswers(t *testing.T) {
	dir := t.TempDir()
	copyCorpus(t, dir, "CT_small.dcm")
	p := planOf(t, dir)
	f := newFakeSTOW(t)
	f.answer = func(_ int, parts []stowPart, w http.ResponseWriter, r *http.Request) bool {
		if parts == nil {
			cut(w, r)
			return true
		}
		return false
	}
	o := SendOptions{}
	o.test.wait = (&waits{}).wait
	sent, err := Send(t.Context(), f.store(t), p, o)
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomes(p, sent); got != "CT_small.dcm=unconfirmed(the connection was lost (5 tries))" {
		t.Fatalf("outcome: %s", got)
	}
	if n := len(f.requests()); n != DefaultAttempts {
		t.Errorf("%d requests, want %d", n, DefaultAttempts)
	}
}

// TestSendReadsEachInstancesAnswer guards the account of each instance
// (PS3.18 10.5.3): a file the answer refuses is refused with its Failure
// Reason in words, and one the answer does not list is sent once more by
// itself before it is reported.
func TestSendReadsEachInstancesAnswer(t *testing.T) {
	dir := t.TempDir()
	copyCorpus(t, dir, "ct2n-6293.dcm", "ct2n-6924.dcm", "ct5n-2062.dcm")
	p := planOf(t, dir)
	files := p.Studies[0].Files
	f := newFakeSTOW(t)
	f.answer = func(n int, parts []stowPart, w http.ResponseWriter, _ *http.Request) bool {
		if parts == nil || n != 0 {
			return false
		}
		// The first is stored, the second refused, the third not listed.
		writeAnswer(w, http.StatusAccepted, parts[:1], map[string]uint16{files[1].SOPInstanceUID: 0x0111})
		return true
	}
	sent, err := Send(t.Context(), f.store(t), p, SendOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r := sent.Results[0]
	if r[0].Outcome != Stored || r[1].Outcome != Refused || r[1].Reason != 0x0111 || !strings.Contains(r[1].Detail, "duplicate SOP instance") ||
		!strings.Contains(r[1].Detail, "(0111H)") || r[2].Outcome != Stored {
		t.Fatalf("outcomes: %s", outcomes(p, sent))
	}
	reqs := f.requests()
	if len(reqs) != 2 || len(reqs[1]) != 1 || reqs[1][0].uid != files[2].SOPInstanceUID {
		t.Errorf("the file not listed was not sent again by itself: %v", reqs)
	}
}

// TestSendStopsWhenTheKeyIsRefused guards the end of a send whose key the
// server refuses: a 403 ends it with a Denied error that names the
// receiver, and every file is reported not sent.
func TestSendStopsWhenTheKeyIsRefused(t *testing.T) {
	dir := t.TempDir()
	copyCorpus(t, dir, "CT_small.dcm", "MR_small.dcm")
	p := planOf(t, dir)
	f := newFakeSTOW(t)
	f.answer = func(_ int, parts []stowPart, w http.ResponseWriter, _ *http.Request) bool {
		if parts != nil {
			return false
		}
		http.Error(w, "no stow receiver of the tenant takes requests from this key", http.StatusForbidden)
		return true
	}
	sent, err := Send(t.Context(), f.store(t), p, SendOptions{Receiver: Receiver{Name: "web"}, Parallel: 1})
	if fault.KindOf(err) != fault.Denied || !strings.Contains(err.Error(), "receiver web must be enabled and list it") {
		t.Fatalf("a refused key: %v", err)
	}
	if got := outcomes(p, sent); strings.Count(got, "=not_sent") != 2 {
		t.Fatalf("outcomes: %s", got)
	}
}

// TestSendStopsBetweenRequests guards a stop (Ctrl-C): the request in
// flight is answered, no other starts, and the files not sent are
// reported so, with Stopped set, so running the upload again sends them.
func TestSendStopsBetweenRequests(t *testing.T) {
	dir := t.TempDir()
	copyCorpus(t, dir, "ct2n-6293.dcm", "ct2n-6924.dcm", "ct5n-2062.dcm")
	p := planOf(t, dir)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := newFakeSTOW(t)
	f.answer = func(n int, parts []stowPart, _ http.ResponseWriter, _ *http.Request) bool {
		if parts != nil && n == 0 {
			cancel()
		}
		return false
	}
	sent, err := Send(ctx, f.store(t), p, SendOptions{MaxParts: 1, Parallel: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !sent.Stopped || len(f.requests()) != 1 {
		t.Fatalf("stopped %v after %d requests", sent.Stopped, len(f.requests()))
	}
	if got := outcomes(p, sent); strings.Count(got, "=stored") != 1 || strings.Count(got, "=not_sent") != 2 {
		t.Fatalf("outcomes: %s", got)
	}
}

// TestChooseFindsTheReceiverForTheKey guards the choice of receiver: the
// one that lists the key is taken; none says what an admin runs; several
// ask for --receiver; a named one that does not list the key, the local
// operator, a disabled receiver (named with the command that enables it)
// and a masked key at a receiver that archives as received are refused
// before anything is sent.
func TestChooseFindsTheReceiverForTheKey(t *testing.T) {
	who := Caller{KeyID: "k1"}
	web := Receiver{Name: "web", Listed: true, Enabled: true}
	other := Receiver{Name: "other"}
	if r, err := Choose([]Receiver{other, web}, "", "lab1", who); err != nil || r.Name != "web" {
		t.Fatalf("one listed: %v %v", r, err)
	}
	cases := []struct {
		all  []Receiver
		name string
		who  Caller
		kind fault.Kind
		text string
	}{
		{[]Receiver{other}, "", who, fault.NotFound, "nopacs receiver create lab1 upload --type stow --storage STORAGE --allow-key k1 --enabled"},
		{[]Receiver{web, {Name: "web2", Listed: true, Enabled: true}}, "", who, fault.Invalid, "(web, web2): name one with --receiver"},
		{[]Receiver{web, other}, "other", who, fault.NotFound, "nopacs receiver update lab1 other --allow-key k1"},
		{[]Receiver{web}, "nope", who, fault.NotFound, "no STOW-RS receiver named nope"},
		{[]Receiver{web}, "", Caller{}, fault.Unauthenticated, "not the local socket"},
		{[]Receiver{{Name: "raw", Listed: true, Enabled: true, AsReceived: true}}, "", Caller{KeyID: "k1", Masked: true}, fault.Denied, "only through a receiver that de-identifies"},
		{[]Receiver{{Name: "off", Listed: true}}, "", who, fault.Precondition, "nopacs receiver update lab1 off --enabled"},
		{[]Receiver{web, {Name: "off", Listed: true}}, "off", who, fault.Precondition, "is disabled"},
	}
	for _, c := range cases {
		_, err := Choose(c.all, c.name, "lab1", c.who)
		if fault.KindOf(err) != c.kind || !strings.Contains(err.Error(), c.text) {
			t.Errorf("Choose(%v, %q, %+v): %v, want %v holding %q", c.all, c.name, c.who, err, c.kind, c.text)
		}
	}
}

// TestBuildCountsEveryOutcome guards the report: the totals add up the
// answers and the receptions, each file not taken is listed with its path
// and words, a reception is matched to its study by UID, and Whole is
// false while anything is left for a person.
func TestBuildCountsEveryOutcome(t *testing.T) {
	p := &Plan{Studies: []Study{{UID: "1.2.3", Files: []File{{Path: "a", Size: 1}, {Path: "b", Size: 2}}, Bytes: 3}}}
	sent := &Sent{Results: [][]FileResult{{{Outcome: Stored}, {Outcome: Refused, Reason: 0x0111, Detail: FailureWords(0x0111)}}}}
	followed := &Followed{Receptions: []Reception{{ID: "rc-1", StudyUID: "1.2.3", Ended: true, Archived: 1, Held: []Held{}}}}
	r := Build("lab1", Receiver{Name: "web"}, p, sent, followed)
	if r.Totals.Stored != 1 || r.Totals.Refused != 1 || r.Totals.Archived != 1 || r.Whole() {
		t.Fatalf("totals %+v, whole %v", r.Totals, r.Whole())
	}
	if len(r.Studies[0].Issues) != 1 || r.Studies[0].Issues[0].Path != "b" || !reflect.DeepEqual(r.Studies[0].Receptions, []string{"rc-1"}) {
		t.Fatalf("study report %+v", r.Studies[0])
	}
	sent.Results[0][1] = FileResult{Outcome: Stored}
	if r := Build("lab1", Receiver{}, p, sent, followed); !r.Whole() {
		t.Errorf("every file archived is not whole: %+v", r.Totals)
	}
}
