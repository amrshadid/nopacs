// SPDX-License-Identifier: Apache-2.0

package search_test

import (
	"slices"
	"strings"
	"testing"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
)

// TestAFuzzyNameMatchesARowsNames guards how a row's names are compared with
// a fuzzy name (PS3.4 C.2.2.2.1.1): without case or accents, either order,
// by beginnings, one of several names being enough, and alike whether a
// name is given whole or as its component groups, as the search tables and
// an instance's own metadata give it.
func TestAFuzzyNameMatchesARowsNames(t *testing.T) {
	for _, c := range []struct {
		key    string
		values []string
		want   bool
	}{
		{"smith^john", []string{"SMITH^Jöhn"}, true},
		{"john^smith", []string{"SMITH^Jöhn"}, true},
		{"jo^smi", []string{"SMITH^Jöhn"}, true},
		{"john smith", []string{"SMITH^Jöhn"}, true},
		{"smith^mary", []string{"SMITH^Jöhn"}, false},
		{"smith^john", nil, false},
		{"smith^john", []string{"Doe^Ann", "Smith^John"}, true},
		{"smith^anne", []string{"Smith^Ann=Smith^Anne"}, true},
		{"smith^anne", []string{"Smith^Ann", "Smith^Anne"}, true},
		// A web viewer wraps what a person types in wildcards.
		{"*john smi*", []string{"SMITH^Jöhn"}, true},
		{"*john*", []string{"SMITH^Jöhn"}, true},
		{"*mary smi*", []string{"SMITH^Jöhn"}, false},
	} {
		n, err := search.NewFuzzyName(0x00100010, c.key)
		if err != nil {
			t.Fatal(err)
		}
		if got := n.Match(c.values); got != c.want {
			t.Errorf("%q and %q: %v, want %v", c.key, c.values, got, c.want)
		}
	}
}

// prefixesOf returns the texts a fuzzy name's condition takes a name to
// begin with.
func prefixesOf(n query.Node) []string {
	switch n := n.(type) {
	case *query.Leaf:
		return []string{n.Values[0].Text}
	case *query.Or:
		var out []string
		for _, c := range n.Children {
			out = append(out, prefixesOf(c)...)
		}
		return out
	case *query.Has:
		return prefixesOf(n.Child)
	}
	return nil
}

// TestAFuzzyNameIsNotNarrowedPastALetterTheNextJoins guards the narrowing of
// a name whose last letter Unicode composes with the one after it: the
// library compares names decomposed and finds the longer name, which the
// folded text of the search tables holds composed (a Bengali or a Tamil
// vowel written in two parts, a Hangul syllable). Every letter that is so
// composed is tried, and a Latin name is narrowed by the whole of its
// beginning.
func TestAFuzzyNameIsNotNarrowedPastALetterTheNextJoins(t *testing.T) {
	type pair struct{ key, name string }
	pairs := []pair{{"\u0995\u09C7^a", "\u0995\u09CB^ab"}, {"\u0B95\u0BC6^a", "\u0B95\u0BCA^ab"}}
	for r := rune(0x80); r <= unicode.MaxRune; r++ {
		d := []rune(norm.NFD.String(string(r)))
		if len(d) < 2 || unicode.Is(unicode.Mn, d[len(d)-1]) || norm.NFC.String(string(r)) != string(r) {
			continue
		}
		pairs = append(pairs, pair{"k" + string(d[:len(d)-1]) + "^a", "k" + string(r) + "^ab"})
	}
	if len(pairs) < 11000 {
		t.Fatalf("%d letters tried, want the Hangul syllables among them", len(pairs))
	}
	failed := 0
	for i, p := range pairs {
		n, err := search.NewFuzzyName(0x00100010, p.key)
		if err != nil {
			t.Fatal(err)
		}
		if !n.Match([]string{p.name}) {
			if i < 2 {
				t.Errorf("the library does not match %+q with %+q: the pair proves nothing", p.key, p.name)
			}
			continue
		}
		cond, _, ok := n.Condition(query.LevelSeries)
		if !ok {
			continue
		}
		if folded := query.Fold(p.name); !slices.ContainsFunc(prefixesOf(cond), func(s string) bool { return strings.HasPrefix(folded, query.Fold(s)) }) {
			if failed++; failed <= 5 {
				t.Errorf("%+q matches %+q and is narrowed to names that begin with %+q", p.key, p.name, prefixesOf(cond))
			}
		}
	}
	if failed > 0 {
		t.Errorf("%d names are left out", failed)
	}
	n, err := search.NewFuzzyName(0x00100010, "Smith^Jo")
	if err != nil {
		t.Fatal(err)
	}
	cond, _, ok := n.Condition(query.LevelSeries)
	if got := prefixesOf(cond); !ok || !slices.Equal(got, []string{"smith", "jo"}) {
		t.Errorf("Smith^Jo is narrowed by %q, want smith and jo", got)
	}
}
