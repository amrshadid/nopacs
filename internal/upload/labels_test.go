// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestLabelsAreGivenOnEveryRequest guards the headers of an upload's labels:
// the server's names, on every request of every study, each value percent
// encoded; and an upload without labels sends neither header.
func TestLabelsAreGivenOnEveryRequest(t *testing.T) {
	dir := t.TempDir()
	copyCorpus(t, dir, "CT_small.dcm", "MR_small.dcm")
	var mu sync.Mutex
	var got []string
	f := newFakeSTOW(t)
	f.answer = func(_ int, parts []stowPart, w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set(api.LabelsHeader, api.LabelsAccepted)
		if parts != nil {
			mu.Lock()
			got = append(got, strings.Join(r.Header.Values(api.PatientLabelHeader), "|")+"/"+strings.Join(r.Header.Values(api.StudyLabelHeader), "|"))
			mu.Unlock()
		}
		return false
	}
	if _, err := Send(t.Context(), f.labeled(t, Labels{Patient: "P-001", Study: "V.1"}), planOf(t, dir), SendOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "P-001/V.1" || got[1] != "P-001/V.1" {
		t.Errorf("the requests gave the labels %q, want P-001/V.1 twice", got)
	}
	got = nil
	if _, err := Send(t.Context(), f.store(t), planOf(t, dir), SendOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "/" || got[1] != "/" {
		t.Errorf("an upload without labels gave %q", got)
	}
}

// TestLabelsRefusedBeforeSending guards the labels an upload refuses on this
// computer: a study's label for paths of several studies, one patient's label
// for files of two Patient IDs, a receiver that takes no given labels or a
// server that does not know them, and a masked key; a patient's label for the
// studies of one patient is taken. No refusal repeats a Patient ID.
func TestLabelsRefusedBeforeSending(t *testing.T) {
	two, one := t.TempDir(), t.TempDir()
	copyCorpus(t, two, "CT_small.dcm", "MR_small.dcm")
	copyCorpus(t, one, "ct5n-2062.dcm", "ct5n-2392.dcm")
	takes := Receiver{Name: "web", TakesLabels: true}
	for _, c := range []struct {
		what   string
		dir    string
		labels Labels
		rc     Receiver
		who    Caller
		kind   fault.Kind
		says   string
	}{
		{"a study's label, two studies", two, Labels{Patient: "P-001", Study: "V1"}, takes, Caller{}, fault.Invalid, "names one study, and the paths hold 2"},
		{"a patient's label, two patients", two, Labels{Patient: "P-001"}, takes, Caller{}, fault.Invalid, "2 different Patient IDs"},
		{"a receiver that takes none", one, Labels{Patient: "P-001"}, Receiver{Name: "web"}, Caller{}, fault.Precondition, "nopacs receiver update lab1 web --accept-given-labels"},
		{"a masked key", one, Labels{Patient: "P-001"}, takes, Caller{Masked: true}, fault.Denied, "does not give labels"},
	} {
		err := c.labels.Check(planOf(t, c.dir), c.rc, c.who, "lab1")
		if fault.KindOf(err) != c.kind || !strings.Contains(fault.Message(err), c.says) {
			t.Errorf("%s: %v, want %v saying %q", c.what, err, c.kind, c.says)
		}
		if err != nil && (strings.Contains(err.Error(), "1CT1") || strings.Contains(err.Error(), "4MR1")) {
			t.Errorf("%s: the refusal repeats a Patient ID: %v", c.what, err)
		}
	}
	if err := (Labels{Patient: "P-001", Study: "V1"}).Check(planOf(t, one), takes, Caller{}, "lab1"); err != nil {
		t.Errorf("one study of one patient: %v", err)
	}
	if err := (Labels{}).Check(planOf(t, two), Receiver{}, Caller{Masked: true}, "lab1"); err != nil {
		t.Errorf("an upload without labels: %v", err)
	}
	for what, l := range map[string]Labels{"a study's label alone": {Study: "V1"}, "a label with a space": {Patient: "Doe Zed"}, "a study label with a caret": {Patient: "P-001", Study: "Zed^X"}} {
		if err := l.Validate(); fault.KindOf(err) != fault.Invalid || strings.Contains(err.Error(), "Zed") {
			t.Errorf("%s: %v, want it refused and not repeated", what, err)
		}
	}
}

// TestLabelsTheServerDidNotTake guards an upload whose labels a server does not
// know or a proxy drops: the first answer that keeps files and does not say
// "accepted" ends it, saying where those files may be; they count as stored,
// and the rest as not sent. The same answer to an upload without labels is
// whole.
func TestLabelsTheServerDidNotTake(t *testing.T) {
	dir := t.TempDir()
	copyCorpus(t, dir, "ct5n-2062.dcm", "ct5n-2392.dcm", "ct2n-6293.dcm")
	f := newFakeSTOW(t)
	o := SendOptions{MaxParts: 1, Parallel: 1}
	sent, err := Send(t.Context(), f.labeled(t, Labels{Patient: "P-001"}), planOf(t, dir), o)
	if fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "naming rule's labels") || strings.Contains(err.Error(), "P-001") {
		t.Errorf("the upload ended with %v, want it to say where the files may be", err)
	}
	got := map[Outcome]int{}
	for _, r := range sent.Results[0] {
		got[r.Outcome]++
	}
	if got[Stored] != 1 || got[NotSent] != 2 || len(f.requests()) != 1 {
		t.Errorf("%v after %d requests, want one stored, two not sent, one request", got, len(f.requests()))
	}
	if _, err := Send(t.Context(), f.store(t), planOf(t, dir), o); err != nil {
		t.Errorf("without labels: %v", err)
	}
}

// TestLabelsNeedKnownPatients guards a patient's label against files that do
// not say whose they are (no Patient ID, 0010,0020): beside files that have one,
// or in several studies, they may be another person's; in one study they are
// one person's.
func TestLabelsNeedKnownPatients(t *testing.T) {
	study := func(ids ...string) Study {
		s := Study{patients: map[string]bool{}}
		for _, id := range ids {
			s.patients[id] = true
		}
		return s
	}
	for _, c := range []struct {
		what    string
		studies []Study
		says    string
	}{
		{"one study with none", []Study{study("")}, ""},
		{"two studies of one patient", []Study{study("zed-1"), study("zed-1")}, ""},
		{"a study with some", []Study{study("zed-1", "")}, "others have none"},
		{"a study with one, a study with none", []Study{study("zed-1"), study("")}, "others have none"},
		{"two studies with none", []Study{study(""), study("")}, "2 studies have no Patient ID"},
	} {
		err := Labels{Patient: "P-001"}.Check(&Plan{Studies: c.studies}, Receiver{TakesLabels: true}, Caller{}, "lab1")
		if c.says == "" && err != nil || c.says != "" && (fault.KindOf(err) != fault.Invalid || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), "zed")) {
			t.Errorf("%s: %v, want %q", c.what, err, c.says)
		}
	}
}

// TestTheScanKeepsAFileWithNoPatientID guards that the scan tells Labels.Check
// of a file whose Patient ID is empty (blanks alone, PS3.5 6.2): a study of one
// such file and one with an ID may be two persons'.
func TestTheScanKeepsAFileWithNoPatientID(t *testing.T) {
	dir := t.TempDir()
	copyCorpus(t, dir, "ct5n-2062.dcm", "ct5n-2392.dcm")
	name := filepath.Join(dir, "ct5n-2062.dcm")
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	blank := bytes.Replace(b, []byte("98890234"), []byte("        "), 1)
	if bytes.Equal(blank, b) {
		t.Fatal("the corpus file has not the Patient ID to blank")
	}
	if err := os.WriteFile(name, blank, 0o600); err != nil { //nolint:gosec // G703: a path under the test's own temporary directory.
		t.Fatal(err)
	}
	err = Labels{Patient: "P-001"}.Check(planOf(t, dir), Receiver{TakesLabels: true}, Caller{}, "lab1")
	if fault.KindOf(err) != fault.Invalid || !strings.Contains(err.Error(), "others have none") {
		t.Errorf("a file with a Patient ID beside one without: %v, want it refused", err)
	}
}

// refusingStore is a Store whose server refuses every request with 409 and no
// account of an instance, once it has read the first reads files of it.
type refusingStore struct {
	reads, requests int
	body            string
}

// Store implements Store.
func (r *refusingStore) Store(_ context.Context, _ string, next func() (io.Reader, error)) (Answer, error) {
	r.requests++
	for range r.reads {
		f, err := next()
		if err != nil {
			return Answer{}, err
		}
		_, err = io.Copy(io.Discard, f)
		if c, ok := f.(io.Closer); ok {
			_ = c.Close() // As the DICOMweb client does; Windows removes no open file.
		}
		if err != nil {
			return Answer{}, err
		}
	}
	return Answer{Status: http.StatusConflict, Body: r.body}, nil
}

// TestARefusedRequestSettlesItsFiles guards the answer 409 with no account of
// an instance, which refuses what the request asks for its study: every file
// of it is refused with the server's words, those the request never reached
// too, by one request and with no wait; sent again, it would be refused again.
func TestARefusedRequestSettlesItsFiles(t *testing.T) {
	dir := t.TempDir()
	copyCorpus(t, dir, "ct5n-2062.dcm", "ct5n-2392.dcm", "ct2n-6293.dcm")
	const why = "the study is archived with other labels than those given, and an upload does not relabel a study"
	for reads := range 4 {
		st := &refusingStore{reads: reads, body: `{"code":"already_exists","message":"` + why + `"}`}
		p, w := planOf(t, dir), &waits{}
		o := SendOptions{}
		o.test.wait = w.wait
		sent, err := Send(t.Context(), st, p, o)
		if err != nil {
			t.Fatal(err)
		}
		for i, r := range sent.Results[0] {
			if r.Outcome != Refused || !strings.HasSuffix(r.Detail, why) {
				t.Errorf("%d files read: %s is %s (%s)", reads, filepath.Base(p.Studies[0].Files[i].Path), r.Outcome, r.Detail)
			}
		}
		if st.requests != 1 || w.all() != "[]" {
			t.Errorf("%d files read: %d requests and waits %s, want one request and no wait", reads, st.requests, w.all())
		}
	}
}
