// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"context"
	"log/slog"
	"strings"
	"sync"

	"github.com/amrshadid/go-dicom/charset"
	"github.com/amrshadid/go-dicom/config"
)

// RawForms returns the byte forms of a folded term a search of raw bytes
// reads, in UTF-8: upper case, lower case and as folded, each composed
// (NFC) and decomposed (NFD: raw bytes are not normalized), ASCII letters
// upper-cased as the raw bytes are when read; each distinct one once.
func RawForms(folded string) [][]byte {
	var out [][]byte
	seen := map[string]bool{}
	for _, v := range []string{strings.ToUpper(folded), strings.ToLower(folded), folded} {
		for _, f := range []string{NFC(v), NFD(v)} {
			b := []byte(f)
			for i, c := range b {
				if 'a' <= c && c <= 'z' {
					b[i] = c - 'a' + 'A'
				}
			}
			if !seen[string(b)] {
				seen[string(b)] = true
				out = append(out, b)
			}
		}
	}
	return out
}

// rawFormBytes returns, counted exactly, the bytes of the raw search's
// forms of the lists' terms in the character set that writes them longest:
// every term's UTF-8 forms (RawForms), and the largest, over the encodings
// of the DICOM library, of the bytes of every term's forms written in that
// encoding (charsetBytes). It sets each pattern's charsetCap to its own
// forms' bytes in the encoding that writes it longest. A file received in
// a set of one encoding has exactly those forms searched, so a version
// within MaxRawFormBytes never has such a file refused; in a set of
// several (ISO 2022 code extensions) the check keeps a term's forms within
// its cap and the whole within MaxRawFormBytes, leaving a form past either
// to the search of the decoded text, never refusing the file.
func rawFormBytes(pats []listPattern) int {
	utf := 0
	perEnc := make([]int, len(libraryEncodings()))
	for i := range pats {
		for _, f := range RawForms(pats[i].text) {
			utf += len(f)
		}
		most := 0
		for e, n := range charsetBytes(pats[i].text) {
			perEnc[e] += n
			most = max(most, n)
		}
		pats[i].charsetCap = most
	}
	most := 0
	for _, n := range perEnc {
		most = max(most, n)
	}
	return utf + most
}

// charsetBytes returns, for each encoding of libraryEncodings, the bytes a
// folded term's forms take written in it, as the check writes them: each
// of its letter cases (upper, lower, as folded) in NFC that the encoding
// writes whole, its escape sequences taken out. A term of ASCII is its
// UTF-8 bytes in every set, already counted: nil.
func charsetBytes(folded string) []int {
	if asciiOnly(folded) {
		return nil
	}
	var variants []string
	seen := map[string]bool{}
	for _, v := range []string{strings.ToUpper(folded), strings.ToLower(folded), folded} {
		if v = NFC(v); !seen[v] {
			seen[v] = true
			variants = append(variants, v)
		}
	}
	out := make([]int, len(libraryEncodings()))
	for e := range out {
		for _, v := range variants {
			n, ok := 0, true
			for _, r := range v {
				b := runeEncodedBytes(r)[e]
				if b < 0 {
					ok = false
					break
				}
				n += b
			}
			if ok {
				out[e] += n
			}
		}
	}
	return out
}

// runeBytes holds runeEncodedBytes's answers.
var runeBytes sync.Map

// runeEncodedBytes returns the bytes each encoding of libraryEncodings
// writes r in, its escape sequences taken out (StripEscapes); -1 for an
// encoding that cannot write it.
func runeEncodedBytes(r rune) []int {
	if v, ok := runeBytes.Load(r); ok {
		return v.([]int) //nolint:forcetypeassert // only []int is stored.
	}
	ctx := config.WithLogger(config.WithWritingValidationMode(context.Background(), config.RAISE), slog.New(slog.DiscardHandler))
	encs := libraryEncodings()
	out := make([]int, len(encs))
	for i, enc := range encs {
		out[i] = -1
		if b, err := charset.EncodeStringWithContext(ctx, string(r), []string{enc}); err == nil {
			out[i] = len(StripEscapes(b))
		}
	}
	runeBytes.Store(r, out)
	return out
}

// StripEscapes removes ISO 2022 escape sequences (ECMA-35 13: ESC,
// intermediate bytes 0x20-0x2F, a final byte 0x30-0x7E) from b, so the
// bytes of a value written in a code extension match between the escapes
// a file wrote around a longer run (PS3.5 6.1.2.5.3). It returns a new
// slice.
func StripEscapes(b []byte) []byte {
	out := b[:0:0]
	for i := 0; i < len(b); i++ {
		if b[i] != 0x1B {
			out = append(out, b[i])
			continue
		}
		j := i + 1
		for j < len(b) && b[j] >= 0x20 && b[j] <= 0x2F {
			j++
		}
		if j < len(b) && b[j] >= 0x30 && b[j] <= 0x7E {
			i = j
			continue
		}
		out = append(out, b[i])
	}
	return out
}

// CharsetCap returns the most bytes of pattern i's forms, beyond its UTF-8
// ones, the check writes in a received character set: their bytes in the
// encoding that writes them longest, what the version's bound counted
// (rawFormBytes).
func (l *TextLists) CharsetCap(i int) int { return l.pats[i].charsetCap }

// libraryEncodings returns the encodings of every character set the DICOM
// library supports (PS3.3 C.12.1.1.2's defined terms), as its encoder
// names them, each once.
var libraryEncodings = sync.OnceValue(func() []string {
	var out []string
	seen := map[string]bool{}
	for _, term := range charset.GetSupportedEncodings() {
		encs, err := charset.ConvertEncodings([]string{term})
		if err != nil {
			continue
		}
		for _, e := range encs {
			if !seen[e] {
				seen[e] = true
				out = append(out, e)
			}
		}
	}
	return out
})
