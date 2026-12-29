// SPDX-License-Identifier: Apache-2.0

package query

import (
	"strings"
	"sync"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// folders holds case folders for reuse: a cases.Caser keeps state while it
// works and is not shared between goroutines.
var folders = sync.Pool{New: func() any {
	c := cases.Fold()
	return &c
}}

// Fold returns the form of a text that folded comparisons compare: letters
// case folded in full (Unicode's CaseFolding.txt, statuses C and F: "ß"
// folds to "ss", a final sigma to "σ"), accents removed (the text
// decomposed into its canonical form, NFD, its combining marks dropped,
// and composed again, NFC), and spaces at either end trimmed, so "Müller",
// "MULLER" and "muller " fold alike. Folding is done once more on what it
// returns with no change. A search table keeps the folded form of each text
// attribute beside its exact one, made by this function when a series is
// written; a condition's value is folded by it when compared, in routing
// and in search alike, so the two never disagree on what folds to what.
// Bytes that are not UTF-8 fold to U+FFFD.
func Fold(s string) string { return strings.TrimSpace(FoldPrefix(s)) }

// MaxFoldGrowth is the most characters one character folds to: Unicode's
// full case folding maps a character to at most three ("ﬃ" to "ffi"), and
// dropping accents only removes characters. A text of n characters folds
// to at most n times this many.
const MaxFoldGrowth = 3

// FoldPrefix folds a prefix a reader asks for as Fold folds a text, but
// keeps its spaces at either end: "T1 " keeps the texts that start with
// "t1 " and not "t10". Fold is FoldPrefix trimmed, so the folded form of a
// text starts with the FoldPrefix of each of its starts that ends between
// two characters neither of which a fold joins.
func FoldPrefix(s string) string {
	c, _ := folders.Get().(*cases.Caser)
	if c == nil {
		f := cases.Fold()
		c = &f
	}
	// Bytes that are not UTF-8 become U+FFFD first: case folding and
	// normalization each read them their own way, and a second fold of
	// what they made of them would differ from the first.
	folded := c.String(strings.ToValidUTF8(s, "�"))
	folders.Put(c)
	d := norm.NFD.String(folded)
	var b strings.Builder
	b.Grow(len(d))
	for _, r := range d {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(cherokeeFolded(r))
	}
	return norm.NFC.String(b.String())
}

// cherokeeFolded returns a Cherokee letter as CaseFolding.txt folds it, to
// its capital: U+AB70 to U+ABBF fold to U+13A0 to U+13EF, and U+13F8 to
// U+13FD to U+13F0 to U+13F5. The case folder of golang.org/x/text folds a
// small letter to its capital but a capital to its small letter, so a text
// folded twice came back changed ("ꮗ" to "Ꮗ" to "ꮗ"), and a condition's
// folded value missed the folded text a search table keeps.
func cherokeeFolded(r rune) rune {
	switch {
	case r >= 0xAB70 && r <= 0xABBF:
		return r - 0xAB70 + 0x13A0
	case r >= 0x13F8 && r <= 0x13FD:
		return r - 8
	}
	return r
}
