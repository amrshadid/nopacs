// SPDX-License-Identifier: Apache-2.0

package search

import (
	"strings"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/query"
)

// Fuzzy semantic matching of a person's name (PS3.4 C.2.2.2.1.1), as a
// C-FIND agreed to it and a QIDO-RS search with fuzzymatching=true (PS3.18
// 8.3.4.2) both do it: the DICOM library decides whether a name matches, and
// the search tables only narrow the names it is asked about, by no more than
// is sure. Both services read a key through this file, so one name finds the
// same studies by either.

// FuzzyName is the key of one person-name attribute matched fuzzily.
type FuzzyName struct {
	tag    uint32
	id     *matching.Identifier
	values []matching.Value
}

// NewFuzzyName reads text, the value of a key of the attribute t, whose VR
// is PN, as a fuzzy name.
func NewFuzzyName(t uint32, text string) (*FuzzyName, error) {
	ds := dataset.NewDataset()
	if err := ds.Add(dataelem.NewDataElement(tag.Tag(t), dataelem.PN, FuzzyNameText(text))); err != nil {
		return nil, err
	}
	id, err := matching.Compile(ds, matching.Options{FuzzyNames: true})
	if err != nil {
		return nil, err
	}
	n := &FuzzyName{tag: t, id: id}
	for _, k := range id.Keys() {
		n.values = append(n.values, k.Values()...)
	}
	return n, nil
}

// Match reports whether one of values, the names a row holds of the
// attribute, each whole or one of its component groups, matches the key. The
// two forms match alike: the library compares group by group.
func (n *FuzzyName) Match(values []string) bool {
	ds := dataset.NewDataset()
	if text := strings.Join(values, `\`); text != "" {
		if ds.Add(dataelem.NewDataElement(tag.Tag(n.tag), dataelem.PN, text)) != nil {
			return false
		}
	}
	return n.id.MatchDataset(ds)
}

// Condition is FuzzyNameCondition of the key.
func (n *FuzzyName) Condition(level query.Level) (cond query.Node, field string, ok bool) {
	return FuzzyNameCondition(level, n.tag, n.values)
}

// FuzzyNameText returns the value of a fuzzy name's key with a name written
// with spaces and no "^" read both ways: as one component ("van der Berg")
// and as components in order ("john smith"). Each reading is a value of the
// key, and a name that matches either matches. A space also matches any one
// character (PS3.4 C.2.2.2.4), as it does in a name that is not fuzzy.
func FuzzyNameText(v string) string {
	v = strings.TrimSpace(v)
	if !strings.Contains(v, " ") {
		return v
	}
	if strings.ContainsAny(v, `^=\`) {
		return strings.ReplaceAll(v, " ", "?")
	}
	return strings.ReplaceAll(v, " ", "?") + `\` + strings.Join(strings.Fields(v), "^")
}

// FuzzyNameCondition is the condition a search of rows of level narrows a
// fuzzy name of the attribute t by, and the search field it is on: every
// name the library's matching may take begins, folded, with the letters of
// the key's first component, or of its second when the two are swapped.
// ok is false when no beginning is sure (a single component may be the given
// name, a wildcard may come first): each row is then matched alone.
func FuzzyNameCondition(level query.Level, t uint32, values []matching.Value) (cond query.Node, field string, ok bool) {
	var leaves []query.Node
	seen := map[string]bool{}
	for _, v := range values {
		for _, group := range strings.Split(v.Text, "=") {
			if strings.Trim(group, "^ ") == "" {
				continue
			}
			c := strings.SplitN(group, "^", 3)
			if len(c) < 2 {
				return nil, "", false
			}
			for _, name := range c[:2] {
				p := sureStart(name)
				if p == "" {
					return nil, "", false
				}
				if !seen[p] {
					seen[p] = true
					leaves = append(leaves, &query.Leaf{Op: query.OpPrefix, Fold: true, Values: []query.Value{{Kind: query.KindText, Text: p}}})
				}
			}
		}
	}
	if len(leaves) == 0 {
		return nil, "", false
	}
	n := leaves[0]
	if len(leaves) > 1 {
		n = &query.Or{Children: leaves}
	}
	return KeyCondition(level, t, n)
}

// sureStart returns what a name component matching c begins with: c up to
// its first wildcard. The library compares names decomposed, where a letter
// begins the one it makes with the vowel sign after it, and the search's
// folded text is composed, where it does not ("\u0995\u09C7" against
// "\u0995\u09CB"): a last letter that may join the next is left out.
func sureStart(c string) string {
	c = strings.TrimSpace(c)
	if i := strings.IndexAny(c, "*?"); i >= 0 {
		c = c[:i]
	}
	rs := []rune(query.Fold(c))
	if n := len(rs); n > 0 && joinsNext(rs[n-1]) {
		rs = rs[:n-1]
	}
	return string(rs)
}

// joinsNext reports whether r is a character that Unicode's composition (NFC)
// joins with a character after it that folding keeps (query.Fold drops the
// nonspacing marks): the Hangul consonants, vowels and syllables, and the
// vowels and vowel signs of the scripts of India and its neighbors written in
// two parts. The list is that of Unicode 17, which Go 1.27 composes by: a
// letter Go 1.26 does not compose costs a wider read and no name.
func joinsNext(r rune) bool {
	switch r {
	case 0x09C7, 0x0B47, 0x0B92, 0x0BC6, 0x0BC7, 0x0CCA, 0x0D46, 0x0D47, 0x0DD9,
		0x1B05, 0x1B07, 0x1B09, 0x1B0B, 0x1B0D, 0x1B11, 0x1B3E, 0x1B3F,
		0x11347, 0x11382, 0x1138B, 0x11390, 0x113C2, 0x114B9, 0x115B8, 0x115B9, 0x11935,
		0x16D63, 0x16D67, 0x16D69:
		return true
	}
	return r >= 0x1100 && r <= 0x11FF || r >= 0xAC00 && r <= 0xD7A3
}
