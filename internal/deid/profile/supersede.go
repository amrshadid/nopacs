// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// Supersede returns the problems that refuse running newer over files older
// de-identified, and none when newer lets through no more than older
// anywhere: the comparison of two layers (Stack), but that the two are
// versions of one profile, not two profiles in force together, so a text
// list that gained terms, or a clean or redact that gained lists, is the
// stricter of the two. In a stack a list of one name with other terms is
// refused whatever they are, since the rules of the layer below name it; here
// the older version's rules are done, and only what the newer cuts counts. A
// list that lost a term lets that term through and is refused
// (CodeLoosensLowerLayer), and so is a list gone from the newer version,
// unless one of its lists, whatever its name, holds every term: the check
// after looks in each file for the newer version's terms alone, so a term in
// none of them would stay in a file unseen.
func Supersede(older, newer Layer) Problems {
	raised, _ := proto.Clone(older.Expanded).(*v1.ExpandedProfile)
	for i, l := range raised.GetTextLists() {
		j := slices.IndexFunc(newer.Expanded.GetTextLists(), func(n *v1.TextList) bool { return n.GetName() == l.GetName() })
		if j < 0 {
			if !slices.ContainsFunc(newer.Expanded.GetTextLists(), func(n *v1.TextList) bool { return holdsTerms(n, l) }) {
				return Problems{{Code: CodeLoosensLowerLayer, Field: "textLists", Message: newer.Kind.String() + " layer " + clipText(newer.Name) +
					" has no list with every term of the list " + l.GetName() + " below: a layer may only tighten what is below it"}}
			}
			continue
		}
		grown := newer.Expanded.GetTextLists()[j]
		if !holdsTerms(grown, l) {
			return Problems{{Code: CodeLoosensLowerLayer, Field: "textLists", Message: newer.Kind.String() + " layer " + clipText(newer.Name) +
				" has a list " + l.GetName() + " without a term the list of that name below has: a layer may only tighten what is below it"}}
		}
		raised.TextLists[i], _ = proto.Clone(grown).(*v1.TextList)
	}
	e, problems := Stack(Layer{Kind: older.Kind, Name: older.Name, Expanded: raised})
	if len(problems) > 0 {
		return problems
	}
	e.gainsLists = true
	_, problems = e.Add(newer)
	return problems
}

// holdsTerms reports whether list holds every term of other, as terms are
// compared (FoldText).
func holdsTerms(list, other *v1.TextList) bool {
	has := make(map[string]bool, len(list.GetTerms()))
	for _, t := range list.GetTerms() {
		has[strings.TrimSpace(FoldText(t))] = true
	}
	return !slices.ContainsFunc(other.GetTerms(), func(t string) bool { return !has[strings.TrimSpace(FoldText(t))] })
}

// ActionSupersedes reports whether newer, put in place of older by the next
// version of a profile, lets through no more: the same action or a stricter
// one, a clean or redact that names more lists among them (Supersede).
func ActionSupersedes(newer, older *v1.ProfileAction) bool {
	o := (&Effective{gainsLists: true}).compareActions(newer, older)
	return o == OrderSame || o == OrderStricter
}

// compareActions is CompareActions, but that for two versions of one profile
// (Supersede) a clean or redact that differs from the one below only by
// naming more lists is stricter.
func (e *Effective) compareActions(upper, lower *v1.ProfileAction) Order {
	if o := CompareActions(upper, lower); o != OrderIncomparable || !e.gainsLists {
		return o
	}
	raised, _ := proto.Clone(lower).(*v1.ProfileAction)
	var had, has []string
	switch {
	case upper.GetClean() != nil && raised.GetClean() != nil:
		had, has = lower.GetClean().GetLists(), upper.GetClean().GetLists()
		raised.GetClean().Lists = has
	case upper.GetRedact() != nil && raised.GetRedact() != nil:
		had, has = lower.GetRedact().GetLists(), upper.GetRedact().GetLists()
		raised.GetRedact().Lists = has
	default:
		return OrderIncomparable
	}
	if slices.ContainsFunc(had, func(n string) bool { return !slices.Contains(has, n) }) || !proto.Equal(upper, raised) {
		return OrderIncomparable
	}
	return OrderStricter
}
