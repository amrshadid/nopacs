// SPDX-License-Identifier: Apache-2.0

package secret

import (
	"bytes"
	"unicode/utf16"

	"github.com/amrshadid/nopacs/internal/fault"
)

// Byte order marks (The Unicode Standard, 23.8): what an editor or a shell
// may put before a text it saves.
var (
	bomUTF8    = []byte{0xEF, 0xBB, 0xBF}
	bomUTF16LE = []byte{0xFF, 0xFE}
	bomUTF16BE = []byte{0xFE, 0xFF}
)

// DecodeText returns the text of a secret file a person saved by hand. A
// UTF-8 byte order mark is dropped, and a file in UTF-16 with its mark is
// read as such: Windows PowerShell 5.1 writes UTF-16LE with a mark for
// "> file" and Notepad may write a UTF-8 mark, and the person sees the same
// key either way. A file without a mark is taken as it is. A UTF-16 file of
// an odd length is cut, and refused.
func DecodeText(b []byte) (string, error) {
	switch {
	case bytes.HasPrefix(b, bomUTF8):
		return string(b[len(bomUTF8):]), nil
	case bytes.HasPrefix(b, bomUTF16LE), bytes.HasPrefix(b, bomUTF16BE):
		body := b[2:]
		if len(body)%2 != 0 {
			return "", fault.New(fault.Invalid, "secret: the file is in UTF-16 but ends in half a character")
		}
		little := bytes.HasPrefix(b, bomUTF16LE)
		units := make([]uint16, len(body)/2)
		for i := range units {
			lo, hi := body[2*i], body[2*i+1]
			if !little {
				lo, hi = hi, lo
			}
			units[i] = uint16(lo) | uint16(hi)<<8
		}
		return string(utf16.Decode(units)), nil
	}
	return string(b), nil
}
