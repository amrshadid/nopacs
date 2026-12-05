// SPDX-License-Identifier: Apache-2.0

package access_test

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestWithListsWritesLongListsByDigest guards WithLists: a short list is
// one detail; no list is "none"; a long one is its count, the SHA-256 of
// its items joined, and pieces within a detail's bound, each list's pieces
// in turn, never past MaxRequestDetails; the details given are not changed.
func TestWithListsWritesLongListsByDigest(t *testing.T) {
	base := map[string]string{"kept": "yes"}
	var long []string
	for i := range 100 {
		long = append(long, "item-"+strconv.Itoa(i)+"-"+strings.Repeat("x", 20))
	}
	out := access.WithLists(base,
		access.DetailList{Key: "short", Items: []string{"a", "b"}},
		access.DetailList{Key: "gone", None: true},
		access.DetailList{Key: "long", Items: long},
		access.DetailList{Key: "lines", Items: long, Sep: "\n"})
	sum := sha256.Sum256([]byte(strings.Join(long, ",")))
	switch {
	case out["kept"] != "yes", out["short"] != "a,b", out["gone"] != "none":
		t.Errorf("short lists: %v", out)
	case out["long_count"] != "100", out["long_sha256"] != hex.EncodeToString(sum[:]):
		t.Errorf("long list: %v", out)
	case out["long_1"] == "" || out["lines_1"] == "":
		t.Errorf("no pieces of each long list: %v", out)
	case len(out) > access.MaxRequestDetails:
		t.Errorf("%d details, past %d", len(out), access.MaxRequestDetails)
	}
	for k, v := range out {
		if len(v) > master.MaxAuditDetailValueLength {
			t.Errorf("%s is %d bytes", k, len(v))
		}
	}
	if len(base) != 1 {
		t.Errorf("the details given were changed: %v", base)
	}
}
