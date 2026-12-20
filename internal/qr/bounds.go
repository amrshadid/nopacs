// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"strconv"
	"strings"

	"github.com/amrshadid/go-dicom/matching"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/query"
)

// The bounds of a key are the condition language's, whoever matches it: a
// key the search compiles would be refused past them, and one the DICOM
// library matches (a fuzzy name, a count) costs each of its values on every
// row read. Past one the query is refused before a row is read, Unable to
// process with a comment that says what is wrong: it is the same however
// often the query is sent again.

// pastBounds is the refusal of a query for the key t, by its keyword and
// never its value.
func pastBounds(t uint32, why string) error {
	name := tag.Tag(t).GetKeyword()
	if name == "" {
		name = tag.Tag(t).String()
	}
	return &Refusal{Status: StatusUnableToProcess, Comment: name + ": " + why}
}

// boundText returns the refusal of a key whose text, its values joined by
// "\", is past the bounds; nil within them.
func boundText(t uint32, text string) error {
	most := query.MaxLeaves
	if tag.Tag(t).GetVR() == "UI" {
		// A list of UIDs is one comparison (C.2.2.2.2).
		most = query.MaxListValues
	}
	if strings.Count(text, `\`) >= most {
		return pastBounds(t, "more than "+strconv.Itoa(most)+" values")
	}
	for v := range strings.SplitSeq(text, `\`) {
		if len(v) > query.MaxValueLength {
			return pastBounds(t, "a value longer than "+strconv.Itoa(query.MaxValueLength)+" bytes")
		}
	}
	return nil
}

// boundKeys is boundText for each of keys that skipped does not name: what
// is matched on nothing costs nothing.
func boundKeys(keys []matching.Key, skipped map[uint32]bool) error {
	for _, k := range keys {
		ck, ok := cfindKey(k)
		if !ok || skipped[ck.Tag] {
			continue
		}
		if err := boundText(ck.Tag, ck.Value); err != nil {
			return err
		}
	}
	return nil
}

// boundParts returns the parts a search is made of, without those that only
// narrow it (part.hint) when one condition cannot hold them all, and the
// refusal of a query whose keys are past it without them.
func boundParts(parts []part) ([]part, error) {
	if withinBounds(parts) {
		return parts, nil
	}
	if parts = without(parts, isHint); withinBounds(parts) {
		return parts, nil
	}
	return nil, &Refusal{Status: StatusUnableToProcess, Comment: "too many values in all; ask for fewer in one query"}
}

// withinBounds reports whether one condition may hold the parts.
func withinBounds(parts []part) bool {
	n := andOf(parts)
	return n == nil || query.Check(n) == nil
}

// isHint reports whether p only narrows the search.
func isHint(p part) bool { return p.hint }
