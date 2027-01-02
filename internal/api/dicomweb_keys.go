// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"strings"

	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
)

// Every key of a QIDO-RS search, at every level, is read into a condition
// by query.FromQIDO, whose leaf builder also reads a C-FIND's keys
// (query.FromCFind), so a value means one thing in both services (PS3.18
// 8.3.4, PS3.4 C.2.2.2): a UID or a list of them, a range of a date, a
// time or a date and time, a pattern of "*" and "?", a person's name
// compared without regard to case, a number compared as a number. The
// condition is matched by the search tables where they serve the request,
// and on each row read otherwise (query.Eval over the row's values), by
// the same comparisons either way. A value the attribute cannot take is
// refused 400 at every level, whichever path would serve it.

// keyCond is one key of a search and its condition over the attribute it
// names.
type keyCond struct {
	key dicomweb.Key
	// node is nil for a key that matches every row.
	node query.Node
	// fuzzy is a person's name the search matches fuzzily (PS3.18 8.3.4.2),
	// and node is then nil; nil for any other key.
	fuzzy *search.FuzzyName
}

// keyConditions returns the condition of each key of q, in its order.
func keyConditions(q dicomweb.Query) ([]keyCond, *dicomweb.Error) {
	out := make([]keyCond, 0, len(q.Keys))
	for _, k := range q.Keys {
		fuzzy, text := fuzzyKey(q, k), keyText(k)
		if fuzzy {
			// Its padding is taken off on both sides, as a C-FIND's is.
			text = strings.TrimSpace(text)
		}
		n, _, err := query.FromQIDO([]query.QIDOParam{{Key: k.Keyword, Value: text}})
		if err != nil {
			// The message names the key, never its value (query.QIDOError).
			return nil, &dicomweb.Error{Status: http.StatusBadRequest, Message: err.Error()}
		}
		c := keyCond{key: k, node: n}
		if fuzzy && n != nil {
			// The value was read above all the same, so what is refused is
			// refused alike with fuzzy matching and without.
			name, err := search.NewFuzzyName(uint32(k.Tag), text)
			if err != nil {
				return nil, &dicomweb.Error{Status: http.StatusBadRequest, Message: k.Keyword + " cannot be read as a person's name"}
			}
			c.node, c.fuzzy = nil, name
		}
		out = append(out, c)
	}
	return out, nil
}

// keyText writes a key's value back as the request gave it: a list of UIDs
// joined by ",", a range as its two bounds around "-".
func keyText(k dicomweb.Key) string {
	switch k.Match {
	case dicomweb.MatchList:
		return strings.Join(k.UIDs, ",")
	case dicomweb.MatchRange:
		return k.Low + "-" + k.High
	}
	return k.Value
}

// rowMatches reports whether a row satisfies the condition of every key
// skip does not set aside (nil sets none aside), the values of each
// attribute read by values: none for an attribute the row does not hold,
// which no key with a value matches.
func rowMatches(conds []keyCond, skip func(dicomweb.Key) bool, values func(tag.Tag) ([]string, error)) (bool, error) {
	input := query.Input{Values: func(f query.Field) ([]string, error) {
		return values(tag.Tag(f.Path[len(f.Path)-1].Tag))
	}}
	for _, c := range conds {
		if c.node == nil || (skip != nil && skip(c.key)) {
			continue
		}
		r, err := query.Eval(c.node, input)
		if err != nil {
			return false, err
		}
		if r.Truth != query.True {
			return false, nil
		}
	}
	return true, nil
}

// skipStudy sets aside the Study Instance UID, which a search of the
// series or the instances of one study matches by reading that study's
// rows only.
func skipStudy(k dicomweb.Key) bool { return k.Tag == dicomweb.TagStudyInstanceUID }
