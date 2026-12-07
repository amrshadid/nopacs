// SPDX-License-Identifier: Apache-2.0

package query

import (
	"strconv"
	"strings"
)

// A search for a caller held to Compiler.Restrict. Each row a "has" or
// "every" reaches is seen or hidden, and a hidden row's values are unknown
// to the caller: they must not decide what the search answers, and the row
// must not be taken for absent either. Taking it for absent (the
// restriction added inside the subquery alone) turns around under "not":
// "not has study (study.label == "stu-1")" would then answer the series
// of a hidden study labeled stu-1, a row the search without the
// restriction does not answer, and tell the caller its study is one it may
// not see. Taking it for present (no restriction inside) lets a hidden
// row's values decide: "has study (study.date >= 2020-01-01)" would answer
// a series by the date of a study archived as received.
//
// So a condition is three-valued here, as SQL's own logic is: for a row it
// is surely true, surely false, or unknown, and the search answers the
// rows for which it is surely true.
//   - A leaf, on a row that is seen, is true or false as it compares.
//   - "and", "or" and "not" combine the two sure values as Kleene's logic
//     does: "not" exchanges them, an "and" is surely true when each child
//     is and surely false when one is, an "or" the other way round.
//   - "has" is surely true when a seen row surely holds the child, surely
//     false when no row is hidden and no seen row may hold it, unknown
//     otherwise.
//   - "every" is surely true when a seen row surely holds the child, no row
//     is hidden and no seen row may fail it; surely false when a seen row
//     surely fails it, or when there is no row at all.
//
// A hidden row thus only ever makes a condition unknown, and an unknown
// row is not answered: the answer is the rows the unrestricted search
// answers for which the condition holds whatever the hidden rows hold,
// never a row it does not answer and never one chosen by a hidden value.
// Where the caller may not learn whether a seen row holds hidden rows at
// all (Compiler.Concealed), one is presumed: "has" is never surely false
// and "every" never surely true there.
//
// Each node is written once, for the one sure value its place needs (the
// negations pushed down to the leaves), so the SQL is no larger than the
// unrestricted search's but for the restriction itself.

// sure writes the condition that n is surely true (holds) or surely false
// (!holds) for a row at level under alias, for a caller held to
// Compiler.Restrict. A leaf compared with an absent value is NULL, which
// every place a sure condition is read (a WHERE, an "and", an "or", a
// COALESCE) takes for not true: the negated leaf is written with COALESCE,
// as the unrestricted search writes "not".
func (w *writer) sure(n Node, level Level, alias string, depth int, holds bool) (string, error) {
	switch n := n.(type) {
	case *Leaf:
		s, err := w.leaf(n, level, alias)
		if err != nil || holds {
			return s, err
		}
		return "NOT COALESCE(" + s + ", FALSE)", nil
	case *And:
		return w.sureJoin(n.Children, true, holds, level, alias, depth)
	case *Or:
		return w.sureJoin(n.Children, false, holds, level, alias, depth)
	case *Not:
		return w.sure(n.Child, level, alias, depth, !holds)
	case *Has:
		return w.sureHas(n, level, alias, depth, holds)
	}
	return "", invalid("a node is missing")
}

// sureJoin writes the children of an "and" (and true) or an "or" (and
// false) for the sure value holds: each child for the same value, joined by
// AND where every child must have it (an "and" surely true, an "or" surely
// false) and by OR where one is enough.
func (w *writer) sureJoin(children []Node, and, holds bool, level Level, alias string, depth int) (string, error) {
	op := " OR "
	if and == holds {
		op = " AND "
	}
	parts := make([]string, len(children))
	for i, ch := range children {
		s, err := w.sure(ch, level, alias, depth, holds)
		if err != nil {
			return "", err
		}
		parts[i] = s
	}
	return "(" + strings.Join(parts, op) + ")", nil
}

// sureHas writes a "has" or "every" surely true (holds) or surely false.
// A surely true "has", and the row a surely true "every" needs, are an IN
// of the seen rows, which the child's index answers as the unrestricted
// search's IN is. The others are correlated: a NOT EXISTS of a related row
// that is hidden or may go the other way, or an EXISTS of a seen row that
// surely fails, probing the other level's join column from each row the
// rest of the search found, as the unrestricted "every" does. A negation
// is never what serves a search (Compile), so those rows are found first.
func (w *writer) sureHas(h *Has, level Level, alias string, depth int, holds bool) (string, error) {
	outer, innerCol, err := w.c.join(level, h.Level)
	if err != nil {
		return "", err
	}
	if holds == h.Every && w.c.Concealed != nil && w.c.Concealed(level, h.Level) {
		// A hidden row is presumed: "has" is never surely false, "every"
		// never surely true. The child is not written, so binds nothing;
		// its fields were checked with the whole condition (served).
		return "1 = 0", nil
	}
	t, _ := w.c.Registry.Table(h.Level)
	inner := "t" + strconv.Itoa(depth+1)
	first := len(*w.args)
	child, err := w.sure(h.Child, h.Level, inner, depth+1, holds)
	if err != nil {
		return "", err
	}
	related := "SELECT 1 FROM " + t.Name + " " + inner + " WHERE " + inner + "." + innerCol + " = " + alias + "." + outer
	// none is no related row hidden, nor seen where the child may go the
	// other way than holds says.
	other := "NOT COALESCE(" + child + ", FALSE)"
	if seen := w.c.Restrict(h.Level, inner); seen != "" {
		other = "(NOT (" + seen + ") OR " + other + ")"
	}
	none := "NOT EXISTS (" + related + " AND " + other + ")"
	var out string
	switch {
	case !h.Every && !holds:
		out = none
	case !h.Every:
		out = w.someOf(level, h.Level, alias, inner, w.c.restricted(child, h.Level, inner))
	case holds:
		in := w.someOf(level, h.Level, alias, inner, w.c.restricted(child, h.Level, inner))
		w.again(first)
		out = "(" + in + " AND " + none + ")"
	default:
		// The child surely false is a negation no index serves, so the
		// seen row that fails it is probed from each row found, never
		// gathered from the other level's whole table by an IN.
		out = "EXISTS (" + related + " AND " + w.c.restricted(child, h.Level, inner) + ")"
		if w.c.Concealed == nil || !w.c.Concealed(level, h.Level) {
			out = "(" + out + " OR NOT EXISTS (" + related + "))"
		}
	}
	return out, w.checkSize(len(out))
}
