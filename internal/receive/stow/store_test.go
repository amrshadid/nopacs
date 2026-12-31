// SPDX-License-Identifier: Apache-2.0

package stow

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// uidsOf reads a corpus file's SOP Class, SOP Instance and Series UIDs.
func uidsOf(t *testing.T, b []byte) (class, instance, seriesUID string) {
	t.Helper()
	h, err := header.Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	class, _ = h.UID(header.SOPClassUID)
	instance, _ = h.UID(header.SOPInstanceUID)
	seriesUID, _ = h.UID(header.SeriesUID)
	return class, instance, seriesUID
}

// TestServeStoresEveryPartAsSent guards the plain case: a study of seven
// instances sent into its study is answered 200 in DICOM JSON, each
// instance listed with its WADO-RS Retrieve URL and the study's own, and
// each part handed to the pipeline byte for byte as sent, with what the
// part's header says it is and who sent it.
func TestServeStoresEveryPartAsSent(t *testing.T) {
	r := newRig(t, 1<<20, 1<<24, nil)
	var bodies [][]byte
	for _, n := range ctFiles {
		bodies = append(bodies, corpus(t, n))
	}
	body, ct := multipartBody(t, dicomParts(bodies...))
	w, res := r.serve(ctStudy, body, ct)
	if w.Code != http.StatusOK || res.Status != http.StatusOK || res.Stored != 7 || res.Refused != 0 {
		t.Fatalf("answer %d %+v: %s", w.Code, res, w.Body)
	}
	if got := w.Header().Get("Content-Type"); got != "application/dicom+json" {
		t.Errorf("Content-Type %q", got)
	}
	a := readAnswer(t, w.Body.Bytes())
	if a.studyURL != "http://archive.test/tenants/lab1/dicom-web/studies/"+ctStudy || len(a.stored) != 7 || len(a.failed) != 0 {
		t.Fatalf("answer %+v", a)
	}
	got := r.sink.stored()
	for i, b := range bodies {
		class, instance, seriesUID := uidsOf(t, b)
		want := storedItem{class: class, instance: instance,
			url: "http://archive.test/tenants/lab1/dicom-web/studies/" + ctStudy + "/series/" + seriesUID + "/instances/" + instance}
		if a.stored[i] != want {
			t.Errorf("item %d: %+v, want %+v", i, a.stored[i], want)
		}
		if !bytes.Equal(got[i], b) {
			t.Errorf("part %d reached the pipeline as %d bytes, not the %d sent", i, len(got[i]), len(b))
		}
		told := r.sink.told[i]
		if told.Receiver != "web" || told.SOPInstanceUID != instance || told.SOPClassUID != class ||
			told.Caller.Address != "192.0.2.7:51234" || told.Association != "req-1" || told.TransferSyntaxUID == "" ||
			told.StudyUID != ctStudy || told.SeriesUID != seriesUID {
			t.Errorf("part %d was told as %+v", i, told)
		}
	}
}

// TestServeAtAReceiverThatDeidentifiesAnswersNoRetrieveURL guards the
// answer of a receiver that de-identifies: the instances are archived
// under remapped UIDs, so neither an instance's Retrieve URL nor the
// study's is given (a URL by the remapped UIDs would hand the sender the
// mapping); each stored instance is still listed by the class and the SOP
// Instance UID it was sent with, and the request is answered 200.
func TestServeAtAReceiverThatDeidentifiesAnswersNoRetrieveURL(t *testing.T) {
	r := newRig(t, 1<<20, 1<<24, func(c *Config) { c.Receiver.Profile = tenant.ProfileRef{Name: "research", Version: 1} })
	var bodies [][]byte
	for _, n := range ctFiles[:2] {
		bodies = append(bodies, corpus(t, n))
	}
	body, ct := multipartBody(t, dicomParts(bodies...))
	w, res := r.serve(ctStudy, body, ct)
	if w.Code != http.StatusOK || res.Stored != 2 {
		t.Fatalf("answer %d %+v: %s", w.Code, res, w.Body)
	}
	if bytes.Contains(w.Body.Bytes(), []byte(`"00081190"`)) || bytes.Contains(w.Body.Bytes(), []byte("/studies/")) {
		t.Fatalf("the answer holds a Retrieve URL: %s", w.Body)
	}
	a := readAnswer(t, w.Body.Bytes())
	if a.studyURL != "" || len(a.stored) != 2 {
		t.Fatalf("answer %+v", a)
	}
	for i, b := range bodies {
		class, instance, _ := uidsOf(t, b)
		if want := (storedItem{class: class, instance: instance}); a.stored[i] != want {
			t.Errorf("item %d: %+v, want %+v", i, a.stored[i], want)
		}
	}
}

// TestServeDecidesEachPart guards a request of good and bad parts into a
// study: a part of another study is refused A900H, one larger than the
// receiver's largest file A700H (handed to the pipeline, which refuses it
// for its size and records it), one that is not DICOM and one of another
// media type listed with empty UIDs and C000H; the others are stored, and
// the answer is 202 with both sequences.
func TestServeDecidesEachPart(t *testing.T) {
	big := corpus(t, "liver_1frame.dcm")
	r := newRig(t, int64(len(big))-1, 1<<24, nil)
	good := corpus(t, "ct5n-2062.dcm")
	other := corpus(t, "MR_small.dcm")
	parts := append(dicomParts(good, other, big, []byte("this is not a DICOM file")), part{contentType: "text/plain", body: good})
	body, ct := multipartBody(t, parts)
	w, res := r.serve(ctStudy, body, ct)
	if w.Code != http.StatusAccepted || res.Stored != 1 || res.Refused != 4 {
		t.Fatalf("answer %d %+v: %s", w.Code, res, w.Body)
	}
	a := readAnswer(t, w.Body.Bytes())
	oc, oi, _ := uidsOf(t, other)
	bc, bi, _ := uidsOf(t, big)
	want := []failedItem{{oc, oi, ReasonDoesNotMatch}, {bc, bi, ReasonOutOfResources}, {"", "", ReasonCannotUnderstand}, {"", "", ReasonCannotUnderstand}}
	if len(a.stored) != 1 || len(a.failed) != 4 || a.failed[0] != want[0] || a.failed[1] != want[1] || a.failed[2] != want[2] || a.failed[3] != want[3] {
		t.Fatalf("answer %+v, want failed %+v", a, want)
	}
	if got := r.sink.stored(); len(got) != 1 || !bytes.Equal(got[0], good) {
		t.Errorf("the pipeline kept %d files, want the good one", len(got))
	}
}

// TestServeAnswersAnUnreadablePart guards the answer for a request whose
// only part has no readable UIDs: 409 with a Failed SOP Sequence item
// holding C000H (never an empty object), a warning header, and a note for
// the audit entry that names the count and the code.
func TestServeAnswersAnUnreadablePart(t *testing.T) {
	r := newRig(t, 1<<20, 1<<24, nil)
	body, ct := multipartBody(t, dicomParts([]byte("this is not a DICOM file")))
	w, res := r.serve("", body, ct)
	a := readAnswer(t, w.Body.Bytes())
	if w.Code != http.StatusConflict || len(a.failed) != 1 || a.failed[0].reason != ReasonCannotUnderstand {
		t.Fatalf("answer %d %s", w.Code, w.Body)
	}
	if got := w.Header().Get("Warning"); !strings.Contains(got, "without UIDs") {
		t.Errorf("Warning header %q", got)
	}
	if res.Note != "1 refused: 1 with C000H" {
		t.Errorf("note %q", res.Note)
	}
}

// TestServeAllRefusedIsConflict guards 409 when no part was stored, and
// 202 against 200 when a part is refused without being listed.
func TestServeAllRefusedIsConflict(t *testing.T) {
	r := newRig(t, 1<<20, 1<<24, nil)
	body, ct := multipartBody(t, dicomParts(corpus(t, "MR_small.dcm")))
	if w, res := r.serve(ctStudy, body, ct); w.Code != http.StatusConflict || res.Stored != 0 || res.Refused != 1 {
		t.Errorf("one part of another study: %d %+v", w.Code, res)
	}
	body, ct = multipartBody(t, dicomParts(corpus(t, "ct5n-2062.dcm"), []byte("junk")))
	if w, _ := r.serve("", body, ct); w.Code != http.StatusAccepted {
		t.Errorf("a good part and an unreadable one: %d, want 202", w.Code)
	}
	r.sink.refuse = true
	body, ct = multipartBody(t, dicomParts(corpus(t, "ct5n-2062.dcm")))
	w, _ := r.serve("", body, ct)
	if a := readAnswer(t, w.Body.Bytes()); w.Code != http.StatusConflict || len(a.failed) != 1 || a.failed[0].reason != ReasonOutOfResources {
		t.Errorf("a part the pipeline refused: %d %+v, want 409 with A700H", w.Code, a)
	}
}

// TestServeRefusesTheWholeRequest guards the refusals of a request as a
// whole, each before any part is handed on: another media type 415,
// metadata with bulk data 415, no boundary 400, no part 400, a client
// that takes no JSON 406, and the archive unable to take files 503 with
// the caller reported to the receiver's health.
func TestServeRefusesTheWholeRequest(t *testing.T) {
	var reported atomic.Value
	refusing := atomic.Bool{}
	r := newRig(t, 1<<20, 1<<24, func(c *Config) {
		c.Refusal = func() tenant.AssociationFailure {
			if refusing.Load() {
				return tenant.FailureNearlyFull
			}
			return ""
		}
		c.Report = func(f tenant.AssociationFailure, g tenant.GroupCaller) { reported.Store(g.Address + " " + string(f)) }
	})
	body, ct := multipartBody(t, dicomParts(corpus(t, "ct5n-2062.dcm")))
	empty, emptyCT := multipartBody(t, nil)
	for _, c := range []struct {
		name, contentType string
		body              []byte
		want              int
	}{
		{"application/dicom alone", "application/dicom", body, http.StatusUnsupportedMediaType},
		{"metadata and bulk data", strings.Replace(ct, "application/dicom", "application/dicom+json", 1), body, http.StatusUnsupportedMediaType},
		{"no boundary", `multipart/related; type="application/dicom"`, body, http.StatusBadRequest},
		{"no part", emptyCT, empty, http.StatusBadRequest},
		{"not multipart at all", "multipart/related; boundary=x", []byte("garbage"), http.StatusBadRequest},
	} {
		w, res := r.serve("", c.body, c.contentType)
		if w.Code != c.want || res.Reason == "" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
			t.Errorf("%s: %d %+v, want %d", c.name, w.Code, res, c.want)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Accept", "application/dicom+xml")
	w := httptest.NewRecorder()
	if res := r.ep.Serve(context.Background(), w, req, Request{}); res.Status != http.StatusNotAcceptable {
		t.Errorf("a client that takes no JSON: %d", res.Status)
	}
	refusing.Store(true)
	w2, _ := r.serve("", body, ct)
	if w2.Code != http.StatusServiceUnavailable || reported.Load() != "192.0.2.7 "+string(tenant.FailureNearlyFull) {
		t.Errorf("a full archive: %d, reported %v", w2.Code, reported.Load())
	}
	if n := len(r.sink.stored()); n != 0 {
		t.Errorf("%d files reached the pipeline", n)
	}
}

// TestServeNamesTheGateOfA503 guards that every 503 keeps Retry-After and
// says its gate in a stable header token and in its own words, so a client
// can stop for a disk below its reserve (which does not clear by itself)
// and keep waiting for a rebuild or a switch.
func TestServeNamesTheGateOfA503(t *testing.T) {
	var gate atomic.Value
	gate.Store(tenant.GateStorageNearlyFull)
	r := newRig(t, 1<<20, 1<<24, func(c *Config) {
		c.Refuse = func() (tenant.AssociationFailure, tenant.RefusalGate) {
			return tenant.FailureNearlyFull, gate.Load().(tenant.RefusalGate)
		}
	})
	body, ct := multipartBody(t, dicomParts(corpus(t, "ct5n-2062.dcm")))
	for _, c := range []struct {
		gate  tenant.RefusalGate
		words string
	}{
		{tenant.GateStorageNearlyFull, "the archive's storage is below its free-space reserve; free space or raise the reserve, then send again"},
		{tenant.GateIncomingNearlyFull, "the incoming area is below its free-space reserve; free space or raise the reserve, then send again"},
		{tenant.GateRebuilding, "the catalog is being rebuilt; send again later"},
		{tenant.GateSwitching, "the storage is switching to its replica; send again later"},
		{tenant.GateOverLimit, "the tenant is over its incoming limit; send again later"},
	} {
		gate.Store(c.gate)
		w, _ := r.serve("", body, ct)
		if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "60" ||
			w.Header().Get(RefusalReasonHeader) != string(c.gate) || strings.TrimSpace(w.Body.String()) != c.words {
			t.Errorf("%s: %d %q %q %q", c.gate, w.Code, w.Header().Get("Retry-After"), w.Header().Get(RefusalReasonHeader), w.Body)
		}
	}
	if n := len(r.sink.stored()); n != 0 {
		t.Errorf("%d files reached the pipeline", n)
	}
}

// TestServeTakesFailureAndGateFromOneReading guards that the failure
// reported to the receiver's health and the gate sent to the caller come
// from the one answer of Refuse, never from two readings that a change of
// state could split: Refusal, when Refuse is set, is not asked.
func TestServeTakesFailureAndGateFromOneReading(t *testing.T) {
	var reported atomic.Value
	r := newRig(t, 1<<20, 1<<24, func(c *Config) {
		c.Refusal = func() tenant.AssociationFailure { return tenant.FailureNearlyFull }
		c.Refuse = func() (tenant.AssociationFailure, tenant.RefusalGate) {
			return tenant.FailureTenantNotReady, tenant.GateRebuilding
		}
		c.Report = func(f tenant.AssociationFailure, _ tenant.GroupCaller) { reported.Store(string(f)) }
	})
	body, ct := multipartBody(t, dicomParts(corpus(t, "ct5n-2062.dcm")))
	w, _ := r.serve("", body, ct)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get(RefusalReasonHeader) != "rebuilding" ||
		reported.Load() != string(tenant.FailureTenantNotReady) {
		t.Errorf("%d header %q reported %v", w.Code, w.Header().Get(RefusalReasonHeader), reported.Load())
	}
}

// TestServeRequestPastItsLimit guards 413 for a request larger than the
// receiver's largest request, and that the part sent whole before the
// limit is kept, being durable and owed.
func TestServeRequestPastItsLimit(t *testing.T) {
	a, b := corpus(t, "ct5n-2062.dcm"), corpus(t, "liver_1frame.dcm")
	r := newRig(t, 1<<20, int64(len(a)+len(b)/2), nil)
	body, ct := multipartBody(t, dicomParts(a, b))
	w, res := r.serve("", body, ct)
	if w.Code != http.StatusRequestEntityTooLarge || res.Stored != 1 {
		t.Fatalf("answer %d %+v: %s", w.Code, res, w.Body)
	}
	if got := r.sink.stored(); len(got) != 1 || !bytes.Equal(got[0], a) {
		t.Errorf("the pipeline kept %d files, want the first", len(got))
	}
}

// TestServeAPartPastThePrefixBound guards a part read up to the prefix
// bound without giving its identity: refused, and nothing of it kept.
func TestServeAPartPastThePrefixBound(t *testing.T) {
	r := newRig(t, 1<<30, 1<<30, nil)
	// A preamble and DICM prefix, then zeros past maxPrefix: no file meta
	// information or UID is ever read.
	src := corpus(t, "ct5n-2062.dcm")
	body, ct := multipartBody(t, dicomParts(append(src[:132:132], bytes.Repeat([]byte{0}, maxPrefix+10)...)))
	w, res := r.serve("", body, ct)
	if w.Code != http.StatusConflict || res.Refused != 1 || len(r.sink.stored()) != 0 {
		t.Errorf("answer %d %+v", w.Code, res)
	}
}

// TestServeCutsAStalledClient guards the read stall bound: a client that
// sends part of a body and then nothing is cut once a read waits longer
// than the bound, and the part it had not finished is not kept.
func TestServeCutsAStalledClient(t *testing.T) {
	r := newRig(t, 1<<20, 1<<24, func(c *Config) { c.ReadStall = 200 * time.Millisecond })
	results := make(chan Result, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		results <- r.ep.Serve(req.Context(), w, req, Request{Base: "http://x"})
	}))
	defer srv.Close()
	body, ct := multipartBody(t, dicomParts(corpus(t, "ct5n-2062.dcm")))
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	head := "POST / HTTP/1.1\r\nHost: x\r\nContent-Type: " + ct + "\r\nContent-Length: " + itoa(len(body)) + "\r\n\r\n"
	if _, err := io.WriteString(conn, head); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(body[:len(body)/2]); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-results:
		if res.Status != http.StatusRequestTimeout || res.Stored != 0 {
			t.Errorf("a stalled client: %+v", res)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a stalled client was not cut")
	}
	if n := len(r.sink.stored()); n != 0 {
		t.Errorf("%d files of a stalled request were kept", n)
	}
}

// itoa writes n in decimal.
func itoa(n int) string {
	var b [20]byte
	i := len(b)
	for {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
		if n == 0 {
			return string(b[i:])
		}
	}
}

// TestServeRefusesAPartTheTenantHoldsOtherwise guards the answer for a part
// whose SOP Instance UID the archive holds as another file: the pipeline
// says so, and the part is listed failed with 0111H, Duplicate SOP Instance,
// not stored, while the other parts are stored. Asking is part of the
// arrival: the endpoint always does.
func TestServeRefusesAPartTheTenantHoldsOtherwise(t *testing.T) {
	r := newRig(t, 1<<20, 1<<24, nil)
	held := corpus(t, "ct5n-2062.dcm")
	_, heldInstance, _ := uidsOf(t, held)
	r.sink.conflict = map[string]receive.Conflict{heldInstance: receive.ConflictDifferentFile}
	body, ct := multipartBody(t, dicomParts(held, corpus(t, "ct5n-2392.dcm")))
	w, res := r.serve(ctStudy, body, ct)
	if w.Code != http.StatusAccepted || res.Stored != 1 || res.Refused != 1 {
		t.Fatalf("answer %d %+v: %s", w.Code, res, w.Body)
	}
	a := readAnswer(t, w.Body.Bytes())
	hc, hi, _ := uidsOf(t, held)
	if len(a.stored) != 1 || len(a.failed) != 1 || a.failed[0] != (failedItem{hc, hi, ReasonDuplicateInstance}) {
		t.Fatalf("answer %+v, want the held part failed with 0111H and one stored", a)
	}
	for _, told := range r.sink.told {
		if !told.ReportConflict {
			t.Error("a part was handed over without asking to be told of a conflict")
		}
	}
}

// TestServeRunsBeforeAheadOfTheFirstPart guards Request.Before: it runs once,
// just before the first part the pipeline could keep, with no part handed over
// yet, though parts refused come before it; and its error ends the request with
// no part kept and nothing written, for the route to answer.
func TestServeRunsBeforeAheadOfTheFirstPart(t *testing.T) {
	r := newRig(t, 1<<20, 1<<24, nil)
	parts := append(dicomParts([]byte("not a file"), corpus(t, "MR_small.dcm")), dicomParts(corpus(t, ctFiles[0]), corpus(t, ctFiles[1]))...)
	body, contentType := multipartBody(t, parts)
	refusal := errors.New("not under these labels")
	runs := 0
	w, res := r.serveBefore(ctStudy, body, contentType, func(context.Context) error { runs++; return refusal })
	if w.Header().Get("Connection") != "close" {
		t.Error("the connection of a request ended part way is kept, with a read deadline that has passed")
	}
	if !errors.Is(res.Err, refusal) || !res.Unanswered || res.Stored != 0 || runs != 1 || w.Body.Len() != 0 || len(r.sink.stored()) != 0 {
		t.Errorf("a request Before refuses: %+v after %d runs, wrote %q, kept %d files", res, runs, w.Body, len(r.sink.stored()))
	}
	runs, kept := 0, -1
	w, res = r.serveBefore(ctStudy, body, contentType, func(context.Context) error {
		runs, kept = runs+1, len(r.sink.stored())
		return nil
	})
	if w.Code != http.StatusAccepted || res.Stored != 2 || res.Refused != 2 || runs != 1 || kept != 0 {
		t.Errorf("a request taken: %d %+v, Before ran %d times with %d files kept", w.Code, res, runs, kept)
	}
}

// TestServeRunsNoBeforeForWhatIsNotKept guards that a request none of whose
// parts could be kept never runs Request.Before, whose effect would outlive it:
// a file of another study, no part, a body that is not multipart or ends inside
// its first part, a file past the receiver's largest, a request past its bound
// and one of another media type.
func TestServeRunsNoBeforeForWhatIsNotKept(t *testing.T) {
	file := corpus(t, ctFiles[0])
	one, contentType := multipartBody(t, dicomParts(file))
	two, twoType := multipartBody(t, dicomParts(file, corpus(t, ctFiles[1])))
	other, otherType := multipartBody(t, dicomParts(corpus(t, "MR_small.dcm")))
	empty, emptyType := multipartBody(t, nil)
	for _, c := range []struct {
		what                string
		maxFile, maxRequest int64
		body                []byte
		contentType         string
		status              int
	}{
		{"a file of another study", 1 << 20, 1 << 24, other, otherType, http.StatusConflict},
		{"no part", 1 << 20, 1 << 24, empty, emptyType, http.StatusBadRequest},
		{"a body that is not multipart", 1 << 20, 1 << 24, []byte("nothing of the kind"), contentType, http.StatusBadRequest},
		{"a body cut inside its first part", 1 << 20, 1 << 24, one[:len(one)/2], contentType, http.StatusBadRequest},
		{"a file past the largest", 1024, 1 << 24, one, contentType, http.StatusConflict},
		{"a request past its bound", 1 << 20, int64(len(two)) - 1, two, twoType, http.StatusRequestEntityTooLarge},
		{"another media type", 1 << 20, 1 << 24, one, "application/dicom", http.StatusUnsupportedMediaType},
	} {
		r := newRig(t, c.maxFile, c.maxRequest, nil)
		runs := 0
		w, res := r.serveBefore(ctStudy, c.body, c.contentType, func(context.Context) error { runs++; return nil })
		if w.Code != c.status || res.Stored != 0 || runs != 0 {
			t.Errorf("%s: %d %+v, want %d, and Before ran %d times", c.what, w.Code, res, c.status, runs)
		}
		// Nothing was read of a request refused by its length: the answer
		// speaks of no instances kept.
		if c.status == http.StatusRequestEntityTooLarge && (res.Reason != phraseTooLong || w.Body.String() != phraseTooLong+"\n") {
			t.Errorf("%s: answered %q", c.what, w.Body)
		}
	}
}
