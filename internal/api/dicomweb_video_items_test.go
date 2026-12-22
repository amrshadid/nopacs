// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/amrshadid/go-dicom/encaps"
)

// TestAVideoOfManyEmptyFragmentsIsRefused guards the walk over a video's
// fragments: 64 MiB of empty items are 8 million of them, each a range held
// in memory; the walk stops after maxVideoFragments item headers instead.
func TestAVideoOfManyEmptyFragmentsIsRefused(t *testing.T) {
	t.Parallel()
	item := binary.LittleEndian.AppendUint32([]byte{0xFE, 0xFF, 0x00, 0xE0}, 0)
	value := bytes.Repeat(item, maxVideoFragments+10)
	_, err := encaps.ItemRanges(&limitedItems{src: bytes.NewReader(value), n: maxVideoFragments}, 0, int64(len(value)))
	if !errors.Is(err, errTooManyFragments) {
		t.Fatalf("%d empty items: %v, want errTooManyFragments", maxVideoFragments+10, err)
	}
	few := bytes.Repeat(item, 100)
	if got, err := encaps.ItemRanges(&limitedItems{src: bytes.NewReader(few), n: maxVideoFragments}, 0, int64(len(few))); err != nil || len(got) != 100 {
		t.Errorf("100 empty items: %d, %v; want them all", len(got), err)
	}
}
