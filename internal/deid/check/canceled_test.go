// SPDX-License-Identifier: Apache-2.0

package check

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/deid/engine"
)

// TestACanceledCheckShowsNoValue guards the error of a check the caller
// ended: it is the context's, and names no needle and no value of the file,
// since the caller logs and audits a cancellation as it comes.
func TestACanceledCheckShowsNoValue(t *testing.T) {
	path := writeFile(t, el{0x00100010, "PN", "ZZQ^SEEDEDNAME"}, el{0x00081030, "LO", "note SEEDEDNAME here"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := New(Options{}).checkPath(t, ctx, path, engine.Needles{needle(engine.NeedleName, "ZZQ^SEEDEDNAME")}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("a canceled context gave %v", err)
	}
	if strings.Contains(err.Error(), "SEEDEDNAME") {
		t.Errorf("the error of a canceled check holds a value: %v", err)
	}
}
