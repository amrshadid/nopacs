// SPDX-License-Identifier: Apache-2.0

package dicomweb

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// TestAcceptRangesKeepsTheClientsOrder guards the list of media ranges a
// request accepts, which a caller puts to another reader one at a time:
// the client's order kept, a comma inside a quoted parameter not taken for
// a separator, ranges of quality 0 and ranges that are not media types
// left out, and the accept query parameter in place of the header.
func TestAcceptRangesKeepsTheClientsOrder(t *testing.T) {
	r := request(`multipart/related; type="image/jxl", image/jls;q=0, ;;, multipart/related; type="application/octet-stream"; transfer-syntax=1.2.840.10008.1.2.1`)
	want := []string{`multipart/related; type="image/jxl"`, `multipart/related; type="application/octet-stream"; transfer-syntax=1.2.840.10008.1.2.1`}
	if got := AcceptRanges(r); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	q := httptest.NewRequest(http.MethodGet, "http://archive.test/x?accept=image/png", nil)
	q.Header.Set("Accept", "image/jpeg")
	if got := AcceptRanges(q); !slices.Equal(got, []string{"image/png"}) {
		t.Errorf("with the accept parameter: got %q", got)
	}
	if got := AcceptRanges(request("")); len(got) != 0 {
		t.Errorf("no Accept: got %q", got)
	}
}
