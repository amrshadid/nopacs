// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// qidoServer answers a QIDO-RS search of studies with n matches, each
// carrying a Study Description of pad bytes, written as they are made, and
// a WADO-RS retrieve with a multipart answer of one part of part bytes.
func qidoServer(t *testing.T, n, pad, part int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/studies/") {
			const boundary = "nopacs-test"
			w.Header().Set("Content-Type", `multipart/related; type="application/dicom"; boundary=`+boundary)
			_, _ = fmt.Fprintf(w, "--%s\r\nContent-Type: application/dicom\r\n\r\n%s\r\n--%s--\r\n", boundary, strings.Repeat("x", part), boundary)
			return
		}
		w.Header().Set("Content-Type", "application/dicom+json")
		desc := strings.Repeat("d", pad)
		_, _ = w.Write([]byte("["))
		for i := range n {
			if i > 0 {
				_, _ = w.Write([]byte(","))
			}
			_, _ = fmt.Fprintf(w, `{"0020000D":{"vr":"UI","Value":["1.2.3.%d"]},"00081030":{"vr":"LO","Value":["%s"]}}`, i+1, desc)
		}
		_, _ = w.Write([]byte("]"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// webClient returns a client of the DICOMweb node at url.
func webClient(t *testing.T, url string) *Client {
	t.Helper()
	n := tenant.Node{Name: "web", Type: tenant.NodeDICOMweb, Receiver: "scanner", Web: tenant.WebNode{URL: url}}.Normalize()
	c, err := New(Config{Node: n, HTTP: http.DefaultClient})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestAQIDOAnswerIsReadOneMatchAtATime guards a QIDO-RS search of a
// DICOMweb node: its answer is read one match at a time, so an answer far
// longer than any bound on a whole answer (here 70 MiB, past the 64 MiB a
// whole read was once bounded by) is read whole when each match is small;
// the read stops at the first match past the limit, said truncated; and a
// single match past the per-match bound is refused as an answer the
// protocol does not allow, not a node that cannot be reached.
func TestAQIDOAnswerIsReadOneMatchAtATime(t *testing.T) {
	if testing.Short() {
		t.Skip("reads a 70 MiB answer")
	}
	const n, pad = 2300, 32 << 10
	c := webClient(t, qidoServer(t, n, pad, 0).URL)
	r, err := Build("", LevelStudy, nil, tenant.NodeStudyRoot)
	if err != nil {
		t.Fatal(err)
	}
	got := 0
	res, err := c.Find(t.Context(), r, 10000, func(m Match) error { got++; return nil })
	if err != nil || res.Total != n || res.Truncated || got != n {
		t.Fatalf("a 70 MiB answer: %+v, %d matches, %v", res, got, err)
	}
	got = 0
	res, err = c.Find(t.Context(), r, 5, func(Match) error { got++; return nil })
	if err != nil || !res.Truncated || res.Total != 5 || got != 5 {
		t.Fatalf("at the limit: %+v, %d matches, %v", res, got, err)
	}
	big := webClient(t, qidoServer(t, 2, 2<<20, 0).URL)
	_, err = big.Find(t.Context(), r, 10, func(Match) error { return nil })
	var ne *NodeError
	if !errors.As(err, &ne) || ne.Unreachable || ne.Phrase != PhraseWrongAnswer {
		t.Fatalf("a 2 MiB match: %v", err)
	}
}

// TestAStudyPastItsBoundIsTold guards a WADO-RS retrieve longer than its
// bound (retrieve.max-study-bytes): told apart by the library's typed
// error as ErrStudyTooLarge, with the part past it counted failed, never
// taken for a node that cannot be reached.
func TestAStudyPastItsBoundIsTold(t *testing.T) {
	c := webClient(t, qidoServer(t, 0, 0, 64<<10).URL)
	out, err := c.WADO(context.Background(), "1.2.3", 1<<20, 16<<10, func(context.Context, Arrival) bool { return true })
	if !errors.Is(err, ErrStudyTooLarge) || out.Failed != 1 {
		t.Fatalf("a study past its bound: %+v, %v", out, err)
	}
}
