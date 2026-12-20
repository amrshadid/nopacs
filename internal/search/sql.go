// SPDX-License-Identifier: Apache-2.0

package search

import (
	"database/sql"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/query"
)

// The statements that write a series' row, in the "?" placeholders every
// SQL driver of this repository's transactions takes. They hold only the
// names of the attributes' columns, which are constants of this package,
// and placeholders; every value is a parameter.

// singles are the attributes held in the series' row, in column order.
func singles() []Attribute {
	var out []Attribute
	for _, a := range attributes {
		if !a.Multi {
			out = append(out, a)
		}
	}
	return out
}

// rowColumns returns the columns the row statements write after series_id,
// in the order Args gives their values.
func rowColumns() []string {
	cols := []string{"source_uid"}
	for _, a := range singles() {
		cols = append(cols, a.Column())
		if a.Folded {
			cols = append(cols, a.FoldedColumn())
		}
	}
	return cols
}

// Mode says when a row the series already has is changed.
type Mode int

// The modes of a write.
const (
	// Lowest changes the row only when it was read from a file with a
	// higher SOP Instance UID than the one given (Row.Source): files
	// archived in any order, in any number of commits, leave the row of
	// the lowest UID, which is what a rebuild reads from the metadata
	// file.
	Lowest Mode = iota
	// LowestOrSame is Lowest, and also changes a row read from the same
	// file: an edit or a replace of that file gives the row its new values,
	// and one of a file with a higher UID leaves it.
	LowestOrSame
	// Replace changes the row whatever its source: an undo gives back the
	// row an edit changed, a backfill fills a row.
	Replace
)

// UpsertSQL returns the statement that writes a series' row: the values
// given by Args. It changes one row when it wrote, none when the mode left
// the row as it was.
func UpsertSQL(m Mode) string { return upserts[m] }

// The forms of the upsert, made once.
var upserts = [...]string{Lowest: buildUpsert(Lowest), LowestOrSame: buildUpsert(LowestOrSame), Replace: buildUpsert(Replace)}

// buildUpsert writes UpsertSQL's statement.
func buildUpsert(m Mode) string {
	cols := rowColumns()
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(cols)+1), ", ")
	set := make([]string, len(cols))
	for i, c := range cols {
		set[i] = c + " = excluded." + c
	}
	q := "INSERT INTO " + SeriesTable + " (series_id, " + strings.Join(cols, ", ") + ") VALUES (" + marks + ") ON CONFLICT (series_id) DO UPDATE SET " +
		strings.Join(set, ", ")
	switch m {
	case Lowest:
		q += " WHERE " + SeriesTable + ".source_uid > excluded.source_uid"
	case LowestOrSame:
		q += " WHERE " + SeriesTable + ".source_uid >= excluded.source_uid"
	}
	return q
}

// Args returns the values UpsertSQL takes for a series' row: a missing
// value is NULL, a text value is followed by its folded form when the
// attribute has one.
func Args(seriesID int64, r Row) []any {
	r = r.Normal()
	source := r.Source
	if source == "" {
		source = NoSource
	}
	args := []any{seriesID, source}
	for i, a := range attributes {
		if a.Multi {
			continue
		}
		c := r.Cells[i]
		switch {
		case a.Type == query.TypeNumber:
			if c.Number == nil {
				args = append(args, nil)
			} else {
				args = append(args, *c.Number)
			}
		case len(c.Texts) == 0:
			args = append(args, nil)
			if a.Folded {
				args = append(args, nil)
			}
		default:
			// Cut here as well as at extraction, so a row made some other
			// way (a test, a row decoded from an older form) is stored
			// within MaxText too.
			args = append(args, Cap(c.Texts[0]))
			if a.Folded {
				// Folding may lengthen a text (one character to several),
				// so the folded form is cut again: it is what an order by
				// the field reads and its page token holds (MaxText).
				args = append(args, Cap(query.Fold(c.Texts[0])))
			}
		}
	}
	return args
}

// The columns of a values table that keep each value's place, so a reader
// is given the values in the order the file wrote them: a multi-valued
// attribute's order carries meaning (Image Type's first value says ORIGINAL
// or DERIVED, PS3.3 C.7.6.1.1.2), and a person's name is held one row per
// component group, which a reader joins back into the name.
const (
	// PlaceColumn is the value's place among the attribute's values, from 0.
	PlaceColumn = "place"
	// GroupColumn is a person's name's component group the row holds: 0
	// alphabetic, 1 ideographic, 2 phonetic (PS3.5 6.2.1.2); 0 for every
	// other value.
	GroupColumn = "name_group"
)

// Value is one row of an attribute's values table.
type Value struct {
	// Table is the values table, Column its exact column and Folded its
	// folded one.
	Table, Column, Folded string
	// Place is the value's place among the attribute's values, and Group
	// the component group of a person's name it holds (PlaceColumn,
	// GroupColumn).
	Place, Group int
	// Text and FoldedText are the value as written and folded.
	Text, FoldedText string
}

// Values returns the rows the values tables hold for a series' row: one for
// each value of each multi-valued attribute that is not empty, with its
// place; a person's name one for each of its component groups that is not
// empty, so a comparison matches a name by any of them, as routing does
// (query.Values).
func Values(r Row) []Value {
	return valuesOf(attributes, r.Normal().Cells)
}

// valuesOf returns the rows the values tables of attrs hold for the cells of
// one row (one for each of attrs), as Values describes.
func valuesOf(attrs []Attribute, cells []Cell) []Value {
	var out []Value
	for i, a := range attrs {
		if !a.Multi {
			continue
		}
		add := func(place, group int, t string) {
			if t != "" {
				out = append(out, Value{Table: a.Values(), Column: a.Column(), Folded: a.FoldedColumn(), Place: place, Group: group,
					Text: t, FoldedText: query.Fold(t)})
			}
		}
		for place, t := range cells[i].Texts {
			if !a.isName() {
				add(place, 0, t)
				continue
			}
			for g, text := range query.NameGroups(t) {
				add(place, g, text)
			}
		}
	}
	return out
}

// isName reports whether the attribute is a person's name (VR PN by the
// data dictionary), held one row per component group.
func (a Attribute) isName() bool { return a.Kind() == KindPersonName }

// InsertValueSQL returns the statement that writes one row of a values
// table, taking the values InsertArgs gives.
func InsertValueSQL(v Value) string {
	return "INSERT INTO " + v.Table + " (series_id, " + PlaceColumn + ", " + GroupColumn + ", " + v.Column + ", " + v.Folded + ") VALUES (?, ?, ?, ?, ?)"
}

// InsertArgs returns the values InsertValueSQL takes for the row of a
// series: its id, the value's place and group, the value and its folded
// form.
func (v Value) InsertArgs(seriesID int64) []any {
	return []any{seriesID, v.Place, v.Group, v.Text, v.FoldedText}
}

// Part is one row of a values table as a reader reads it back (SelectValuesSQL).
type Part struct {
	// Place and Group are the row's place and component group.
	Place, Group int
	// Text is the value, or the group of a person's name, as written.
	Text string
}

// Assemble returns the values of one attribute of one row from the rows
// its values table holds, in any order: each value at its place, an empty
// one where no row holds a place between two that do, and a person's name
// whole, its groups joined by "=" in their places, the empty groups at its
// end left out (query.WholeName). It gives back the cell Extract made.
func Assemble(parts []Part) []string {
	parts = slices.Clone(parts)
	slices.SortFunc(parts, func(a, b Part) int {
		if a.Place != b.Place {
			return a.Place - b.Place
		}
		return a.Group - b.Group
	})
	var out []string
	var groups []string
	flush := func() {
		if len(out) > 0 {
			out[len(out)-1] = strings.Join(groups, "=")
		}
	}
	for _, p := range parts {
		if p.Place < 0 || p.Group < 0 {
			continue
		}
		if p.Place >= len(out) {
			flush()
			for len(out) <= p.Place {
				out = append(out, "")
			}
			groups = groups[:0]
		}
		for len(groups) <= p.Group {
			groups = append(groups, "")
		}
		groups[p.Group] = p.Text
	}
	flush()
	return out
}

// DeleteValuesSQL returns one statement for each values table, each
// removing the rows of one series, taking its id.
func DeleteValuesSQL() []string { return deleteValues }

// deleteValues are DeleteValuesSQL's statements, made once.
var deleteValues = func() []string {
	var out []string
	for _, a := range attributes {
		if a.Multi {
			out = append(out, "DELETE FROM "+a.Values()+" WHERE series_id = ?")
		}
	}
	return out
}()

// SelectSQL returns the statement that reads a series' row, taking its id;
// Dest and Finish read it.
func SelectSQL() string {
	return "SELECT " + strings.Join(rowColumns(), ", ") + " FROM " + SeriesTable + " WHERE series_id = ?"
}

// Reading is the destinations a row of SelectSQL is scanned into, and
// what it made of them.
type Reading struct {
	source  string
	texts   []sql.NullString
	folded  []sql.NullString
	numbers []sql.NullFloat64
}

// Dest returns the values to scan a row of SelectSQL into, in its column
// order.
func (g *Reading) Dest() []any {
	g.texts = make([]sql.NullString, len(attributes))
	g.folded = make([]sql.NullString, len(attributes))
	g.numbers = make([]sql.NullFloat64, len(attributes))
	dest := []any{&g.source}
	for i, a := range attributes {
		if a.Multi {
			continue
		}
		if a.Type == query.TypeNumber {
			dest = append(dest, &g.numbers[i])
			continue
		}
		dest = append(dest, &g.texts[i])
		if a.Folded {
			dest = append(dest, &g.folded[i])
		}
	}
	return dest
}

// SelectValuesSQL returns the statement that reads the rows of one
// multi-valued attribute of a series, taking its id: each row's place,
// group and value, which Assemble makes the attribute's values.
func SelectValuesSQL(a Attribute) string {
	return "SELECT " + PlaceColumn + ", " + GroupColumn + ", " + a.Column() + " FROM " + a.Values() + " WHERE series_id = ?"
}

// Finish returns the row a series of Dest read, with the values the caller
// read of each multi-valued attribute (by keyword, as Assemble gives them).
func (g *Reading) Finish(multi map[string][]string) Row {
	r := Row{Source: g.source, Cells: make([]Cell, len(attributes))}
	for i, a := range attributes {
		switch {
		case a.Multi:
			r.Cells[i].Texts = append([]string(nil), multi[a.Keyword]...)
		case a.Type == query.TypeNumber:
			if g.numbers[i].Valid {
				v := g.numbers[i].Float64
				r.Cells[i].Number = &v
			}
		case g.texts[i].Valid:
			r.Cells[i].Texts = []string{g.texts[i].String}
		}
	}
	return r
}
