// SPDX-License-Identifier: Apache-2.0

package secret

import "strings"

// The prefixes of the links' tokens, each made of a name and the 43
// characters of LinkTokenLength. A token with a prefix is known for what it
// is where it should not be (a log, a ticket), and is told from a key by its
// form.
const (
	// StudyLinkPrefix starts a study link's token.
	StudyLinkPrefix = "nopacslink_"
	// PackageLinkPrefix starts the token of a download package's link. A
	// token made before it had one is LinkTokenLength characters alone.
	PackageLinkPrefix = "nopacspkg_"
	// LinkTokenLength is the characters of a link's secret: 32 random bytes
	// in base64url, without padding.
	LinkTokenLength = 43
)

// decodePasses bounds how many times a text is percent-decoded to look for a
// credential in it. A text that still changes after them was encoded to hide
// something, and is held to hold one.
const decodePasses = 8

// HoldsCredential reports whether text holds what begins a key or a link's
// token, whatever its case and however many times it was percent-encoded. It
// is asked of a text a caller sent before the text is written to a log, an
// audit entry or an answer: a viewer given a mistyped root sends the token
// under it, and a path is kept by what reads it (RFC 6750 5.3).
func HoldsCredential(text string) bool {
	return anyDecoding(text, func(s string) bool {
		s = strings.ToLower(s)
		return strings.Contains(s, apiKeyPrefix) || strings.Contains(s, StudyLinkPrefix) || strings.Contains(s, PackageLinkPrefix)
	})
}

// MayHoldCredential is HoldsCredential for a text that has no meaning to the
// server, a path nothing serves or a search key there is none of, which may
// also hold a package's token of the form without a prefix: a run of
// LinkTokenLength characters of base64url. A UID has dots and a name is
// shorter, so little else is taken for one, and all that is lost is an echo.
func MayHoldCredential(text string) bool {
	return HoldsCredential(text) || anyDecoding(text, func(s string) bool {
		run := 0
		for i := range len(s) {
			if !base64URLByte(s[i]) {
				run = 0
				continue
			}
			if run++; run >= LinkTokenLength {
				return true
			}
		}
		return false
	})
}

// LinkSecretShaped reports whether s has the exact form of a link's secret:
// LinkTokenLength characters of base64url, judged on its characters alone.
func LinkSecretShaped(s string) bool {
	if len(s) != LinkTokenLength {
		return false
	}
	for i := range len(s) {
		if !base64URLByte(s[i]) {
			return false
		}
	}
	return true
}

// base64URLByte reports whether c is a character of base64url (RFC 4648 5).
func base64URLByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
}

// anyDecoding reports whether holds is true of text as sent or of any of its
// percent-decodings, or that text is still encoded after decodePasses.
func anyDecoding(text string, holds func(string) bool) bool {
	for range decodePasses {
		if holds(text) {
			return true
		}
		decoded := percentDecoded(text)
		if decoded == text {
			return false
		}
		text = decoded
	}
	return true
}

// percentDecoded returns s with each "%XX" replaced by its byte once, and
// everything else as it is: a malformed escape hides nothing from the look at
// what follows it, as an error would.
func percentDecoded(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			hi, ok1 := hexDigit(s[i+1])
			lo, ok2 := hexDigit(s[i+2])
			if ok1 && ok2 {
				out = append(out, hi<<4|lo)
				i += 2
				continue
			}
		}
		out = append(out, s[i])
	}
	return string(out)
}

// hexDigit returns the value of a hexadecimal digit.
func hexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}
