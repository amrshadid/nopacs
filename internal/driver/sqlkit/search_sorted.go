// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A sorted search is served one of two ways, decided before any row is read
// from the query alone, so every page of one walk is served the same way:
//
//   - by index order, when the order is one field that has an index on
//     (field, id) (search.OrderIndexes) and the condition is empty or
//     compares only that field by what the same index serves: the database
//     walks the index, and a page costs the same whatever the tenant's
//     size;
//   - bounded, for any other search: the first page counts the matches up
//     to the bound the query carries (the setting search.sort-rows), refuses
//     a search that matches more, and the database sorts the matches; later
//     pages take the case from their cursor and count nothing again.
//
// A masked key's restriction does not change the case: it filters, as it
// does an unsorted page.

// The cases a sorted page's cursor records.
const (
	// sortByIndex is a walk of an index on (field, id).
	sortByIndex = "i"
	// sortBounded is a sort of at most the bound's matches.
	sortBounded = "b"
)

// SortPosition is the row a page of a sorted search resumes after: its sort
// values, one per key of the order (nil for an absent value, a string for
// text, a date or a time, a float64 for a number, a time.Time in UTC for a
// timestamp), and its id.
type SortPosition struct {
	// Values are the row's sort values, as query.Sort.Values selects them.
	Values []any
	// ID is the row's id.
	ID int64
}

// bound returns the position with each timestamp in the form the driver's
// columns hold a time (CatalogSQL.Time: microseconds on SQLite, a time on
// Postgres), what a statement binds; nil stays nil.
func (r SearchReader[T]) bound(p *SortPosition) *SortPosition {
	if p == nil {
		return nil
	}
	out := &SortPosition{ID: p.ID, Values: slices.Clone(p.Values)}
	for i, v := range out.Values {
		if t, ok := v.(time.Time); ok {
			out.Values[i] = r.SQL.Time(t)
		}
	}
	return out
}

// SortPart is one statement of a page walked in index order: a condition on
// the rows of one stretch of the order and the order of that stretch. A page
// reads the parts in turn until it holds enough rows.
type SortPart struct {
	// Where is the condition, with the compiled search's own.
	Where string
	// Args are the values the compiled search and Where bind, in order.
	Args []any
	// OrderBy is the stretch's ORDER BY.
	OrderBy string
	// ByID says the stretch keeps one value of the column (the rows of the
	// last row's value after its id, or the rows without a value) and is
	// read in the order of ids: the field's index serves it as an equality
	// and a range of the id, and the primary key serves it too.
	ByID bool
}

// IndexOrderParts returns the statements a page of a search sorted by one
// field reads in turn, in index order, after the row at after (the first
// page when nil): the search compiled for the level (sq), its order compiled
// for the same alias (s, of one key) and the index that gives that order
// (ix). Each part is one range of the index, read forward for an ascending
// field and backward for a descending one, the row's id going the same way.
// The values of after are bound as they are: a timestamp in the form the
// driver's columns hold a time.
//
// The parts split what one ORDER BY with NULLS LAST would mix, so that no
// part needs a sort: an index keeps absent values (NULL, or empty text on a
// column that keeps an absent value so) at one end, Postgres last and
// SQLite first, so the rows with a value and those without are read apart.
// After a row with a value, the rows of the same value after its id come
// first (an equality and a range of the id), then the rows past the value,
// then the rows without one; after a row without a value, the rows without
// one after its id. A top-level OR of these in one condition would bound no
// index range.
func IndexOrderParts(sq query.SQL, s query.Sort, ix search.OrderIndex, d query.Dialect, after *SortPosition) ([]SortPart, error) {
	if len(s.Keys) != 1 {
		return nil, fault.New(fault.Internal, "an index serves an order of one field")
	}
	k := s.Keys[0]
	sorted := k.Column.Exact
	if k.Column.Folded != "" {
		sorted = k.Column.Folded
	}
	if sorted != ix.Column {
		return nil, fault.New(fault.Internal, "the index of "+k.Field+" begins with another column than the field sorts by")
	}
	col := sq.Alias + "." + ix.Column
	present, absent := col+" IS NOT NULL", col+" IS NULL"
	switch {
	case k.Column.EmptyAbsent:
		present, absent = col+" <> ''", col+" = ''"
	case k.Column.JoinKey != "":
		// A column read through an outer join: a comparison no NULL meets
		// lets the database read the join as an inner one, from the
		// joined table's index (SQLite takes no IS NOT NULL so).
		present = col + " = " + col
	}
	dir, past := "", " > "
	if k.Descending {
		dir, past = " DESC", " < "
	}
	byValue := col + dir + ", " + s.ID + dir
	if ix.Unique {
		// No two rows hold one value: the column alone orders them, which
		// a unique index gives without the id.
		byValue = col + dir
	}
	byID := s.ID + dir
	part := func(order string, conds ...string) SortPart {
		p := SortPart{Where: "(" + sq.Where + ")", Args: slices.Clone(sq.Args), OrderBy: order, ByID: order == byID}
		for _, c := range conds {
			p.Where += " AND " + c
		}
		return p
	}
	bind := func(p *SortPart, v any) string {
		p.Args = append(p.Args, v)
		return d.Placeholder(len(p.Args))
	}
	var out []SortPart
	switch {
	case after == nil:
		out = append(out, part(byValue, present))
	case len(after.Values) != 1:
		return nil, errBadCursor()
	case after.Values[0] == nil:
		if ix.Held {
			return nil, nil
		}
		p := part(byID, absent)
		p.Where += " AND " + s.ID + s.IDAfter() + bind(&p, after.ID)
		return []SortPart{p}, nil
	default:
		v := after.Values[0]
		if !ix.Unique {
			tie := part(byID)
			tie.Where += " AND " + col + " = " + bind(&tie, v)
			tie.Where += " AND " + s.ID + s.IDAfter() + bind(&tie, after.ID)
			out = append(out, tie)
		}
		rest := part(byValue, present)
		rest.Where += " AND " + col + past + bind(&rest, v)
		out = append(out, rest)
	}
	if !ix.Held {
		out = append(out, part(byID, absent))
	}
	return out, nil
}

// Read returns the statement that reads at most limit rows of the part: each
// row's id, then its sort values (s.Values).
func (p SortPart) Read(sq query.SQL, s query.Sort, limit int) CatalogRead {
	cols := s.ID
	for _, v := range s.Values() {
		cols += ", " + v
	}
	return CatalogRead{SQL: "SELECT " + cols + " FROM " + sq.From + " WHERE " + p.Where + " ORDER BY " + p.OrderBy + // #nosec G202 -- the compiler's text: registry names and placeholders; the limit a validated int.
		" LIMIT " + strconv.Itoa(limit), Args: p.Args}
}

// indexOrder returns the index a search sorted by s walks, and whether it is
// served in index order: an order of one field with an index on (field, id),
// a search not kept to one study, and a condition that is empty or compares
// that field alone (an "and" of such leaves) by an operator the index serves
// on the column it orders by: an equality, a range, a prefix or present.
// The comparison must be on that column: a folded field sorts by its folded
// column, so a comparison of the exact value would make the walk read rows
// the condition then drops.
func indexOrder(q tenant.SearchQuery, s query.Sort) (search.OrderIndex, bool) {
	if len(s.Keys) != 1 || q.StudyUID != "" {
		return search.OrderIndex{}, false
	}
	k := s.Keys[0]
	ix, ok := search.IndexOrder(k.Field, q.Level)
	if !ok {
		return search.OrderIndex{}, false
	}
	if q.Condition == nil {
		return ix, true
	}
	n, err := search.Registry().Resolve(q.Condition, q.Level)
	if err != nil {
		return search.OrderIndex{}, false
	}
	return ix, onlyOn(n, k)
}

// onlyOn reports whether n compares the field of k alone, by what the index
// k sorts by serves.
func onlyOn(n query.Node, k query.SortKey) bool {
	switch n := n.(type) {
	case *query.And:
		for _, c := range n.Children {
			if !onlyOn(c, k) {
				return false
			}
		}
		return len(n.Children) > 0
	case *query.Leaf:
		if query.FieldString(n.Field) != k.Field {
			return false
		}
		switch n.Op {
		case query.OpPresent:
			return true
		case query.OpEqual, query.OpLess, query.OpLessEqual, query.OpGreater, query.OpGreaterEqual, query.OpBetween, query.OpPrefix:
			return k.Column.Folded == "" || n.Fold
		}
	}
	return false
}

// sortedPage reads the ids of one page of a search with an order, and the
// cursor of the next page, empty after the last. sq is the compiled search;
// parts are what the cursor of an unsorted search is bound to, to which the
// printed order is added.
func (r SearchReader[T]) sortedPage(ctx context.Context, q tenant.SearchQuery, sq query.SQL, parts []string) ([]int64, string, error) {
	// The tenant's own registry: an order naming an extra attribute is
	// refused for what it is (several values to a row), not as no field.
	reg, _, err := r.searchRegistry(ctx)
	if err != nil {
		return nil, "", err
	}
	order, err := reg.ResolveOrder(q.Order, q.Level)
	if err != nil {
		return nil, "", searchError(err)
	}
	s, err := reg.Sort(order, q.Level, sq.Alias)
	if err != nil {
		return nil, "", searchError(err)
	}
	if q.OrderCheck {
		return nil, "", nil
	}
	binding := r.Run.Binding(append(slices.Clone(parts), "order", query.PrintOrder(order))...)
	ix, byIndex := indexOrder(q, s)
	kase := sortBounded
	if byIndex {
		kase = sortByIndex
	}
	var after *SortPosition
	if q.Page.Cursor != "" {
		if after, err = decodeSortCursor(q.Page.Cursor, binding, kase, s); err != nil {
			return nil, "", err
		}
	}
	var got []SortPosition
	if byIndex {
		got, err = r.indexPage(ctx, q, sq, s, ix, after)
	} else {
		got, err = r.boundedPage(ctx, q, sq, s, after)
	}
	if err != nil {
		return nil, "", err
	}
	got, last, more := Cut(got, q.Page.Limit)
	ids := make([]int64, len(got))
	for i, g := range got {
		ids[i] = g.ID
	}
	next := ""
	if more {
		next = sortCursor(binding, kase, last)
	}
	return ids, next, nil
}

// indexPage reads up to a page and one row in index order, part by part.
func (r SearchReader[T]) indexPage(ctx context.Context, q tenant.SearchQuery, sq query.SQL, s query.Sort, ix search.OrderIndex, after *SortPosition) ([]SortPosition, error) {
	parts, err := IndexOrderParts(sq, s, ix, r.Dialect, r.bound(after))
	if err != nil {
		return nil, err
	}
	want := q.Page.Limit + 1
	var out []SortPosition
	for _, p := range parts {
		if len(out) == want {
			break
		}
		got, err := r.sortedRows(ctx, p.Read(sq, s, want-len(out)), s)
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	return out, nil
}

// boundedPage reads up to a page and one row of a search the database
// sorts. The first page counts the matches up to the bound first and
// refuses a search of more; a later page resumes after its cursor's row.
func (r SearchReader[T]) boundedPage(ctx context.Context, q tenant.SearchQuery, sq query.SQL, s query.Sort, after *SortPosition) ([]SortPosition, error) {
	if after == nil {
		bound := max(q.SortRows, 1)
		n, err := r.countUpTo(ctx, sq, bound)
		if err != nil {
			return nil, err
		}
		if n > bound {
			return nil, fault.New(fault.Precondition, "the search matches more than "+strconv.FormatInt(bound, 10)+
				" rows, which an order is not made of; narrow the search, sort by the field the condition names, or ask the tenant's admin to raise search.sort-rows")
		}
	}
	p, err := BoundedPart(sq, s, r.Dialect, r.bound(after))
	if err != nil {
		return nil, err
	}
	return r.sortedRows(ctx, p.Read(sq, s, q.Page.Limit+1), s)
}

// BoundedPart returns the statement of a page of a search the database sorts,
// after the row at after (the first page when nil): the search's condition and,
// for a later page, the keyset condition of the rows that come after that row
// in the order, so the rows already served are filtered before the sort and
// are never sorted again, whatever the page's number. The values of after are
// bound as they are: a timestamp in the form the driver's columns hold a time.
func BoundedPart(sq query.SQL, s query.Sort, d query.Dialect, after *SortPosition) (SortPart, error) {
	args := slices.Clone(sq.Args)
	where := "(" + sq.Where + ")"
	if after != nil {
		cond, err := s.After(after.Values, after.ID, func(v any) string {
			args = append(args, v)
			return d.Placeholder(len(args))
		})
		if err != nil {
			return SortPart{}, errBadCursor()
		}
		where += " AND " + cond
	}
	return SortPart{Where: where, Args: args, OrderBy: s.OrderBy()}, nil
}

// sortedRows runs a read of SortPart.Read and scans each row's id and sort
// values: a number as a float64, a timestamp as a time.Time in UTC, text as
// a string, an absent value as nil.
func (r SearchReader[T]) sortedRows(ctx context.Context, read CatalogRead, s query.Sort) ([]SortPosition, error) {
	stamps := slices.ContainsFunc(s.Keys, func(k query.SortKey) bool { return k.Column.Type == query.TypeTimestamp })
	return rows(ctx, r.Run, "the search cannot be run", read, func(row Row, out *SortPosition) error {
		nums := make([]sql.NullFloat64, len(s.Keys))
		texts := make([]sql.NullString, len(s.Keys))
		var times []DBTime
		if stamps {
			times = make([]DBTime, len(s.Keys))
		}
		dest := []any{&out.ID}
		for i, k := range s.Keys {
			switch k.Column.Type {
			case query.TypeNumber:
				dest = append(dest, &nums[i])
			case query.TypeTimestamp:
				dest = append(dest, &times[i])
			default:
				dest = append(dest, &texts[i])
			}
		}
		if err := row.Scan(dest...); err != nil {
			return err
		}
		out.Values = make([]any, len(s.Keys))
		for i, k := range s.Keys {
			switch k.Column.Type {
			case query.TypeNumber:
				if nums[i].Valid {
					out.Values[i] = nums[i].Float64
				}
			case query.TypeTimestamp:
				// DBTime reads NULL as the zero time.
				if !times[i].T.IsZero() {
					out.Values[i] = times[i].T
				}
			default:
				if texts[i].Valid {
					out.Values[i] = texts[i].String
				}
			}
		}
		return nil
	})
}

// sortCursor returns the cursor of a sorted page that resumes after row: the
// case the walk is served by, the row's id, and each sort value with its
// kind, so a number is read back as a number and text as text: "-" for an
// absent value, "n" and the number in its shortest exact form, "u" and a
// timestamp's microseconds since 1970 (the precision both databases keep),
// "t" and the text.
func sortCursor(binding, kase string, row SortPosition) string {
	fields := []string{kase, strconv.FormatInt(row.ID, 10)}
	for _, v := range row.Values {
		switch v := v.(type) {
		case float64:
			fields = append(fields, "n"+strconv.FormatFloat(v, 'g', -1, 64))
		case time.Time:
			fields = append(fields, "u"+strconv.FormatInt(v.UnixMicro(), 10))
		case string:
			fields = append(fields, "t"+v)
		default:
			fields = append(fields, "-")
		}
	}
	return EncodeCursor(ListSearch, binding, fields...)
}

// decodeSortCursor reads a cursor sortCursor made for the same binding and
// case: a cursor of another order, another case or another search, or one
// holding a value of the wrong kind for its key, is refused as every
// refused cursor is.
func decodeSortCursor(cursor, binding, kase string, s query.Sort) (*SortPosition, error) {
	f, err := DecodeCursor(cursor, ListSearch, binding, 2+len(s.Keys))
	if err != nil {
		return nil, err
	}
	if f[0] != kase {
		return nil, errBadCursor()
	}
	id, err := DecodeCursorInt(f[1])
	if err != nil {
		return nil, err
	}
	pos := &SortPosition{ID: id, Values: make([]any, len(s.Keys))}
	for i, k := range s.Keys {
		v := f[2+i]
		number := k.Column.Type == query.TypeNumber
		stamp := k.Column.Type == query.TypeTimestamp
		switch {
		case v == "-":
		case number && len(v) > 1 && v[0] == 'n':
			n, err := strconv.ParseFloat(v[1:], 64)
			if err != nil {
				return nil, errBadCursor()
			}
			pos.Values[i] = n
		case stamp && len(v) > 1 && v[0] == 'u':
			n, err := strconv.ParseInt(v[1:], 10, 64)
			if err != nil {
				return nil, errBadCursor()
			}
			pos.Values[i] = time.UnixMicro(n).UTC()
		case !number && !stamp && v != "" && v[0] == 't':
			pos.Values[i] = v[1:]
		default:
			return nil, errBadCursor()
		}
	}
	return pos, nil
}
