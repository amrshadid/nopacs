// SPDX-License-Identifier: Apache-2.0

package query

import (
	"strings"

	"github.com/amrshadid/go-dicom/tag"
)

// CFindKey is one key of a C-FIND identifier (PS3.4 C.4.1.1.3.1) as the
// DICOM library read it: the attribute and its value as text, the values of
// a key of several joined by "\". An empty Value is universal matching
// (C.2.2.2.3); Empty is empty value matching, the value `""` (C.2.2.2.7).
type CFindKey struct {
	// Tag is the attribute, group in the high 16 bits.
	Tag uint32
	// Value is the key's value as text, UTF-8.
	Value string
	// Empty says the key asks for an attribute that is absent or empty.
	Empty bool
}

// FromCFind maps each key of a C-FIND identifier onto a condition over the
// attribute it names, by the one reading of PS3.4 C.2.2.2 that FromQIDO
// gives a QIDO-RS search (its leaf builder), so the two services match a
// value alike: a UID or a list of them is "==" or "in"; a date, time or
// date-time "a-b", "-b" or "a-" a range; a value with "*" or "?" a pattern;
// a person's name compared without regard to case; several values
// (C.2.2.2.8) a match of any one. It returns one node per key in order, nil
// for a key that matches every row (universal matching). The fields are the
// attributes themselves (one step, the key's tag): the caller maps each
// onto the column that serves it. A value the attribute's VR cannot take is
// a *QIDOError naming the key's keyword, never its value.
func FromCFind(keys []CFindKey) ([]Node, error) {
	out := make([]Node, len(keys))
	for i, k := range keys {
		name := tag.Tag(k.Tag).GetKeyword()
		if name == "" {
			name = hex4(k.Tag>>16) + hex4(k.Tag&0xFFFF)
		}
		v := k.Value
		if k.Empty {
			v = `""`
		}
		v = strings.TrimSpace(v)
		n, err := qidoLeaf(Field{Path: []Step{{Tag: k.Tag}}}, k.Tag, name, v, true, true)
		if err != nil {
			return nil, err
		}
		if n != nil {
			if err := Check(n); err != nil {
				return nil, err
			}
		}
		out[i] = n
	}
	return out, nil
}
