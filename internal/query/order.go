// SPDX-License-Identifier: Apache-2.0

package query

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

// MaxOrderFields is the most fields an order names before the row's id: each
// one more widens the page token and the keyset condition, and three cover
// every order a person sorts a list by in practice (a date, then a number,
// then a name).
const MaxOrderFields = 3

// OrderField is one field the rows of a search are sorted by: ascending, or
// descending when Descending. An absent value sorts last in both directions.
type OrderField struct {
	// Field is the field as a condition writes it.
	Field Field
	// Descending sorts from the largest value down.
	Descending bool
}

// ParseOrder reads an order as a person writes it: a comma list of
// "FIELD [asc|desc]" (the direction in any case), each field written as a condition writes it (keyword,
// tag, catalog field or alias), ascending when no direction is given. Empty
// text, or text of spaces only, is no order: rows come by id. A list that
// cannot be read is a *SyntaxError naming the byte where it went wrong; one
// of more than MaxOrderFields fields is refused as invalid, naming the field
// past the bound. The fields are not looked up: ResolveOrder checks them
// against a registry and a level.
func ParseOrder(text string) ([]OrderField, error) {
	if len(text) > MaxLength {
		return nil, fail(MaxLength, "an order is longer than "+strconv.Itoa(MaxLength)+" bytes")
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	p := &parser{lex: lexer{src: text}}
	var out []OrderField
	for {
		p.lex.skipSpace()
		start := p.lex.pos
		if start >= len(text) || text[start] == ',' {
			return nil, fail(start, "a field is missing: an order is a comma list of FIELD [asc|desc]")
		}
		f, err := p.field()
		if err != nil {
			return nil, err
		}
		if err := checkField(f); err != nil {
			return nil, err
		}
		o := OrderField{Field: f}
		if p.tok.kind == tokIdent {
			// A direction is read in any case ("DESC" as SQL writes it);
			// PrintOrder writes it in lower case.
			switch strings.ToLower(p.tok.text) {
			case "asc":
			case "desc":
				o.Descending = true
			default:
				return nil, fail(p.tok.pos, FieldString(f)+": "+strconv.Quote(p.tok.text)+" is not a direction; write asc or desc after the field")
			}
			if err := p.advance(); err != nil {
				return nil, err
			}
		}
		if len(out) == MaxOrderFields {
			return nil, tooManyFields(f)
		}
		out = append(out, o)
		switch p.tok.kind {
		case tokEOF:
			return out, nil
		case tokComma:
		default:
			return nil, fail(p.tok.pos, FieldString(f)+": expected asc, desc, \",\" or the end after the field")
		}
	}
}

// tooManyFields refuses an order that names f past MaxOrderFields.
func tooManyFields(f Field) error {
	return &fieldError{field: FieldString(f), why: "an order names at most " + strconv.Itoa(MaxOrderFields) +
		" fields, then the row's id; this field is one more"}
}

// PrintOrder writes an order in its canonical form: each field as
// FieldString writes it, " desc" after a descending one, joined by ", ".
// ParseOrder of what PrintOrder writes gives the same order. It is what a
// page token's binding and an audit entry hold (fields and directions, never
// values), so it is printed from the order ResolveOrder returns.
func PrintOrder(o []OrderField) string {
	var b strings.Builder
	for i, f := range o {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(FieldString(f.Field))
		if f.Descending {
			b.WriteString(" desc")
		}
	}
	return b.String()
}

// ResolveOrder returns o as the registry's own fields name it, for a search
// over the rows of level, and refuses an order the level cannot be sorted by,
// naming the field and the reason: a field the registry does not hold, one
// held at another level, a multi-valued one (a row has no single value to
// sort by), an alias kept to a level (it names a value of other rows), more
// than MaxOrderFields fields, or a field named twice (by any of its names).
// Each alias is replaced by its target, so Print, the binding and the audit
// are the same whichever name the order used. o is never changed.
func (r *Registry) ResolveOrder(o []OrderField, level Level) ([]OrderField, error) {
	if _, ok := r.tables[level]; !ok {
		return nil, invalid("no search table at level " + string(level))
	}
	out := make([]OrderField, 0, len(o))
	seen := map[string]string{}
	for i, f := range o {
		if i == MaxOrderFields {
			return nil, tooManyFields(f.Field)
		}
		resolved, written, err := r.sortField(f.Field, level)
		if err != nil {
			return nil, err
		}
		key := FieldString(resolved)
		if first, dup := seen[key]; dup {
			why := "it is named twice in the order"
			if first != written {
				why = "it names " + key + ", which the order already sorts by as " + first
			}
			return nil, &fieldError{field: written, why: why}
		}
		seen[key] = written
		out = append(out, OrderField{Field: resolved, Descending: f.Descending})
	}
	return out, nil
}

// sortField returns the registered field f names, and f as it was written,
// when the rows of level can be sorted by it.
func (r *Registry) sortField(f Field, level Level) (Field, string, error) {
	written := FieldString(f)
	if a, ok := r.aliases[written]; ok {
		if a.At != "" {
			// An alias kept to a level names a target held at one level
			// (NewRegistry).
			target := r.levels[a.Target][0]
			return Field{}, written, &fieldError{field: written, why: "it means has " + string(target) + " (" + a.Target +
				" ...), a value of other rows than the " + string(level) + "'s own; sort by " + a.Target + " in a search of " +
				string(target)}
		}
		f = a.target
	}
	if _, err := r.sortColumn(f, level, written); err != nil {
		return Field{}, written, err
	}
	return f, written, nil
}

// sortColumn returns the column the rows of level are sorted by for the
// registered field f, written as written: the field's column at that level,
// so a field held at several levels sorts each level's rows by their own
// value.
func (r *Registry) sortColumn(f Field, level Level, written string) (Column, error) {
	col, ok := r.ColumnAt(f, level)
	if !ok {
		held := r.Levels(f)
		if len(held) == 0 {
			return Column{}, &fieldError{field: written, why: "it is not a search attribute, so the rows cannot be sorted by it", unknown: true}
		}
		a := "a "
		if level == LevelInstance {
			a = "an "
		}
		return Column{}, &fieldError{field: written, why: "it is held at level " + heldAt(held) + "; " + a + string(level) +
			" cannot be sorted by it"}
	}
	if col.Values != "" {
		return Column{}, &fieldError{field: written, why: "it is multi-valued, so a row has no single value to sort by"}
	}
	return col, nil
}

// SortKey is one compiled field of a Sort.
type SortKey struct {
	// Field is the field, as FieldString writes it.
	Field string
	// Descending sorts from the largest value down.
	Descending bool
	// Column is the field's column.
	Column Column
	// Expr is the SQL of the value sorted by, qualified by the table's
	// alias: the folded column when the field has one (case and accents
	// ignored, so "mr" and "MR" sit together), else the exact column; on a
	// column that keeps an absent value as empty text (EmptyAbsent),
	// NULLIF(column, '') so that empty text is absent and sorts last.
	Expr string
}

// Sort is an order compiled for one level's table: the ORDER BY of its
// pages, the values a page token holds, and the keyset condition that starts
// the next page after a row. Its keys are followed by the row's id, so the
// order is total and a walk by pages neither repeats nor loses a row. The id
// goes the first key's way (ascending when there is none): an order of one
// field is then the index on (field, id) read forward or backward, which
// both databases walk without sorting, and a descending order is the
// ascending one reversed but for the absent values, last in both.
type Sort struct {
	// Keys are the fields sorted by, in order; none sorts by id alone.
	Keys []SortKey
	// ID is the row's id, qualified by the table's alias: the last key. It
	// is the table's Key, or the first key's JoinKey when it has one.
	ID string
	// Descending says the id sorts from the largest down: the first key
	// does.
	Descending bool
}

// Sort compiles an order for a search over the rows of level, whose table
// has the alias alias (SQL.Alias). The order is resolved and checked first
// (ResolveOrder), so an order a person wrote may be passed as it is. An
// empty order sorts by id alone.
//
// Text sorts in byte order on both databases (COLLATE "C" on Postgres,
// BINARY on SQLite), numbers numerically, and dates, times and date-times as
// their stored text, which is their order in time.
func (r *Registry) Sort(o []OrderField, level Level, alias string) (Sort, error) {
	if !identifier.MatchString(alias) {
		return Sort{}, errors.New("query: " + strconv.Quote(alias) + " is not a plain identifier")
	}
	o, err := r.ResolveOrder(o, level)
	if err != nil {
		return Sort{}, err
	}
	t := r.tables[level]
	s := Sort{ID: alias + "." + t.Key}
	for _, f := range o {
		col, _ := r.ColumnAt(f.Field, level)
		expr := alias + "." + col.Exact
		if col.Folded != "" {
			expr = alias + "." + col.Folded
		}
		if col.EmptyAbsent {
			expr = "NULLIF(" + expr + ", '')"
		}
		s.Keys = append(s.Keys, SortKey{Field: FieldString(f.Field), Descending: f.Descending, Column: col, Expr: expr})
	}
	s.Descending = len(o) > 0 && o[0].Descending
	if len(s.Keys) > 0 && s.Keys[0].Column.JoinKey != "" {
		// The row's id as the joined table holds it: the same value, which
		// that table's index on (column, id) ends with.
		s.ID = alias + "." + s.Keys[0].Column.JoinKey
	}
	return s, nil
}

// Values returns the SQL of the values a page token holds for its last row,
// one per key in order: what a page selects beside the row's id, and what
// After is given back.
func (s Sort) Values() []string {
	out := make([]string, len(s.Keys))
	for i, k := range s.Keys {
		out[i] = k.Expr
	}
	return out
}

// OrderBy returns the ORDER BY list: each key with its direction and NULLS
// LAST, written out because the databases differ without it (Postgres puts
// NULL first when descending, SQLite first when ascending), then the row's
// id the first key's way.
func (s Sort) OrderBy() string {
	var b strings.Builder
	for _, k := range s.Keys {
		b.WriteString(k.Expr)
		if k.Descending {
			b.WriteString(" DESC")
		}
		b.WriteString(" NULLS LAST, ")
	}
	b.WriteString(s.ID)
	if s.Descending {
		b.WriteString(" DESC")
	}
	return b.String()
}

// IDAfter returns the comparison of the row's id that holds after id in the
// order: "<" when the id sorts from the largest down, else ">".
func (s Sort) IDAfter() string {
	if s.Descending {
		return " < "
	}
	return " > "
}

// After returns the condition that holds for the rows after the row whose
// sort values are values (one per key, as Values selects them: nil for an
// absent value, a string for text, a date or a time, a float64 or an int64
// for a number, a timestamp as its database binds it: a time.Time, or
// SQLite's int64 of microseconds) and whose id is id, in the order OrderBy writes. Each value
// is bound through bind, which returns its placeholder, in the order the
// text holds them; the text holds only the keys' SQL, fixed fragments and
// placeholders.
//
// For a key whose value is present, a row is after when its value comes
// after it in the key's direction, or is absent (an absent value sorts
// last), or is equal and the row is after by the keys that follow; for a key
// whose value is absent, only a row whose value is absent too and that is
// after by the keys that follow. The last key is the id: greater, or less
// when it sorts from the largest down (IDAfter).
func (s Sort) After(values []any, id int64, bind func(any) string) (string, error) {
	if len(values) != len(s.Keys) {
		return "", invalid("a page token holds " + strconv.Itoa(len(values)) + " sort values for an order of " + strconv.Itoa(len(s.Keys)))
	}
	vals := make([]any, len(values))
	for i, k := range s.Keys {
		v, err := sortValue(k, values[i])
		if err != nil {
			return "", err
		}
		vals[i] = v
	}
	var b strings.Builder
	s.after(&b, vals, 0, id, bind)
	return b.String(), nil
}

// after writes the condition from key i on, binding in the order of the
// text.
func (s Sort) after(b *strings.Builder, vals []any, i int, id int64, bind func(any) string) {
	if i == len(s.Keys) {
		b.WriteString(s.ID + s.IDAfter() + bind(id))
		return
	}
	k := s.Keys[i]
	if vals[i] == nil {
		b.WriteString("(" + k.Expr + " IS NULL AND ")
		s.after(b, vals, i+1, id, bind)
		b.WriteString(")")
		return
	}
	cmp := " > "
	if k.Descending {
		cmp = " < "
	}
	b.WriteString("(" + k.Expr + cmp + bind(vals[i]) + " OR " + k.Expr + " IS NULL OR (" + k.Expr + " = " + bind(vals[i]) + " AND ")
	s.after(b, vals, i+1, id, bind)
	b.WriteString("))")
}

// sortValue checks one value a page token holds for k and returns it as the
// key compares it: nil for absent (and for empty text on an EmptyAbsent
// column, which its key reads as absent), a float64 for a number, a
// timestamp as it is given, a string otherwise. A value of another kind is
// refused, naming the field.
func sortValue(k SortKey, v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	if k.Column.Type == TypeTimestamp {
		// A time.Time, or the integer of microseconds SQLite holds: the
		// caller gives it in the form its database binds.
		switch v.(type) {
		case time.Time, int64:
			return v, nil
		}
		return nil, &fieldError{field: k.Field, why: "a page token holds a value that is not a time for it"}
	}
	if k.Column.Type == TypeNumber {
		switch n := v.(type) {
		case float64:
			return n, nil
		case int64:
			return float64(n), nil
		}
		return nil, &fieldError{field: k.Field, why: "a page token holds a value that is not a number for it"}
	}
	t, ok := v.(string)
	if !ok {
		return nil, &fieldError{field: k.Field, why: "a page token holds a value that is not text for it"}
	}
	if t == "" && k.Column.EmptyAbsent {
		return nil, nil
	}
	return t, nil
}
