// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// safeComponent4 is SafeComponent under version 4, which keeps the letters
// and digits of every script so a value such as "Тело", "頭部" or
// "Kopf ärztlich" stays readable in a path:
//
//   - the value is first made valid UTF-8 (a byte that is not becomes U+FFFD)
//     and put in Normalization Form C (Unicode UAX #15), so a composed and a
//     decomposed spelling of one name, which APFS treats as one file, give
//     one result;
//   - ASCII letters, digits, ".", "_" and "-" are kept; a non-ASCII character
//     is kept when it is a letter (L*), a decimal digit (Nd) or a letter
//     number (Nl: Roman numerals, the ideographic zero), or a combining mark
//     (M*) that follows a kept letter, digit or mark, so a mark never starts
//     a name or follows a separator;
//   - everything else becomes "_": spaces of every kind, punctuation and
//     symbols (among them the fullwidth and small forms of the Windows
//     reserved characters, "／" "＼" "：" "＊" "？", and "¥" and "₩", which
//     Japanese and Korean code pages show as "\"), controls and format
//     characters (Cc, Cf: the bidirectional overrides and isolates, the
//     zero-width space and joiners, the byte order mark), private use,
//     surrogates, unassigned code points and noncharacters, U+FFFD, other
//     numbers (No: superscripts, fractions, circled digits, compatibility
//     forms whose digits Windows reads in device names), and the invisible
//     letters and marks Unicode lists as default ignorable (the Hangul
//     fillers, the combining grapheme joiner, the variation selectors), which
//     would make two names that look alike;
//   - the device rule (isDevice4) is judged on the value as given, on its
//     NFC form, on its NFKC form and on its NFKD form without its marks, so
//     a fullwidth "ＣＯＮ" and an accented "ĆON" or "CON\u0301" (which a
//     Windows program using an ANSI code page may turn into "CON" by its
//     best-fit mapping) also get "_" in front;
//   - the trailing-dot and empty rules are those of safeComponent3, and a
//     trailing space cannot remain, as every space becomes "_";
//   - the cut to MaxComponentLen bytes (keeping a final extension) is made
//     between characters and never between a letter and its marks.
//
// The result is valid UTF-8 in NFC, and SafeComponent of it is itself.
func safeComponent4(s string) string {
	n := norm.NFC.String(strings.ToValidUTF8(s, "\uFFFD"))
	reserved := isDevice4(s)
	var b strings.Builder
	b.Grow(len(n) + 1)
	if reserved {
		b.WriteByte('_')
	}
	based := false // the last character kept is one a combining mark may follow
	for _, r := range n {
		switch {
		case r < utf8.RuneSelf:
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
				b.WriteRune(r)
				based = true
				continue
			}
			if r == '.' || r == '-' || r == '_' {
				b.WriteRune(r)
			} else {
				b.WriteByte('_')
			}
			based = false
		case keptBase(r):
			b.WriteRune(r)
			based = true
		case based && unicode.IsMark(r) && !ignorable(r):
			b.WriteRune(r)
		default:
			b.WriteByte('_')
			based = false
		}
	}
	out := b.String()
	if len(out) > MaxComponentLen {
		// Cut the stem, so a ".dcm" or ".txt" a reader or a person goes by
		// survives; an "extension" is a final dot part of 2 to 8 bytes.
		ext := ""
		if i := strings.LastIndexByte(out, '.'); i > 0 && len(out)-i >= 2 && len(out)-i <= 8 {
			ext = out[i:]
		}
		out = out[:clusterCut(out, MaxComponentLen-len(ext))] + ext
		// A cut before a character that is not a mark leaves NFC text; this
		// keeps the promise should a later Unicode version add a case.
		out = norm.NFC.String(out)
	}
	out = noTrailingDot(out)
	if out == "" {
		return "_"
	}
	return out
}

// keptBase reports whether a non-ASCII character is kept on its own: a
// letter, a decimal digit or a letter number that Unicode does not list as
// default ignorable.
func keptBase(r rune) bool {
	if ignorable(r) {
		return false
	}
	return unicode.IsLetter(r) || unicode.Is(unicode.Nd, r) || unicode.Is(unicode.Nl, r)
}

// ignorable reports whether r is invisible by Unicode's own list
// (Other_Default_Ignorable_Code_Point, Variation_Selector; UAX #44): kept, it
// would give a name that looks like another name.
func ignorable(r rune) bool {
	return unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) || unicode.Is(unicode.Variation_Selector, r)
}

// clusterCut returns the largest k of at most n at which s may be cut: at the
// start of a character that is not a combining mark, so no character is split
// and no letter is parted from its marks; len(s) when n reaches it, and 0
// when there is no such place.
func clusterCut(s string, n int) int {
	if n >= len(s) {
		return len(s)
	}
	for k := n; k > 0; k-- {
		if !utf8.RuneStart(s[k]) {
			continue
		}
		if r, _ := utf8.DecodeRuneInString(s[k:]); !unicode.IsMark(r) {
			return k
		}
	}
	return 0
}

// lastCluster returns where the last character of s, with its marks,
// starts: 0 when s is one such character (or empty).
func lastCluster(s string) int { return clusterCut(s, len(s)-1) }

// firstCluster returns where the first character of s, with its marks, ends.
func firstCluster(s string) int {
	for k := 1; k < len(s); k++ {
		if !utf8.RuneStart(s[k]) {
			continue
		}
		if r, _ := utf8.DecodeRuneInString(s[k:]); !unicode.IsMark(r) {
			return k
		}
	}
	return len(s)
}

// cutOneCluster is cutOne for names of any script: it removes the last
// character, with its marks, of a component's stem (before the extension,
// for the last component) and keeps the result safe: a cut can leave a
// trailing dot or a device name ("CONab" to "CON"), so both rules are applied
// again (finish4). The device prefix may give back the byte just removed;
// the next cut then removes a character from a name that starts with "_",
// which is never a device, so the shortening always ends.
func cutOneCluster(p string, keepExt bool) string {
	stem, ext := p, ""
	if keepExt {
		stem, ext = splitExt(p)
	}
	if k := lastCluster(stem); k == 0 {
		stem, ext = p[:lastCluster(p)], ""
	} else {
		stem = stem[:k]
	}
	return finish4(stem + ext)
}

// finish4 applies to a name that was cut the two rules a cut can undo: a
// trailing dot becomes "_", and a device name gets "_" in front.
func finish4(s string) string {
	s = noTrailingDot(s)
	if isDevice4(s) {
		s = "_" + s
	}
	return s
}

// devices4 are the device names version 4 adds to deviceNames: Microsoft's
// current "Naming Files, Paths, and Namespaces" lists COM0 and LPT0 as
// reserved as well.
var devices4 = map[string]bool{"COM0": true, "LPT0": true}

// isDevice4 is the device rule of version 4: the part of s before its first
// "." names a Windows device (deviceNames, devices4) in s as given, in its
// NFC form, in its NFKC form (a fullwidth "ＣＯＮ") or in its NFKD form with
// its nonspacing marks removed ("ĆON", "ÇON", "CÒN", "CON\u0301"). The last
// two are not devices to the file system, but a Windows program using an
// ANSI code page may turn them into one by its best-fit mapping, and a
// leading "_" costs one byte.
func isDevice4(s string) bool {
	v := strings.ToValidUTF8(s, "\uFFFD")
	bare := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFKD.String(v))
	for _, f := range []string{s, norm.NFC.String(v), norm.NFKC.String(v), bare} {
		if isDevice(f) {
			return true
		}
		base := f
		if i := strings.IndexByte(f, '.'); i >= 0 {
			base = f[:i]
		}
		if devices4[strings.ToUpper(strings.TrimRight(base, " "))] {
			return true
		}
	}
	return false
}

// newNameFolder returns the function that gives the form two names are
// compared in under version 4: Unicode's canonical caseless match (The
// Unicode Standard, section 3.13: NFD, full case folding, NFD again), then each
// character mapped to its simple upper case and the result decomposed once
// more, so names that APFS, case- and normalization-insensitive, or NTFS, by
// its upcase table, may store as one file compare equal. The upper-case step
// joins what full folding alone leaves apart: Cherokee, whose capital and
// small letter cases.Fold turns into each other instead of into one form, and
// the Turkish dotless "ı", which folding keeps but NTFS's table maps to "I".
// Joining too much ("ß" and "ss", which NTFS keeps apart) only gives a pair
// the collision suffix. "/" is a character no step touches, so the form of a
// path is the forms of its components joined by "/". A cases.Caser keeps
// state, so each call of UniqueAvoiding makes its own.
func newNameFolder() func(string) string {
	c := cases.Fold()
	return func(s string) string {
		folded := norm.NFD.String(c.String(norm.NFD.String(s)))
		return norm.NFD.String(strings.Map(unicode.ToUpper, folded))
	}
}
