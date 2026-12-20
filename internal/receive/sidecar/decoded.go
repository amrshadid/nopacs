// SPDX-License-Identifier: Apache-2.0

package sidecar

import (
	"encoding/json"
	"math"
	"strconv"
)

// DecodedSize returns the bytes of pixels of the given rows, columns,
// frames, samples per pixel and bits allocated, decoded: Rows x Columns x
// Number of Frames x Samples per Pixel x the bytes of Bits Allocated (PS3.3
// C.7.6.3, C.7.6.6). It is zero when one is not positive, and the largest
// int64 when the product passes it, so a header that claims too much is
// taken at its word, never wrapped.
func DecodedSize(rows, columns, frames, samples, bits int64) int64 {
	factors := []int64{rows, columns, frames, samples, (bits + 7) / 8}
	n := int64(1)
	for _, f := range factors {
		if f <= 0 {
			return 0
		}
		if n > math.MaxInt64/f {
			return math.MaxInt64
		}
		n *= f
	}
	return n
}

// DecodedBytes returns the bytes the instance's pixels take decoded, from
// the image attributes its line holds (Rows, Columns, Number of Frames,
// Samples per Pixel and Bits Allocated, written as DICOM JSON, PS3.18 F.2);
// zero for a line without them, or without its data set.
func (in Instance) DecodedBytes() int64 {
	if len(in.Dataset) == 0 {
		return 0
	}
	var members map[string]struct {
		Value []json.RawMessage `json:"Value"`
	}
	if json.Unmarshal(in.Dataset, &members) != nil {
		return 0
	}
	number := func(key string, absent int64) int64 {
		v := members[key].Value
		if len(v) == 0 {
			return absent
		}
		var n json.Number
		if json.Unmarshal(v[0], &n) != nil {
			var s string
			if json.Unmarshal(v[0], &s) != nil {
				return absent
			}
			n = json.Number(s)
		}
		i, err := strconv.ParseInt(n.String(), 10, 64)
		if err != nil {
			return absent
		}
		return i
	}
	return DecodedSize(number("00280010", 0), number("00280011", 0), number("00280008", 1),
		number("00280002", 1), number("00280100", 0))
}

// Tiled reports whether the instance's line holds Total Pixel Matrix
// Columns (0048,0006), the attribute of a whole slide image, whose levels of
// a pyramid are instances of one series (PS3.3 C.8.12.4).
func (in Instance) Tiled() bool {
	if len(in.Dataset) == 0 {
		return false
	}
	var members map[string]json.RawMessage
	if json.Unmarshal(in.Dataset, &members) != nil {
		return false
	}
	_, ok := members["00480006"]
	return ok
}
