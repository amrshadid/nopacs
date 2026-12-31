// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"io"
	"net/http"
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
	f.answer = func(_ int, parts []stowPart, _ http.ResponseWriter, r *http.Request) bool {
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
		if _, err := io.Copy(io.Discard, f); err != nil {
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
