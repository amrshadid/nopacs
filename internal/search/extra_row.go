// SPDX-License-Identifier: Apache-2.0

package search

import (
	"fmt"
	"strconv"

	"github.com/amrshadid/nopacs/internal/query"
)

// ExtractExtras reads the values of extras from a header in the DICOM JSON
// form the series' metadata file keeps (PS3.18 Annex F), each as a cell of
// its keyword: every value in the order the file writes it, as the
// attribute's column holds it (query.ColumnValue; a number written back as
// the shortest text of its value), a person's name whole (query.Written). A
// value that is not of the attribute's type, or longer than
// MaxExtraValueBytes, is kept as "" so the others keep their places; the
// empty values at the end are left out, and the values past MaxExtraValues
// dropped. Every attribute of extras has a cell, empty when the header holds
// no value of it (Row.Extra says why). A header that cannot be read gives
// every attribute an empty cell, as a file without the attributes does: a
// search is a way to find what is held, never a condition of holding it.
func ExtractExtras(js []byte, extras []Extra) map[string]Cell {
	out := make(map[string]Cell, len(extras))
	if len(extras) == 0 {
		return out
	}
	keys := make(map[string]bool, len(extras))
	for _, x := range extras {
		out[x.Keyword] = Cell{}
		if f := x.Field(); len(f.Path) == 1 {
			keys[fmt.Sprintf("%08X", f.Path[0].Tag)] = true
		}
	}
	ds := datasetOf(js, keys)
	if ds == nil {
		return out
	}
	for _, x := range extras {
		f := x.Field()
		if len(f.Path) != 1 {
			continue
		}
		vals, err := query.Written(ds, f, false)
		if err != nil {
			continue
		}
		if len(vals) > MaxExtraValues {
			vals = vals[:MaxExtraValues]
		}
		texts := make([]string, len(vals))
		for i, v := range vals {
			if len(v) > MaxExtraValueBytes {
				continue
			}
			text, num, ok := query.ColumnValue(x.Type(), v)
			switch {
			case !ok:
			case x.Type() == query.TypeNumber:
				texts[i] = strconv.FormatFloat(num, 'g', -1, 64)
			default:
				texts[i] = text
			}
		}
		for len(texts) > 0 && texts[len(texts)-1] == "" {
			texts = texts[:len(texts)-1]
		}
		if len(texts) > 0 {
			out[x.Keyword] = Cell{Texts: texts}
		}
	}
	return out
}

// ExtraValue is one row of ExtraTable.
type ExtraValue struct {
	// No is the attribute's number; Place the value's place among its
	// values, and Group the component group of a person's name the row holds
	// (PlaceColumn, GroupColumn).
	No, Place, Group int
	// Value is the value as its column holds it; Folded its folded form,
	// nil for an attribute that keeps none; Number the number of a number
	// attribute, nil otherwise.
	Value  string
	Folded any
	Number any
}

// ExtraValues returns the rows ExtraTable holds of one attribute of a
// series, whose values are the cell's (ExtractExtras): one for each value
// that is not empty, with its place; a person's name one for each of its
// component groups that is not empty, so a comparison matches a name by any
// of them, as routing and the built-in values tables do.
func ExtraValues(x Extra, c Cell) []ExtraValue {
	var out []ExtraValue
	add := func(place, group int, t string) {
		if t == "" {
			return
		}
		v := ExtraValue{No: x.No, Place: place, Group: group, Value: t}
		switch {
		case x.Type() == query.TypeNumber:
			n, err := strconv.ParseFloat(t, 64)
			if err != nil {
				return
			}
			v.Number = n
		case x.folded():
			v.Folded = query.Fold(t)
		}
		out = append(out, v)
	}
	for place, t := range c.Texts {
		if x.Kind != KindPersonName {
			add(place, 0, t)
			continue
		}
		for g, text := range query.NameGroups(t) {
			add(place, g, text)
		}
	}
	return out
}

// The statements of ExtraTable and its hidden copy, in the "?" placeholders
// every SQL driver of this repository's transactions takes.
const (
	// InsertExtraSQL writes one row, taking the series' id and then
	// ExtraValue.Args.
	InsertExtraSQL = "INSERT INTO " + ExtraTable + " (series_id, " + ExtraPick + ", " + PlaceColumn + ", " + GroupColumn +
		", value, folded, number) VALUES (?, ?, ?, ?, ?, ?, ?)"
	// InsertHiddenExtraSQL writes one row of the hidden copy, taking the
	// correction's id, the series' id and then ExtraValue.Args.
	InsertHiddenExtraSQL = "INSERT INTO " + HiddenPrefix + ExtraTable + " (correction_id, series_id, " + ExtraPick + ", " + PlaceColumn +
		", " + GroupColumn + ", value, folded, number) VALUES (?, ?, ?, ?, ?, ?, ?, ?)"
	// DeleteExtraSQL removes one attribute's rows of a series, taking the
	// series' id and the attribute's number.
	DeleteExtraSQL = "DELETE FROM " + ExtraTable + " WHERE series_id = ? AND " + ExtraPick + " = ?"
	// DeleteHiddenExtraSQL removes one attribute's rows of a hidden series,
	// taking the correction's id, the series' id and the number.
	DeleteHiddenExtraSQL = "DELETE FROM " + HiddenPrefix + ExtraTable + " WHERE correction_id = ? AND series_id = ? AND " + ExtraPick + " = ?"
	// SelectExtraSQL reads the rows of a series, taking its id: each row's
	// number, place, group and value, which Assemble makes the values of
	// each attribute.
	SelectExtraSQL = "SELECT " + ExtraPick + ", " + PlaceColumn + ", " + GroupColumn + ", value FROM " + ExtraTable + " WHERE series_id = ?"
)

// Args returns the values after the series' id that InsertExtraSQL takes.
func (v ExtraValue) Args() []any {
	return []any{v.No, v.Place, v.Group, v.Value, v.Folded, v.Number}
}
