// SPDX-License-Identifier: Apache-2.0

package query

import (
	"slices"
	"strconv"
)

// alias is an Alias as the registry keeps it: with its target parsed.
type alias struct {
	Alias
	target Field
}

// Resolve returns n as the registry's own fields name it, for a search over
// the rows of level: what a condition a person wrote is checked with, before
// it is printed, logged, bound to a page token or compiled. Each alias is
// replaced by its target; an alias kept to a level (Alias.At) becomes, at
// that level, "has" the target's level of the leaf on its target, and is
// refused at any other level, naming it. A comparison of a UID column is
// exact, its folded form being itself; a value it compares must be a UID
// (PS3.5 9.1), and one that is not is refused, naming the field and the
// value's place, so a value pasted with a space is not silently no row. A
// folded comparison of a caseless column (Column.Caseless) is exact, of its
// values folded. The
// tree is checked first (Check) and never changed: the answer is a new tree.
// A field the registry does not hold is left as it is, for Compile to
// refuse.
//
// Print, Fields and a cursor's binding of the answer are the same whichever
// name a condition used, so a page token made with "StudyDate" serves the
// same search written with "study.date". Resolve of its own answer gives the
// same tree.
func (r *Registry) Resolve(n Node, level Level) (Node, error) {
	return r.resolveTree(n, level, true)
}

// resolveTree resolves n at level; with values, it also refuses a value of
// a UID column that is not a UID. Compile resolves without it: a condition
// a Query/Retrieve identifier or a QIDO-RS search built (FromCFind,
// FromQIDO) keeps its own rules for the values it takes, and a UID that is
// not one there matches no row, as it always has.
func (r *Registry) resolveTree(n Node, level Level, values bool) (Node, error) {
	if n == nil {
		return nil, nil
	}
	if err := Check(n); err != nil {
		return nil, err
	}
	return resolver{r: r, values: values}.node(n, level)
}

// resolver resolves the nodes of one tree.
type resolver struct {
	r      *Registry
	values bool
}

// node resolves n, compared at level.
func (rv resolver) node(n Node, level Level) (Node, error) {
	switch n := n.(type) {
	case *And:
		cs, err := rv.all(n.Children, level)
		if err != nil {
			return nil, err
		}
		return &And{Children: cs}, nil
	case *Or:
		cs, err := rv.all(n.Children, level)
		if err != nil {
			return nil, err
		}
		return &Or{Children: cs}, nil
	case *Not:
		c, err := rv.node(n.Child, level)
		if err != nil {
			return nil, err
		}
		return &Not{Child: c}, nil
	case *Has:
		c, err := rv.node(n.Child, n.Level)
		if err != nil {
			return nil, err
		}
		return &Has{Every: n.Every, Level: n.Level, Child: c}, nil
	case *Leaf:
		return rv.leaf(n, level)
	}
	return nil, invalid("a node is missing")
}

// all resolves each of cs.
func (rv resolver) all(cs []Node, level Level) ([]Node, error) {
	out := make([]Node, len(cs))
	for i, c := range cs {
		var err error
		if out[i], err = rv.node(c, level); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// leaf resolves one leaf compared at level.
func (rv resolver) leaf(n *Leaf, level Level) (Node, error) {
	l := *n
	written := FieldString(l.Field)
	var up Level
	if a, ok := rv.r.aliases[written]; ok {
		if a.At != "" {
			// An alias kept to a level names a target held at one level
			// (NewRegistry).
			target := rv.r.levels[a.Target][0]
			if level != a.At {
				return nil, &fieldError{field: written, why: "it is compared only at level " + string(a.At) + ", where it means has " +
					string(target) + " (" + a.Target + " ...); at level " + string(level) + " compare " + a.Target}
			}
			up = target
		}
		l.Field = a.target
	}
	// The column is the one of the level the leaf is compared at; a field
	// not held there, which Compile refuses, is checked by the column of the
	// topmost level that holds it, so its values are refused the same way
	// wherever it is written.
	at := level
	if up != "" {
		at = up
	}
	col, ok := rv.r.ColumnAt(l.Field, at)
	if !ok {
		col, ok = rv.r.Column(l.Field)
	}
	if ok && col.UID && l.Op != OpContains && l.Op != OpWords && l.Op != OpMatches {
		// A UID has no case or accent: its folded form is itself, so "="
		// and "nocase" compare it exactly, on the exact index.
		l.Fold = false
		for i, v := range l.Values {
			if !rv.values || v.Kind != KindText {
				continue
			}
			if why := uidProblem(v.Text, l.Op); why != "" {
				place := "the value"
				if len(l.Values) > 1 {
					place = "value " + strconv.Itoa(i+1)
				}
				return nil, &fieldError{field: written, why: place + " is not a UID: " + why}
			}
		}
	}
	if ok && col.Caseless && l.Fold && l.Op != OpContains && l.Op != OpWords && l.Op != OpMatches {
		// A name of a lower-case alphabet is its own folded form: "=" and
		// "nocase" compare the folded values exactly, on the exact index, and
		// find what a folded column would. The values are copied, as the
		// tree given is never changed.
		l.Fold = false
		l.Values = slices.Clone(l.Values)
		for i, v := range l.Values {
			if v.Kind == KindText {
				l.Values[i].Text = Fold(v.Text)
			}
		}
	}
	if up != "" {
		return &Has{Level: up, Child: &l}, nil
	}
	return &l, nil
}
