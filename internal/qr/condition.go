// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"errors"
	"strings"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"

	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
)

// tagQueryRetrieveLevel is Query/Retrieve Level (0008,0052), which says
// what an identifier asks for and is answered as it was asked, not
// matched.
const tagQueryRetrieveLevel uint32 = 0x00080052

// tagSpecificCharacterSet is Specific Character Set (0008,0005).
const tagSpecificCharacterSet uint32 = 0x00080005

// catalogLevel returns the catalog's level of a Query/Retrieve level: each
// Query/Retrieve level is the catalog level of the same name; an image is an
// instance.
func catalogLevel(l matching.Level) query.Level {
	switch l {
	case matching.LevelPatient:
		return query.LevelPatient
	case matching.LevelStudy:
		return query.LevelStudy
	case matching.LevelSeries:
		return query.LevelSeries
	}
	return query.LevelInstance
}

// keysOf reads an identifier's keys by the library's one reading of PS3.4
// C.2.2.2 (matching.Compile), with what was agreed for the query.
func keysOf(ident *dataset.Dataset, agreed Agreed) ([]matching.Key, *matching.Identifier, error) {
	id, err := matching.Compile(ident, agreed.options())
	if err != nil {
		return nil, nil, err
	}
	return id.Keys(), id, nil
}

// cfindKey returns a key as query.FromCFind reads it, and false for a key
// that selects nothing (universal matching, C.2.2.2.3) or a sequence key,
// which no column holds.
func cfindKey(k matching.Key) (query.CFindKey, bool) {
	t := uint32(k.Tag())
	switch k.Kind() {
	case matching.KeyUniversal, matching.KeySequence:
		return query.CFindKey{}, false
	case matching.KeyEmpty:
		return query.CFindKey{Tag: t, Empty: true}, true
	}
	vs := k.Values()
	texts := make([]string, len(vs))
	for i, v := range vs {
		texts[i] = v.Text
	}
	return query.CFindKey{Tag: t, Value: strings.Join(texts, `\`)}, true
}

// asksEmpty reports whether a key asks for an attribute absent or empty, the
// value `""` (C.2.2.2.7).
func asksEmpty(k matching.Key) bool {
	ck, ok := cfindKey(k)
	return ok && (ck.Empty || strings.TrimSpace(ck.Value) == `""`)
}

// part is the condition of one key: the search field it is matched on and
// its node at the level searched; with below, its node at that level below,
// to be held by one thing there together with the others of it. A hint only
// leaves out rows its key would not match when they are matched on it, so a
// search without it answers the same and reads more.
type part struct {
	field string
	node  query.Node
	below query.Level
	hint  bool
}

// fromCFind is query.FromCFind with a value its attribute cannot take as the
// refusal A900, and one past the bounds of a key as C000 (boundText).
func fromCFind(cks []query.CFindKey) ([]query.Node, error) {
	for _, k := range cks {
		if err := boundText(k.Tag, k.Value); err != nil {
			return nil, err
		}
	}
	nodes, err := query.FromCFind(cks)
	var qe *query.QIDOError
	if errors.As(err, &qe) {
		return nil, &Refusal{Status: StatusIdentifierDoesNotMatch, Comment: qe.Key + ": " + qe.Why}
	}
	if errors.Is(err, query.ErrInvalid) {
		return nil, &Refusal{Status: StatusUnableToProcess, Comment: "a key's value cannot be searched for"}
	}
	return nodes, err
}

// conditionParts maps the keys include accepts onto conditions at level:
// each key's leaves (query.FromCFind) on the search field that holds its
// attribute (search.KeyCondition), reached through "has" when the field is
// held at another level. A key no field holds is left out; the caller
// matches it on each row, or answers it unmatched. A value its attribute
// cannot take is the refusal A900.
func conditionParts(level query.Level, keys []matching.Key, include func(t uint32) bool) ([]part, error) {
	var cks []query.CFindKey
	for _, k := range keys {
		t := uint32(k.Tag())
		if t == tagQueryRetrieveLevel || !include(t) {
			continue
		}
		ck, ok := cfindKey(k)
		if !ok {
			continue
		}
		if _, ok := search.CFindField(t); !ok {
			continue
		}
		cks = append(cks, ck)
	}
	nodes, err := fromCFind(cks)
	if err != nil {
		return nil, err
	}
	var out []part
	for i, n := range nodes {
		if n == nil {
			continue
		}
		cond, field, _ := search.KeyCondition(level, cks[i].Tag, n)
		out = append(out, part{field: field, node: cond})
	}
	return out, nil
}

// andOf joins parts into one condition; nil for none, every row. The parts
// of a level below are joined into one "has" of it, so one series holds for
// all of them, and those of an image into one image of that series.
func andOf(parts []part) query.Node {
	var own, series, instance []query.Node
	for _, p := range parts {
		switch p.below {
		case query.LevelSeries:
			series = append(series, p.node)
		case query.LevelInstance:
			instance = append(instance, p.node)
		default:
			own = append(own, p.node)
		}
	}
	if len(instance) > 0 {
		has := &query.Has{Level: query.LevelInstance, Child: allOf(instance)}
		if len(series) > 0 {
			series = append(series, has)
		} else {
			own = append(own, has)
		}
	}
	if len(series) > 0 {
		own = append(own, &query.Has{Level: query.LevelSeries, Child: allOf(series)})
	}
	return allOf(own)
}

// allOf joins nodes by "and"; nil for none.
func allOf(nodes []query.Node) query.Node {
	switch len(nodes) {
	case 0:
		return nil
	case 1:
		return nodes[0]
	}
	return &query.And{Children: nodes}
}

// without returns parts without those drop holds for.
func without(parts []part, drop func(part) bool) []part {
	var out []part
	for _, p := range parts {
		if !drop(p) {
			out = append(out, p)
		}
	}
	return out
}

// labelIs is the condition that a patient's label is label, exactly: the
// folded index finds the patient, the exact leaf keeps the answer exact.
func labelIs(label string) query.Node {
	n, _, _ := search.KeyCondition(query.LevelPatient, tagPatientID,
		&query.Leaf{Op: query.OpEqual, Values: []query.Value{{Kind: query.KindText, Text: label}}})
	return n
}

// keyCond is the condition of one key a row is matched on by the reading
// of a QIDO-RS search (query.Eval), not by the DICOM library's matcher.
type keyCond struct {
	tag  uint32
	node query.Node
}

// exactKeys returns the keys a row is not matched on again by the DICOM
// library's matcher, which compares a value as text (C.2.2.2.1), and the
// conditions some of them are matched on instead, so a key means in a
// C-FIND what it means in a QIDO-RS search of the same archive:
//
//   - Above the image level, a key on a date, time or number column of
//     the search tables: the search compares it by value (a number by its
//     value, so "06" is 6; a time with its fraction, trailing zeros apart),
//     exactly, and the row's value is the table's, which is written
//     otherwise than the file's. Matching it again as text would drop what
//     the search found.
//   - At the image level, where no search runs, every key query.FromCFind
//     reads: matched on the row's values by query.Eval, as a QIDO-RS search
//     of instances matches a row. A value its attribute cannot take is the
//     refusal A900.
//
// The keys of agreed are the library's whatever the level: those matched
// only as Extended Negotiation agreed, which no comparison of one column is.
func exactKeys(level matching.Level, keys []matching.Key, skipped, agreed map[uint32]bool) (map[uint32]bool, []keyCond, error) {
	exact := map[uint32]bool{}
	if level != matching.LevelImage {
		for _, k := range keys {
			t := uint32(k.Tag())
			if skipped[t] || agreed[t] || k.Kind() == matching.KeyUniversal {
				continue
			}
			f, ok := search.CFindField(t)
			if !ok {
				continue
			}
			if col, ok := search.Registry().ColumnNear(f, catalogLevel(level)); ok && col.Type != query.TypeText {
				exact[t] = true
			}
		}
		return exact, nil, nil
	}
	var cks []query.CFindKey
	for _, k := range keys {
		t := uint32(k.Tag())
		if t == tagQueryRetrieveLevel || skipped[t] || agreed[t] {
			continue
		}
		if ck, ok := cfindKey(k); ok {
			cks = append(cks, ck)
		}
	}
	nodes, err := fromCFind(cks)
	if err != nil {
		return nil, nil, err
	}
	var conds []keyCond
	for i, n := range nodes {
		if n == nil {
			continue
		}
		exact[cks[i].Tag] = true
		conds = append(conds, keyCond{tag: cks[i].Tag, node: n})
	}
	return exact, conds, nil
}
