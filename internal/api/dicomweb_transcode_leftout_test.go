// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"mime"
	"net/http"
	"testing"
)

// TestAnInstanceLeftOutAfterTheAnswerBegan guards a retrieve of a study
// converted into a compressed syntax whose instance only a header refuses
// comes after one already sent: the answer has begun, its status written,
// so it stays 200 and cannot turn partial; the instance's part is skipped
// whole (PS3.18 10.4.3.1), the instance before it is answered converted,
// and the multipart body is closed, not cut, so a client reads every part
// it holds.
func TestAnInstanceLeftOutAfterTheAnswerBegan(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	// CT_small, whose SOP Instance UID ends in 2, and its copies ending in
	// 1 and 3 to 6 sort before the copy marked lossy, which ends in 7: they
	// are converted and sent first, more than the answer holds back before
	// it writes its status.
	lossy := markedLossy(t)
	marked := uidsOfFile(t, lossy)
	files := [][]byte{lossy}
	want := map[string]bool{}
	for _, last := range []byte("123456") {
		b := corpusFile(t, "CT_small.dcm")
		if last != '2' {
			b = reUID(t, b, last)
		}
		u := uidsOfFile(t, b)
		if u.studyUID != marked.studyUID || u.seriesUID != marked.seriesUID || u.sop >= marked.sop {
			t.Fatal("a plain copy is not an instance of the marked one's series sorting before it")
		}
		files = append(files, b)
		want[u.sop] = true
	}
	receiveArchive(t, f, files)
	s := serveWeb(t, f.env)
	a := s.get(t, http.MethodGet, webPath("studies/"+marked.studyUID), f.lab1Reader, "Accept", acceptJPEGLS)
	if a.status != http.StatusOK {
		t.Fatalf("a study whose instance left out comes after the answer began is answered %d, want 200: %s", a.status, clipBody(a.body))
	}
	parts := partsOf(t, a, "application/dicom")
	if len(parts) != len(want) {
		t.Fatalf("the answer holds %d parts, want the %d plain copies", len(parts), len(want))
	}
	held := 0
	for _, p := range parts {
		if !want[uidsOfFile(t, p.body).sop] {
			t.Errorf("a part is instance %s, not a plain copy", uidsOfFile(t, p.body).sop)
		}
		if _, params, err := mime.ParseMediaType(p.contentType); err != nil || params["transfer-syntax"] != "1.2.840.10008.1.2.4.80" {
			t.Errorf("a part is %q, want JPEG-LS lossless as asked", p.contentType)
		}
		held += len(p.body)
	}
	if held < 64<<10 {
		t.Fatalf("the parts sent before the left-out instance hold %d bytes, fewer than the answer holds back: it had not begun", held)
	}
	if !bytes.Contains(a.body, []byte("--\r\n")) || !bytes.HasSuffix(bytes.TrimRight(a.body, "\r\n"), []byte("--")) {
		t.Errorf("the multipart body does not end with its closing boundary: %q", clipBody(a.body[max(0, len(a.body)-80):]))
	}
}
