// SPDX-License-Identifier: Apache-2.0

package query

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/amrshadid/go-dicom/tag"
)

// ColumnType is the type of the values a search column holds.
type ColumnType int

// The column types. A date is held as DICOM writes a DA value (YYYYMMDD), a
// time as HHMMSS and a date-time as YYYYMMDDHHMMSS, each then its fraction of
// a second when it has one (".25", the zeros at its end left out), so their
// order as text is their order in time on every database: "." sorts before
// every digit, so a fraction sorts after its whole second and before the next.
const (
	// TypeText holds text, its folded form in a second column when one is
	// declared.
	TypeText ColumnType = iota + 1
	// TypeNumber holds a number (double precision).
	TypeNumber
	// TypeDate holds YYYYMMDD.
	TypeDate
	// TypeTime holds HHMMSS[.F].
	TypeTime
	// TypeDateTime holds YYYYMMDDHHMMSS[.F].
	TypeDateTime
	// TypeTimestamp holds a moment the archive recorded (when a row was
	// first archived), as each database holds a time: microseconds since
	// 1970 in an integer on SQLite, a timestamp with time zone on Postgres.
	// A search is sorted by it; no condition compares it, since no value of
	// the language names a moment (a date or a date-time names a day or a
	// time of a day, in no zone). A sort value of it is a time.Time, bound
	// in the database's own form by the caller.
	TypeTimestamp
)

// Index is the set of indexes a column has, which decides the comparisons
// a search can serve on it.
type Index uint8

// The indexes.
const (
	// IndexExact is a btree index on the exact column: equality, lists,
	// ranges and prefixes of the exact value.
	IndexExact Index = 1 << iota
	// IndexFolded is a btree index on the folded column: equality, lists
	// and prefixes of the folded value.
	IndexFolded
	// IndexTrigram is a trigram index on the folded column (pg_trgm GIN on
	// Postgres, an FTS5 table with the trigram tokenizer on SQLite):
	// contains, words, and patterns with three characters in a row.
	IndexTrigram
)

// Column is one searchable field of the search tables.
type Column struct {
	// Field is the field as Parse reads it ("SeriesDescription",
	// "study.date", "(0018,0050)"); the registry keys the column by its
	// canonical spelling (FieldString) and its level.
	Field string
	// Level is the level whose table holds the column. One field may be
	// held at several levels, a column at each: a comparison of it means the
	// value of the rows of the level it is evaluated at.
	Level Level
	// Type is the type of its values.
	Type ColumnType
	// Exact is the name of the column holding the value as written.
	Exact string
	// Folded is the name of the column holding the folded text (Fold), ""
	// for none. Text only.
	Folded string
	// Index is the set of indexes it has.
	Index Index
	// Trigram is the name of the trigram structure over the folded column
	// a dialect needs to name (SQLite's FTS5 table), "" for none.
	Trigram string
	// Values is the name of the table holding the values of a
	// multi-valued attribute, "" for one held in its level's table. It has
	// a row per value that is not empty: a column named as its level
	// table's Key holding the row's key, and the columns Exact and Folded
	// holding the value. A leaf holds when one value matches, as routing
	// holds it. A person's name (PN) is always multi-valued, each value
	// held once per component group that is not empty (alphabetic,
	// ideographic, phonetic, PS3.5 6.2), so a leaf matches a name by any
	// of its groups, as routing matches it; a registry refuses a PN
	// attribute without a values table.
	Values string
	// EmptyAbsent says the column keeps an absent value as empty text, not
	// NULL (a catalog column NOT NULL DEFAULT ''): present, absent and a
	// range then compare it with '' too, since an attribute with no value
	// is absent and matches no range (PS3.4 C.2.2.2.5).
	EmptyAbsent bool
	// JoinKey, when not empty, says Exact is read from another table than
	// the level's, through an outer join on the row's id (a view's column of
	// the catalog's row), and names the column holding that table's id,
	// equal to the level's Key on every row the join finds. An order whose
	// first field it is breaks its ties by JoinKey, so the other table's
	// index on (column, id) gives the order without a sort, and a walk of
	// that index asks for a value with a comparison no NULL meets (column =
	// column): a database reads an outer join from its own side otherwise
	// (SQLite takes no IS NOT NULL as such a comparison).
	JoinKey string
	// UID says the column holds a unique identifier (PS3.5 9.1): text of
	// digits and dots, with no case or accent, so its folded form is itself.
	// A folded comparison of it is compared exactly, on its exact index, and
	// a value that is not a UID is refused (Resolve) rather than matching no
	// row. Text only, with an exact index and no folded column; its values
	// may be held in a values table.
	UID bool
	// PickColumn and Pick, when PickColumn is not empty, say the values
	// table is shared by several columns, each holding its rows under its
	// own number: the column's rows are those whose PickColumn holds Pick.
	// A tenant's extra attributes are held so, one table for all of them,
	// so adding one changes no schema. Pick is the registry's, written into
	// the SQL as a literal (PickWhere), never read from a condition; it
	// leads the values table's indexes, so the database finds one column's
	// values by an index probe. Only with Values.
	PickColumn string
	// Pick is the number of the column's rows in its shared values table.
	Pick int
	// ValuesKey, when not empty, is the column of the values table holding
	// the row's key, where the table names it for its level (patient_id)
	// rather than as its level table's Key (id). Only with Values.
	ValuesKey string
	// Caseless says the column's values have no case and no accent (a
	// name of a fixed lower-case alphabet), so their folded form is
	// themselves: a folded comparison is made exactly, on the exact index,
	// of its values folded (Resolve), and the column needs no folded one.
	// Text only, with an exact index and no folded column.
	Caseless bool
}

// KeyIn returns the column of the column's values table holding the key of a
// row of t, its level's table: ValuesKey, or t's Key when it names none.
func (c Column) KeyIn(t Table) string {
	if c.ValuesKey != "" {
		return c.ValuesKey
	}
	return t.Key
}

// PickWhere returns the condition, followed by " AND ", that keeps the rows
// of a shared values table (Column.PickColumn) that hold the column's values,
// written for the table under alias; "" for a column whose values table is
// its own. Its text is the registry's name and a number, never a value of a
// condition.
func (c Column) PickWhere(alias string) string {
	if c.PickColumn == "" {
		return ""
	}
	return alias + "." + c.PickColumn + " = " + strconv.Itoa(c.Pick) + " AND "
}

// Alias is another name of a registered field: a DICOM attribute that names
// the value a catalog field or another attribute holds ("StudyInstanceUID"
// for "study.study_uid"). A condition may name either; Resolve writes the
// field, so what is printed, logged and bound is the same for both.
type Alias struct {
	// Field is the alias as Parse reads it; its keyword and its tag are one
	// spelling (FieldString), so "(0020,000D)" is "StudyInstanceUID".
	Field string
	// Target is the registered field it names.
	Target string
	// At, when set, is the one level a comparison of the alias is made at:
	// there it means "has" a row of Target's level whose Target matches, and
	// at any other level it is refused; Target is then held at one level, so
	// the "has" has one level to reach. Empty: the alias is Target wherever
	// Target is, at each level that holds it.
	At Level
}

// Table is the search table of one level.
type Table struct {
	// Level is the level whose rows it holds.
	Level Level
	// Name is the table's name.
	Name string
	// Key is the column naming the row's catalog id at its level.
	Key string
	// Row is the column a trigram structure is keyed by (SQLite's rowid);
	// Key when empty.
	Row string
	// Parents names, for each level above, the column holding the id of
	// the row's ancestor at that level.
	Parents map[Level]string
	// Through names, for a level above, the indexed table a "has" of that
	// level finds this level's rows through: the keys of the rows whose
	// ancestor matches, read from the link's index, then this table's rows
	// by their key. It is for a table whose Parents columns no index of the
	// database reaches, such as a view whose joins are outer joins, which
	// SQLite does not reorder: a condition on such a column reads every row
	// of the table. It is used on a database whose Dialect says so
	// (OuterJoinsFixed). A level without one is joined through its Parents
	// column, which every level in Through also has (the correlated half of
	// "every" probes it row by row).
	Through map[Level]Link
}

// Link is a table whose index finds the rows of one level that belong with
// a row above: for a level of Table.Through, the column Key of the link's
// rows (this level's ids) whose Parent column (indexed) holds an id at
// level Via, Via being the level reached or one between, whose own table's
// Parents column then reaches it.
type Link struct {
	// Table is the link's table.
	Table string
	// Key is its column holding the id the level's table holds as Key.
	Key string
	// Parent is its indexed column holding the id of the row's parent at
	// level Via.
	Parent string
	// Via is the level whose ids Parent holds: the level reached, or one
	// between it and the table's, whose table has a Parents column for the
	// level reached.
	Via Level
}

// Registry is the search tables and their columns: the only source of the
// identifiers a compiled query holds. A column is keyed by its field and its
// level, so one field may be held at several levels (an attribute that
// varies inside a series, held by each instance's row and by the series'
// row): a condition, an order or a facet reads the column of the level it
// is evaluated at, and the value of another level only through "has".
type Registry struct {
	tables map[Level]Table
	cols   map[colKey]Column
	// levels lists, for each field, the levels that hold it, from the top.
	levels  map[string][]Level
	aliases map[string]alias
}

// colKey is what a column is keyed by: its field as FieldString writes it,
// and its level.
type colKey struct {
	field string
	level Level
}

// identifier is the form of every table and column name the registry
// takes: never quoted, never from a query's text.
var identifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// NewRegistry checks the tables and columns and returns their registry.
// Every name must be a plain identifier (lower-case letters, digits and
// "_", at most 63 bytes, which Postgres keeps whole); every column's field
// must parse and appear once at its level (it may appear at other levels,
// a column at each, of one type); its level must have a table; a folded
// column or a folded index is text only; a trigram index needs a folded
// column; a UID column is text with an exact index and no folded column; a
// column that picks its rows of a shared values table names the table, a
// plain identifier for the column it picks by and a number from 1; a column
// naming its values table's key column (ValuesKey) has a values table; a
// caseless column is text with an exact index and no folded column. A table's link to a level above (Table.Through) needs its
// parent column for that level, a Via between the two levels and, when
// Via is not the level reached, a Via table with a parent column for it.
// Each alias must parse, name no registered field and appear
// once, name a registered target, and, when it is kept to a level, a target
// held at one level, other than the one it is kept to, which has a table.
func NewRegistry(tables []Table, cols []Column, aliases ...Alias) (*Registry, error) {
	r := &Registry{tables: map[Level]Table{}, cols: map[colKey]Column{}, levels: map[string][]Level{}, aliases: map[string]alias{}}
	for _, t := range tables {
		if t.Level.depth() < 0 {
			return nil, errors.New("query: a table's level is unknown")
		}
		if _, dup := r.tables[t.Level]; dup {
			return nil, errors.New("query: two tables at level " + string(t.Level))
		}
		if t.Row == "" {
			t.Row = t.Key
		}
		names := []string{t.Name, t.Key, t.Row}
		for lv, p := range t.Parents {
			if lv.depth() < 0 || lv.depth() >= t.Level.depth() {
				return nil, errors.New("query: table " + t.Name + " names a parent below or at its level")
			}
			names = append(names, p)
		}
		for lv, l := range t.Through {
			if _, ok := t.Parents[lv]; !ok {
				return nil, errors.New("query: table " + t.Name + " is linked to level " + string(lv) + " without a parent column for it")
			}
			if l.Via.depth() < lv.depth() || l.Via.depth() >= t.Level.depth() {
				return nil, errors.New("query: table " + t.Name + " is linked to level " + string(lv) + " through a level not between them")
			}
			names = append(names, l.Table, l.Key, l.Parent)
		}
		for _, n := range names {
			if !identifier.MatchString(n) {
				return nil, errors.New("query: " + strconv.Quote(n) + " is not a plain identifier")
			}
		}
		r.tables[t.Level] = t
	}
	for _, t := range r.tables {
		for lv, l := range t.Through {
			if l.Via == lv {
				continue
			}
			if _, ok := r.tables[l.Via].Parents[lv]; !ok {
				return nil, errors.New("query: table " + t.Name + " is linked to level " + string(lv) + " through level " + string(l.Via) + ", whose table has no parent column for it")
			}
		}
	}
	for _, c := range cols {
		f, err := ParseField(c.Field)
		if err != nil {
			return nil, err
		}
		key := FieldString(f)
		if _, dup := r.cols[colKey{key, c.Level}]; dup {
			return nil, errors.New("query: field " + key + " is registered twice at level " + string(c.Level))
		}
		if _, ok := r.tables[c.Level]; !ok {
			return nil, errors.New("query: field " + key + " is at a level with no table")
		}
		if c.Type < TypeText || c.Type > TypeTimestamp {
			return nil, errors.New("query: field " + key + " has no type")
		}
		if c.Type == TypeTimestamp && (c.Values != "" || c.EmptyAbsent) {
			return nil, errors.New("query: field " + key + " is a timestamp: one value in its level's table, NULL when absent")
		}
		if lv := r.levels[key]; len(lv) > 0 && r.cols[colKey{key, lv[0]}].Type != c.Type {
			// A value is parsed by its field's kind before its level is
			// known (a QIDO-RS key, a C-FIND key, a facet's value), so one
			// field has one type at every level.
			return nil, errors.New("query: field " + key + " is of another type at level " + string(c.Level) + " than at " + string(lv[0]))
		}
		names := []string{c.Exact}
		if c.Folded != "" {
			names = append(names, c.Folded)
		}
		if c.Trigram != "" {
			names = append(names, c.Trigram)
		}
		if c.Values != "" {
			names = append(names, c.Values)
		}
		if c.JoinKey != "" {
			if c.Values != "" {
				return nil, errors.New("query: field " + key + " is multi-valued and read through no join")
			}
			names = append(names, c.JoinKey)
		}
		for _, n := range names {
			if !identifier.MatchString(n) {
				return nil, errors.New("query: " + strconv.Quote(n) + " is not a plain identifier")
			}
		}
		if c.Type != TypeText && (c.Folded != "" || c.Index&(IndexFolded|IndexTrigram) != 0) {
			return nil, errors.New("query: field " + key + " is folded but holds no text")
		}
		if c.Index&(IndexFolded|IndexTrigram) != 0 && c.Folded == "" {
			return nil, errors.New("query: field " + key + " has a folded index but no folded column")
		}
		if c.Values != "" && c.Index&IndexTrigram != 0 {
			// A trigram structure is keyed by its table's row; the values
			// table's rows are not the level's.
			return nil, errors.New("query: field " + key + " is multi-valued and has no trigram index")
		}
		if c.Values == "" && isPersonName(f) {
			return nil, errors.New("query: field " + key + " is a person's name, matched by each component group; it needs a values table")
		}
		if c.UID && (c.Type != TypeText || c.Folded != "" || c.Index != IndexExact) {
			return nil, errors.New("query: field " + key + " is a UID: text with an exact index and no folded column")
		}
		if c.ValuesKey != "" && (c.Values == "" || !identifier.MatchString(c.ValuesKey)) {
			return nil, errors.New("query: field " + key + " names the key column of no values table, or one that is not a plain identifier")
		}
		if c.Caseless && (c.Type != TypeText || c.Folded != "" || c.Index != IndexExact) {
			return nil, errors.New("query: field " + key + " has no case: text with an exact index and no folded column")
		}
		if c.PickColumn != "" {
			if c.Values == "" || c.Pick < 1 {
				return nil, errors.New("query: field " + key + " picks its rows of a values table it does not name, or by a number below 1")
			}
			if !identifier.MatchString(c.PickColumn) {
				return nil, errors.New("query: " + strconv.Quote(c.PickColumn) + " is not a plain identifier")
			}
		}
		r.cols[colKey{key, c.Level}] = c
		r.levels[key] = insertLevel(r.levels[key], c.Level)
	}
	for _, a := range aliases {
		f, err := ParseField(a.Field)
		if err != nil {
			return nil, err
		}
		key := FieldString(f)
		if len(r.levels[key]) > 0 {
			return nil, errors.New("query: alias " + key + " is a registered field")
		}
		if _, dup := r.aliases[key]; dup {
			return nil, errors.New("query: alias " + key + " is given twice")
		}
		tf, err := ParseField(a.Target)
		if err != nil {
			return nil, err
		}
		held := r.levels[FieldString(tf)]
		if len(held) == 0 {
			return nil, errors.New("query: alias " + key + " names " + a.Target + ", which is not registered")
		}
		if a.At != "" {
			if len(held) != 1 {
				return nil, errors.New("query: alias " + key + " is kept to a level and names " + a.Target + ", held at several levels; a has reaches one")
			}
			if _, ok := r.tables[a.At]; !ok || a.At == held[0] {
				return nil, errors.New("query: alias " + key + " is kept to a level with no table or to its target's own")
			}
		}
		a.Target = FieldString(tf)
		r.aliases[key] = alias{Alias: a, target: tf}
	}
	return r, nil
}

// isPersonName reports whether a field names a public attribute whose VR
// is PN by the dictionary.
func isPersonName(f Field) bool {
	if f.Catalog != "" || len(f.Path) == 0 {
		return false
	}
	last := f.Path[len(f.Path)-1]
	return last.Creator == "" && (last.Tag>>16)%2 == 0 && tag.Tag(last.Tag).GetVR() == "PN"
}

// insertLevel returns levels with l added in its place from the top.
func insertLevel(levels []Level, l Level) []Level {
	out := append(levels, l)
	for i := len(out) - 1; i > 0 && out[i].depth() < out[i-1].depth(); i-- {
		out[i], out[i-1] = out[i-1], out[i]
	}
	return out
}

// Column returns the column of a field at the topmost level that holds it,
// and whether the registry has one at any level. It is for a caller that
// asks of the field alone (its type, whether it is searchable); one that
// evaluates it over the rows of a level asks ColumnAt, since a field held
// at a lower level as well means another column there.
func (r *Registry) Column(f Field) (Column, bool) {
	name := FieldString(f)
	lv := r.levels[name]
	if len(lv) == 0 {
		return Column{}, false
	}
	return r.cols[colKey{name, lv[0]}], true
}

// ColumnAt returns the column of a field at a level: the one a comparison,
// an order or a facet of the rows of that level reads. It reports false
// when the level holds no column of the field, which may be held at
// another (Levels).
func (r *Registry) ColumnAt(f Field, level Level) (Column, bool) {
	c, ok := r.cols[colKey{FieldString(f), level}]
	return c, ok
}

// ColumnNear returns the column a row of level reads of a field: its own
// level's column; else that of the nearest level above it that holds the
// field (the value of the row's parent, which describes the row); else that
// of the topmost level that holds it, below level, which a row reaches
// through "has". It reports false for a field the registry does not have.
// A field held at several levels means another column at each, so the
// topmost alone (Column) is never the one a row of a lower level reads.
func (r *Registry) ColumnNear(f Field, level Level) (Column, bool) {
	name := FieldString(f)
	lv := r.levels[name]
	if len(lv) == 0 {
		return Column{}, false
	}
	near := lv[0]
	for _, l := range lv {
		if l.depth() > level.depth() {
			break
		}
		near = l
	}
	return r.cols[colKey{name, near}], true
}

// Levels returns the levels that hold a column of a field, from the top;
// none for a field the registry does not have.
func (r *Registry) Levels(f Field) []Level {
	return append([]Level(nil), r.levels[FieldString(f)]...)
}

// heldAt writes the levels that hold a field for a message: "series", or
// "series and instance".
func heldAt(levels []Level) string {
	var b strings.Builder
	for i, l := range levels {
		switch {
		case i == 0:
		case i == len(levels)-1:
			b.WriteString(" and ")
		default:
			b.WriteString(", ")
		}
		b.WriteString(string(l))
	}
	return b.String()
}

// Alias returns the alias a field is, with its target as FieldString writes
// it, and whether the field is one.
func (r *Registry) Alias(f Field) (Alias, bool) {
	a, ok := r.aliases[FieldString(f)]
	return a.Alias, ok
}

// Table returns the table of a level, and whether the registry has one.
func (r *Registry) Table(l Level) (Table, bool) {
	t, ok := r.tables[l]
	return t, ok
}

// ParseField reads one field as a condition writes it: a catalog field's
// name or an attribute's path.
func ParseField(text string) (Field, error) {
	if len(text) > MaxLength {
		return Field{}, fail(MaxLength, "a field is longer than "+strconv.Itoa(MaxLength)+" bytes")
	}
	p := &parser{lex: lexer{src: text}}
	f, err := p.field()
	if err != nil {
		return Field{}, err
	}
	if p.tok.kind != tokEOF {
		return Field{}, fail(p.tok.pos, "expected the end of the field")
	}
	if err := checkField(f); err != nil {
		return Field{}, err
	}
	return f, nil
}
