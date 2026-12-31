// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/receive/header"
)

// corpus is the folder of the reception pipeline's public corpus files.
const corpus = "../receive/testdata"

// pydicomFiles is pydicom's folder of public test files, read where it is
// on this machine; a test that needs it is skipped where it is not.
const pydicomFiles = "/Users/amrshadid/Downloads/go-dicom/.vscode/refrance/pydicom-main/src/pydicom/data/test_files"

// copyCorpus copies corpus files into dir under their names, or under the
// name after "=" ("CT_small.dcm=a/b.dcm").
func copyCorpus(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		src, dst, ok := strings.Cut(n, "=")
		if !ok {
			dst = src
		}
		b, err := os.ReadFile(filepath.Join(corpus, src))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, dst), b)
	}
}

// writeFile writes b at path, making its folders.
func writeFile(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil { // #nosec G703 -- a name of the test's own list, in its temporary directory.
		t.Fatal(err)
	}
}

// stowPart is one part a fake STOW-RS service received whole: its SOP
// Instance UID, read with the pipeline's header reader, and its length.
type stowPart struct {
	uid  string
	size int
}

// fakeSTOW is a STOW-RS service for the tests: each request's parts are
// read whole and identified, and the answer is what answer returns for the
// request's number (from 0) and its parts, by default every part stored.
type fakeSTOW struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	got    [][]stowPart
	keys   []string
	answer func(n int, parts []stowPart, w http.ResponseWriter, r *http.Request) bool
}

// newFakeSTOW serves a fake STOW-RS service on loopback.
func newFakeSTOW(t *testing.T) *fakeSTOW {
	t.Helper()
	f := &fakeSTOW{t: t}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// serve reads one request and answers it.
func (f *fakeSTOW) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	n := len(f.got)
	f.got = append(f.got, nil)
	f.keys = append(f.keys, r.Header.Get("Authorization"))
	answer := f.answer
	f.mu.Unlock()
	if answer != nil && answer(n, nil, w, r) {
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/tenants/lab1/dicom-web/studies/") || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		http.Error(w, "bad content type", http.StatusBadRequest)
		return
	}
	mr := multipart.NewReader(r.Body, params["boundary"])
	var parts []stowPart
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// A body cut short is not a request whose parts are kept.
			return
		}
		b, err := io.ReadAll(p)
		if err != nil {
			return
		}
		id, err := header.Identify(b, true)
		if err != nil {
			f.t.Errorf("a part is not a DICOM file: %v", err)
			continue
		}
		parts = append(parts, stowPart{uid: id.SOPInstanceUID, size: len(b)})
	}
	f.mu.Lock()
	f.got[n] = parts
	f.mu.Unlock()
	if answer != nil && answer(n, parts, w, r) {
		return
	}
	writeAnswer(w, http.StatusOK, parts, nil)
}

// writeAnswer writes a STOW-RS answer (PS3.18 10.5.3): the parts stored in
// the Referenced SOP Sequence, and the failed ones with their Failure
// Reason in the Failed SOP Sequence.
func writeAnswer(w http.ResponseWriter, status int, stored []stowPart, failed map[string]uint16) {
	doc := map[string]any{}
	var items []any
	for _, p := range stored {
		items = append(items, map[string]any{
			"00081150": map[string]any{"vr": "UI", "Value": []string{"1.2.840.10008.5.1.4.1.1.2"}},
			"00081155": map[string]any{"vr": "UI", "Value": []string{p.uid}},
		})
	}
	if len(items) > 0 {
		doc["00081199"] = map[string]any{"vr": "SQ", "Value": items}
	}
	var bad []any
	for uid, reason := range failed {
		bad = append(bad, map[string]any{
			"00081150": map[string]any{"vr": "UI", "Value": []string{"1.2.840.10008.5.1.4.1.1.2"}},
			"00081155": map[string]any{"vr": "UI", "Value": []string{uid}},
			"00081197": map[string]any{"vr": "US", "Value": []int{int(reason)}},
		})
	}
	if len(bad) > 0 {
		doc["00081198"] = map[string]any{"vr": "SQ", "Value": bad}
	}
	b, _ := json.Marshal(doc)
	w.Header().Set("Content-Type", "application/dicom+json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// requests is a copy of the parts of each request received.
func (f *fakeSTOW) requests() [][]stowPart {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]stowPart(nil), f.got...)
}

// store makes the Store of the fake's service through a client of the
// command line holding a key, as an upload makes it.
func (f *fakeSTOW) store(t *testing.T) Store {
	t.Helper()
	return f.labeled(t, Labels{})
}

// labeled is store with the labels given on each request.
func (f *fakeSTOW) labeled(t *testing.T, labels Labels) Store {
	t.Helper()
	cl, err := client.New(client.Config{Server: f.srv.URL, Getenv: func(k string) string {
		if k == client.EnvKey {
			return "nopacs_k00000000001_SSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSS"
		}
		return ""
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cl.Close)
	st, err := NewSTOW(cl, "lab1", labels)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// cut closes the connection of a request after reading part of its body,
// as a network that drops it does.
func cut(w http.ResponseWriter, r *http.Request) {
	_, _ = io.CopyN(io.Discard, r.Body, 1024)
	hj, ok := w.(http.Hijacker)
	if !ok {
		panic("the test server cannot hijack")
	}
	conn, _, err := hj.Hijack()
	if err == nil {
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetLinger(0)
		}
		_ = conn.Close()
	}
}

// waits records the waits a send asked for, and waits none of them.
type waits struct {
	mu   sync.Mutex
	list []time.Duration
}

// wait records d.
func (w *waits) wait(ctx context.Context, d time.Duration) error {
	w.mu.Lock()
	w.list = append(w.list, d)
	w.mu.Unlock()
	return ctx.Err()
}

// all is the waits so far, as text.
func (w *waits) all() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return fmt.Sprint(w.list)
}

// planOf scans dir and fails the test on an error.
func planOf(t *testing.T, dir string) *Plan {
	t.Helper()
	p, err := Scan(t.Context(), []string{dir}, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// outcomes lists each file's outcome by its base name, for an assertion.
func outcomes(p *Plan, s *Sent) string {
	var b bytes.Buffer
	for i, st := range p.Studies {
		for j, f := range st.Files {
			fmt.Fprintf(&b, "%s=%s", filepath.Base(f.Path), s.Results[i][j].Outcome)
			if d := s.Results[i][j].Detail; d != "" {
				fmt.Fprintf(&b, "(%s)", d)
			}
			b.WriteString(" ")
		}
	}
	return strings.TrimSpace(b.String())
}
