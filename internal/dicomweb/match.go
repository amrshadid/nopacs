// SPDX-License-Identifier: Apache-2.0

package dicomweb

import (
	"encoding/json"
	"strings"
)

// A key's value is matched by the condition query.FromQIDO builds of it,
// the one reading of PS3.4 C.2.2.2 a C-FIND's keys share; this package
// reads the request and the values a key is matched against.

// LiteralPrefix returns the part of a wild card pattern before its first
// "*" or "?": every value the pattern matches starts with it.
func LiteralPrefix(pattern string) string {
	if i := strings.IndexAny(pattern, "*?"); i >= 0 {
		return pattern[:i]
	}
	return pattern
}

// ElementValues returns the values of an element of DICOM JSON (PS3.18
// F.2.2) as text a key matches: a string as it is, a number as JSON writes
// it, a person name as each of its component groups that is not empty
// (alphabetic, ideographic, phonetic; PS3.5 6.2), as the search tables
// hold a name, so a key matches a name by any of its groups; nil for an
// element with no Value, or one that is not an element.
func ElementValues(raw json.RawMessage) []string {
	var el struct {
		Value []json.RawMessage `json:"Value"`
	}
	if json.Unmarshal(raw, &el) != nil {
		return nil
	}
	out := make([]string, 0, len(el.Value))
	for _, v := range el.Value {
		var s string
		if json.Unmarshal(v, &s) == nil {
			out = append(out, s)
			continue
		}
		var pn struct {
			Alphabetic, Ideographic, Phonetic string
		}
		if json.Unmarshal(v, &pn) == nil && pn.Alphabetic+pn.Ideographic+pn.Phonetic != "" {
			for _, g := range []string{pn.Alphabetic, pn.Ideographic, pn.Phonetic} {
				if g != "" {
					out = append(out, g)
				}
			}
			continue
		}
		var n json.Number
		if json.Unmarshal(v, &n) == nil {
			out = append(out, n.String())
		}
	}
	return out
}
