// SPDX-License-Identifier: Apache-2.0

package secret

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestDecodeText guards the reading of a key saved by hand: the same key
// saved with a UTF-8 mark, as UTF-16LE with a mark (Windows PowerShell 5.1's
// "> file") or as UTF-16BE comes back as the text, and a cut UTF-16 file is
// refused.
func TestDecodeText(t *testing.T) {
	const key = "npk_abc.DEF-123\r\n"
	le := []byte{0xFF, 0xFE}
	be := []byte{0xFE, 0xFF}
	for _, c := range []byte(key) {
		le = append(le, c, 0)
		be = append(be, 0, c)
	}
	cases := map[string][]byte{
		"plain":         []byte(key),
		"UTF-8 mark":    append([]byte{0xEF, 0xBB, 0xBF}, key...),
		"UTF-16LE mark": le,
		"UTF-16BE mark": be,
	}
	for name, in := range cases {
		got, err := DecodeText(in)
		if err != nil || got != key {
			t.Errorf("%s: %q, %v; want %q", name, got, err, key)
		}
	}
	if _, err := DecodeText(le[:len(le)-1]); fault.KindOf(err) != fault.Invalid {
		t.Errorf("a cut UTF-16 file: %v, want refused", err)
	}
}
