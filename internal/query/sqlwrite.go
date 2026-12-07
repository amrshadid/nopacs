// SPDX-License-Identifier: Apache-2.0

package query

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// writer writes a checked, served condition as SQL.
type writer struct {
	c    Compiler
	args *[]any
}

// bind adds a value and returns its placeholder.
func (w *writer) bind(v any) string {
	*w.args = append(*w.args, v)
	return w.c.Dialect.Placeholder(len(*w.args))
}

// node writes n over the rows of level under alias; depth counts the
// subqueries around it, so each has its own alias.
func (w *writer) node(n Node, level Level, alias string, depth int) (string, error) {
	if w.c.Restrict != nil {
		return w.sure(n, level, alias, depth, true)
	}
	switch n := n.(type) {
	case *Leaf:
		return w.leaf(n, level, alias)
	case *And:
		return w.join(n.Children, " AND ", level, alias, depth)
	case *Or:
		return w.join(n.Children, " OR ", level, alias, depth)
	case *Not:
		s, err := w.node(n.Child, level, alias, depth)
		if err != nil {
			return "", err
		}
		// A comparison with NULL is NULL, and NOT NULL is NULL: the
		// negation of a leaf false for an absent attribute must be true.
		return "NOT COALESCE(" + s + ", FALSE)", nil
	case *Has:
		return w.has(n, level, alias, depth)
	}
	return "", invalid("a node is missing")
}

// join writes children joined by op, in parentheses.
func (w *writer) join(children []Node, op string, level Level, alias string, depth int) (string, error) {
	parts := make([]string, len(children))
	for i, ch := range children {
		s, err := w.node(ch, level, alias, depth)
		if err != nil {
			return "", err
		}
		parts[i] = s
	}
	return "(" + strings.Join(parts, op) + ")", nil
}

// has writes "has" as the row's join column among the join column of the
// other level's rows for which the child holds. A correlated EXISTS would
// mean the same, but a database plans it as a read of every row of this
// level, each probing the other; the IN is answered from the child's index
// and then probes this level's.
//
// "every" is that IN, which says there is a row and finds the rows of this
// level, and a correlated NOT EXISTS of a row for which the child does not
// hold, which each row the IN found answers by probing the other level's
// join column. The negated child is served by no index, so the
// uncorrelated "NOT IN (rows for which the child does not hold)" would
// read the other level's whole table; the NOT EXISTS reads only the rows
// that belong with the rows found.
func (w *writer) has(h *Has, level Level, alias string, depth int) (string, error) {
	outer, innerCol, err := w.c.join(level, h.Level)
	if err != nil {
		return "", err
	}
	t, _ := w.c.Registry.Table(h.Level)
	inner := "t" + strconv.Itoa(depth+1)
	first := len(*w.args)
	child, err := w.node(h.Child, h.Level, inner, depth+1)
	if err != nil {
		return "", err
	}
	in := w.someOf(level, h.Level, alias, inner, child)
	if !h.Every {
		return in, nil
	}
	// The child is written once and its text used again (again): writing
	// it a second time would double the work of each level of "every"
	// inside another.
	w.again(first)
	out := "(" + in + " AND NOT EXISTS (SELECT 1 FROM " + t.Name + " " + inner + " WHERE " + inner + "." + innerCol + " = " +
		alias + "." + outer + " AND NOT COALESCE(" + child + ", FALSE)))"
	return out, w.checkSize(len(out))
}

// someOf writes the IN of a "has" from level to level to: the row's join
// column under alias among the join column of the rows at level to, under
// inner, for which where holds, through the level's link where it has one
// (through).
func (w *writer) someOf(level, to Level, alias, inner, where string) string {
	outer, innerCol, _ := w.c.join(level, to)
	t, _ := w.c.Registry.Table(to)
	if up, ok := w.through(level, to, alias, inner, "SELECT "+inner+"."+t.Key+" FROM "+t.Name+" "+inner+" WHERE "+where); ok {
		return up
	}
	return alias + "." + outer + " IN (SELECT " + inner + "." + innerCol + " FROM " + t.Name + " " + inner + " WHERE " + where + ")"
}

// again readies the values of a child written from the first value on for
// its text to be used a second time: a database that numbers its
// placeholders ($n) reads the same ones, and one that does not ("?") is
// given the child's values again, in the order its text holds them.
func (w *writer) again(first int) {
	if w.c.Dialect.Placeholder(1) == w.c.Dialect.Placeholder(2) {
		*w.args = append(*w.args, slices.Clone((*w.args)[first:])...)
	}
}

// through writes the IN of a "has" up from level to the level above it
// through the link the level's table names for it (Table.Through), on a
// database that keeps an outer join's order (Dialect.OuterJoinsFixed), and
// reports whether it did: the row's key among the keys the link's
// index finds for the parents in ids, the subquery of the ids at level to
// whose rows match (through the Via level's table first when the link
// holds the ids of a level between). The database then reads the rows of
// this level by their key, never every row to compare a parent column it
// cannot reach by an index. No restriction (Compiler.Restrict) is added at
// the Via level: the row's own parent there is the one its Parents column
// names, which the other writing reads with none either.
func (w *writer) through(level, to Level, alias, inner, ids string) (string, bool) {
	if !w.c.Dialect.OuterJoinsFixed() {
		return "", false
	}
	t, _ := w.c.Registry.Table(level)
	linked, ok := w.linked(level, to, inner, ids)
	if !ok {
		return "", false
	}
	return alias + "." + t.Key + " IN (" + linked + ")", true
}

// linked writes the subquery of the keys of the rows at level whose
// ancestor at level to is among ids, read through the level's link to it
// (Table.Through), and reports whether the level has one. The ids at the
// link's Via level, when it is not the level reached, are read through
// the Via level's own link to it where that level has one (an instance's
// series by the catalog's index of a study's series), else through its
// table's Parents column.
func (w *writer) linked(level, to Level, inner, ids string) (string, bool) {
	t, _ := w.c.Registry.Table(level)
	l, ok := t.Through[to]
	if !ok {
		return "", false
	}
	if l.Via != to {
		m := inner + "m"
		if via, ok := w.linked(l.Via, to, m, ids); ok {
			ids = via
		} else {
			v, _ := w.c.Registry.Table(l.Via)
			ids = "SELECT " + m + "." + v.Key + " FROM " + v.Name + " " + m + " WHERE " + m + "." + v.Parents[to] + " IN (" + ids + ")"
		}
	}
	k := inner + "l"
	return "SELECT " + k + "." + l.Key + " FROM " + l.Table + " " + k + " WHERE " + k + "." + l.Parent + " IN (" + ids + ")", true
}

// checkSize refuses a query that has grown past the bounds of the SQL or of
// its values, as soon as it has: "every" inside "every" repeats its child,
// so a short condition would otherwise write megabytes of SQL.
func (w *writer) checkSize(sqlBytes int) error {
	if sqlBytes > MaxSQLBytes || len(*w.args) > MaxParams {
		return invalid("the query is too complex: it would make more than " + strconv.Itoa(MaxSQLBytes) + " bytes of SQL or " +
			strconv.Itoa(MaxParams) + " values; simplify it, or ask the nesting of every less")
	}
	return nil
}

// leaf writes one comparison. On a multi-valued attribute it holds when
// one of the values in the column's values table does: the row's key among
// the keys of the values that match, as routing holds a leaf true when one
// value of the attribute matches.
func (w *writer) leaf(l *Leaf, level Level, alias string) (string, error) {
	col, err := w.c.column(l, level)
	if err != nil {
		return "", err
	}
	t, _ := w.c.Registry.Table(level)
	if col.Values == "" {
		return w.compare(l, col, alias, alias+"."+t.Row)
	}
	v := alias + "v"
	if l.Op == OpAbsent {
		// The values table holds a row for each value that is not empty,
		// so a row has none where its key is not among the table's keys.
		return alias + "." + t.Key + " NOT IN (SELECT " + v + "." + t.Key + " FROM " + col.Values + " " + v + " WHERE " + col.PickWhere(v) + v + "." + t.Key + " IS NOT NULL)", nil
	}
	s, err := w.compare(l, col, v, "")
	if err != nil {
		return "", err
	}
	// A values table shared by several attributes holds this one's rows
	// under its number, which leads its indexes (Column.PickColumn).
	if pick := col.PickWhere(v); pick != "" {
		s = pick + "(" + s + ")"
	}
	return alias + "." + t.Key + " IN (SELECT " + v + "." + t.Key + " FROM " + col.Values + " " + v + " WHERE " + s + ")", nil
}

// compare writes one comparison on col of the table under alias; row is
// the row column a trigram structure is keyed by, qualified.
func (w *writer) compare(l *Leaf, col Column, alias, row string) (string, error) {
	name := col.Exact
	if l.Fold {
		name = col.Folded
	}
	q := alias + "." + name
	textMatch := func(op Op, text string, folded bool, trigram string) string {
		n := col.Exact
		if folded {
			n = col.Folded
		}
		return w.c.Dialect.TextMatch(TextMatch{Op: op, Column: alias + "." + n, Name: n, Folded: folded, Text: text,
			Row: row, Trigram: trigram}, w.bind)
	}
	match := func(op Op, text string, folded bool) string { return textMatch(op, text, folded, col.Trigram) }
	// A column indexed only in its folded form is present where its folded
	// form is: the folded value of a value that is not empty is not empty.
	presence := q
	if col.Index&IndexExact == 0 && col.Folded != "" {
		presence = alias + "." + col.Folded
	}
	switch l.Op {
	case OpPresent:
		if col.EmptyAbsent {
			// NULL <> '' is not true: a NULL is absent too.
			return presence + " <> ''", nil
		}
		return presence + " IS NOT NULL", nil
	case OpAbsent:
		if col.EmptyAbsent {
			// NULL too, should a row hold one: absent either way.
			return "(" + presence + " IS NULL OR " + presence + " = '')", nil
		}
		return presence + " IS NULL", nil
	case OpEqual:
		return q + " = " + w.bind(w.value(l, l.Values[0])), nil
	case OpIn:
		ph := make([]string, len(l.Values))
		for i, v := range l.Values {
			ph[i] = w.bind(w.value(l, v))
		}
		return q + " IN (" + strings.Join(ph, ", ") + ")", nil
	case OpLess, OpLessEqual, OpGreater, OpGreaterEqual:
		return ranged(col, q, q+" "+l.Op.String()+" "+w.bind(w.value(l, l.Values[0]))), nil
	case OpBetween:
		return ranged(col, q, q+" BETWEEN "+w.bind(w.value(l, l.Values[0]))+" AND "+w.bind(w.value(l, l.Values[1]))), nil
	case OpPrefix:
		return match(OpPrefix, w.text(l, l.Values[0].Text), l.Fold), nil
	case OpLike:
		p := w.text(l, l.Values[0].Text)
		if lit, ok := likePrefix(p); ok {
			if lit == p {
				return q + " = " + w.bind(lit), nil
			}
			return match(OpPrefix, lit, l.Fold), nil
		}
		if likeServed(l, col, w.c.Dialect) == likeStart {
			// The btree's range of the literal the pattern starts with finds
			// the rows, and the pattern, written with no trigram structure,
			// keeps those that match it.
			return "(" + match(OpPrefix, literalStart(p), l.Fold) + " AND " + textMatch(OpLike, p, l.Fold, "") + ")", nil
		}
		if l.Fold {
			return match(OpLike, p, true), nil
		}
		// No trigram index is kept over the exact text: the folded one
		// finds the rows, and the exact pattern keeps those that match it.
		// In the folded pattern each "?" is a "*": folding may change how
		// many characters a value has ("ß" folds to "ss", a decomposed
		// "ü" loses its combining mark), and a row the exact pattern keeps
		// must not be lost by the one that finds it.
		return "(" + match(OpLike, foldedFinder(p), true) + " AND " + match(OpLike, p, false) + ")", nil
	case OpContains:
		return match(OpContains, Fold(l.Values[0].Text), true), nil
	case OpWords:
		words := strings.Fields(Fold(l.Values[0].Text))
		parts := make([]string, len(words))
		for i, word := range words {
			parts[i] = match(OpContains, word, true)
		}
		return "(" + strings.Join(parts, " AND ") + ")", nil
	}
	return "", &NotServedError{Field: FieldString(l.Field), Need: "no index serves " + l.Op.String()}
}

// text returns a text value as the column holds it: folded when the leaf
// folds.
func (w *writer) text(l *Leaf, s string) string {
	if l.Fold {
		return Fold(s)
	}
	return s
}

// value returns the parameter of one value: text (folded when the leaf
// folds), a number, or a date, time or date-time in the column's form.
func (w *writer) value(l *Leaf, v Value) any {
	switch v.Kind {
	case KindText:
		return w.text(l, v.Text)
	case KindNumber:
		return v.Number
	case KindRelative:
		return RelativeDate(v, w.c.Now)
	}
	return v.Text
}

// EscapeLike returns s with the characters special to SQL's LIKE ("%",
// "_") and the escape character itself ("\") escaped by "\", for a pattern
// written with ESCAPE '\': a literal never becomes a wildcard, so "_" in a
// series description is an underscore.
func EscapeLike(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '%' || r == '_' || r == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// GlobToLike returns a pattern of "*" and "?" (PS3.4 C.2.2.2.4) as a LIKE
// pattern for ESCAPE '\': "*" as "%", "?" as "_", every other character
// literal (EscapeLike).
func GlobToLike(p string) string {
	var b strings.Builder
	for _, r := range p {
		switch r {
		case '*':
			b.WriteByte('%')
		case '?':
			b.WriteByte('_')
		default:
			b.WriteString(EscapeLike(string(r)))
		}
	}
	return b.String()
}

// spacesAroundStar finds a run of spaces and the "*" they touch.
var spacesAroundStar = regexp.MustCompile(`\s*\*\s*`)

// foldedFinder returns the pattern, over folded text, that finds every row
// the exact pattern p can keep. Fold trims the spaces at both ends of a
// value, so a folded column does not hold the space an exact value begins or
// ends with, and a space written beside a wildcard in p ("* T1*") would
// need it: each space beside a wildcard is left out, which finds more rows,
// never fewer, and the exact pattern then keeps those that match it, as
// routing's evaluator does. Each "?" is a "*": folding may change how many
// characters a value has.
func foldedFinder(p string) string {
	return spacesAroundStar.ReplaceAllString(strings.ReplaceAll(Fold(p), "?", "*"), "*")
}

// ranged returns the comparison cmp of a range on the column q, which, on
// a column that keeps an absent value as empty text (Column.EmptyAbsent),
// also requires a value: empty text compares less than every bound, and an
// attribute with no value matches no range (PS3.4 C.2.2.2.5). A column that
// keeps it as NULL needs nothing: NULL satisfies no comparison.
func ranged(col Column, q, cmp string) string {
	if col.EmptyAbsent {
		return "(" + cmp + " AND " + q + " <> '')"
	}
	return cmp
}
