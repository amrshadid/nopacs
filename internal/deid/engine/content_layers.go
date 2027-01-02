// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"slices"
	"strconv"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// The content items of a structured report under a profile that stacks
// layers.
//
// A layer may only tighten what the layers below decide (profile.Stack), and
// an element is decided by each layer apart, the strictest decision standing
// (profile.Program.Decide). What Table E.3.4-1 decides of a content item is
// no rule of a profile, so stacking cannot see it: a receiver's clean of
// every Text Value, compared with rules alone, looks stricter than a tenant
// that says nothing of the element, though the tenant's table removes the
// item. So the table is read once for each layer, in the columns of that
// layer's own bases, with that layer's own rules standing over it as they do
// in the layer's profile alone; an item any layer removes goes, and the value
// of one that stays takes the strictest of the layers' decisions. A profile
// that stacks none is one layer.
//
// Beside its layers a stacked profile is read once more as one profile: the
// strictest of the rules' decisions over the table in the columns of every
// layer's bases. A layer's own rule can stand over its own table where, of
// the layers together, another's equal decision came first and left the item
// to the table; a stored stack once decided that way alone, and must not come
// to keep an item it removed.
//
// A layer above the lowest that keeps an item says nothing of it, as a keep
// above says nothing of any element (saysNothing).

// layeredDecider is a Decider that says what each layer of its profile
// decides alone, lowest first.
type layeredDecider interface {
	DecideLayers(loc profile.Location, f profile.Facts) []Decision
}

// contentLayers is Table E.3.4-1 for each layer of a profile.
type contentLayers struct {
	// tables are each layer's, nil for a layer not built on the basic
	// profile; of a profile that stacks layers, then the one of all their
	// bases.
	tables []*contentTable
	dec    layeredDecider
}

// newContentLayers returns the tables of an expanded profile's layers, nil
// when no layer is built on the basic profile.
func newContentLayers(e *v1.ExpandedProfile, dec layeredDecider) *contentLayers {
	cl := &contentLayers{dec: dec}
	some := false
	for _, bases := range profile.LayerBases(e) {
		t := newContentTable(bases)
		some = some || t != nil
		cl.tables = append(cl.tables, t)
	}
	if !some {
		return nil
	}
	if len(cl.tables) > 1 {
		cl.tables = append(cl.tables, newContentTable(e.GetBases()))
	}
	return cl
}

// decisions returns the decision for the element at loc of what each table is
// of: each layer's, and of a profile that stacks them the whole profile's,
// dec.
func (cl *contentLayers) decisions(loc profile.Location, f profile.Facts, dec Decision) []Decision {
	if len(cl.tables) == 1 {
		return []Decision{dec}
	}
	return append(cl.dec.DecideLayers(loc, f), dec)
}

// saysNothing reports whether dec is a keep of a layer above the lowest,
// which does not stand over a table: a layer may only tighten what is below
// it, and a keep tightens nothing.
func (cl *contentLayers) saysNothing(layer int, dec Decision) bool {
	return layer > 0 && layer < len(cl.tables)-1 && dec.Action.Kind == ActKeep
}

// decideItem decides a content item of the sequences seqs by each layer's
// table: gone is the decision that removes it, nil when it stays, and items
// then what each layer's table says of it. dummies, when not nil, says which
// layers give the item's Content Sequence a dummy. An item one layer removes
// goes whatever another's rule keeps, unless a layer's rule that names its
// value refuses the file for it, which lets through less than a removal.
func (r *run) decideItem(item *dataset.Dataset, seqs []uint32, sc scope, dummies []bool) (items []itemDecision, gone *itemDecision) {
	cl := r.en.content
	items = make([]itemDecision, len(cl.tables))
	removes := false
	for k, ct := range cl.tables {
		dummy := dummies != nil && dummies[k]
		if ct == nil || sc.valueType == "" && !dummy {
			continue
		}
		d, _ := ct.decide(sc.concept, sc.version, sc.valueType, dummy)
		if d.remove && r.siteDecides(item, seqs, sc, k) != 0 {
			// The layer's own rule decides the item's value, as it would any
			// element: the item is walked by the rules.
			d = itemDecision{}
		}
		items[k] = d
		removes = removes || d.remove
	}
	if !removes {
		return items, nil
	}
	refused := false
	for k := range items {
		refused = refused || !items[k].remove && len(items) > 1 && r.siteDecides(item, seqs, sc, k) == ActQuarantine
	}
	for k := range items {
		if !items[k].remove {
			continue
		}
		// One whose value is searched for after goes before another.
		if gone == nil || items[k].identifies && !gone.identifies {
			d := items[k]
			gone = &d
		}
		items[k] = itemDecision{}
	}
	if refused {
		return items, nil
	}
	return nil, gone
}

// meaningsOf returns which layers give the meaning of the item's concept a
// dummy (itemDecision.meaning), nil for none.
func meaningsOf(items []itemDecision) []bool {
	var out []bool
	for k, d := range items {
		if d.meaning {
			if out == nil {
				out = make([]bool, len(items))
			}
			out[k] = true
		}
	}
	return out
}

// contentDecision returns the decision for an element of a structured
// report's content that a table may decide: the value element of a content
// item, one beside it, a cell of a table, or the meaning of a kept
// container's concept. dec is the rules' decision for the element at loc.
// byTable says that a table made the one
// returned; dec comes back as it is for any other element. What the other
// layers' rules would have cut out is not lost with them (layerNeedles).
func (r *run) contentDecision(loc profile.Location, sc scope, dec Decision) (out Decision, byTable bool) {
	value, other := contentElement(loc, sc)
	if r.en.content == nil || !value && !other {
		return dec, false
	}
	for k, d := range r.en.content.decisions(loc, r.facts, dec) {
		a, reason := r.en.content.tableTakes(k, d, loc, sc)
		table := a != nil
		if table {
			d = tableDecision(*a, reason)
		}
		if k == 0 {
			out, byTable = d, table
			continue
		}
		out, byTable = stricterOf(out, byTable, d, table)
	}
	return out, byTable
}

// tableTakes returns what the table of layer k does, in place of d, the
// decision of that layer's rules, to the element at loc in a data set of the
// scope sc, and why; nil when d stands.
func (cl *contentLayers) tableTakes(k int, d Decision, loc profile.Location, sc scope) (*Action, string) {
	var a *Action
	var reason string
	over := tableDecides
	switch value, other := contentElement(loc, sc); {
	case value:
		a, reason = sc.items[k].value, sc.items[k].reason
	case !other:
	case sc.meanings != nil && loc.Tag == tagCodeMeaning:
		if sc.meanings[k] {
			a, reason = &Action{Kind: ActDummy}, "the meaning of the concept of a container kept as the frame of a report the basic profile gives a dummy, a text its template's author wrote (PS3.15 E.3.4)"
		}
	case sc.besides[loc.Tag] != nil:
		a, reason = sc.besides[loc.Tag][k].value, sc.besides[loc.Tag][k].reason
		over = tableOver
	default:
		a, reason = cl.tables[k].loose(loc.Tag)
		over = tableOver
	}
	if a == nil || !over(d, *a) && !cl.saysNothing(k, d) &&
		(!misreadVR(loc, d) || profile.AtLeastAsStrict(d.lang, tableDecision(*a, "").lang)) {
		return nil, ""
	}
	return a, reason
}

// contentElement reports whether the element at loc, in a data set of the
// scope sc, is the value of a content item the tables decide, or another
// element they do: the meaning of a container's concept one gives a dummy, a
// value the item does not declare, a cell of a table or a text in no content item
// (content_beside.go).
func contentElement(loc profile.Location, sc scope) (value, other bool) {
	if loc.Creator != "" {
		return false, false
	}
	return sc.items != nil && profile.IsContentValue(sc.valueType, loc.Tag),
		sc.meanings != nil && loc.Tag == tagCodeMeaning || sc.besides[loc.Tag] != nil || isLoose(loc)
}

// layerNeedles keeps as needles what the rules of the layers whose decision
// is not the one taken, made by the rule taken (-1 for none), would have
// kept of the element at loc, in a data set of the scope sc: the value of one that changes it, as where it
// stands alone, what its value pattern matched, and what a redact would have
// cut. The value goes by another layer's decision, and a text a person's rule
// chose as identifying is still searched for in what the file keeps, as one
// in a sequence that is removed is (redactNeedles). A rule the layer's own
// table stands over is not what the layer does to the element: Annex E remaps
// UID (0040,A124), and the table's Retain UIDs column keeps the item's, so a
// needle of that remap would hold the file for the UID it keeps. What the
// table changes the decision taken changes too, being as strict. nvr and src
// are the element's, as needle takes them.
func (r *run) layerNeedles(loc profile.Location, sc scope, taken int, nvr, value, path string, src textSource) error {
	if r.en.layers == nil {
		return nil
	}
	for k, d := range r.en.layers.DecideLayers(loc, r.facts) {
		if d.Rule < 0 || d.Rule == taken {
			continue
		}
		if r.en.content != nil {
			if a, _ := r.en.content.tableTakes(k, d, loc, sc); a != nil {
				continue
			}
		}
		if d.PatternOver {
			return &Failure{Cause: CauseTooManyMatches, Path: path, Rule: ruleLabel(d)}
		}
		if changesValue(d.Action, loc.VR, value) {
			r.needle(needleKindOf(loc.Tag, nvr, basisOf(d.Action)), nvr, loc.VR, value, path, src)
		}
		r.patternNeedles(d, d.Action, loc.VR, value, path)
		if err := r.redactNeedles(d.Action, loc.VR, value, path); err != nil {
			return err
		}
	}
	return nil
}

// tableDecision is the decision of a table's action.
func tableDecision(a Action, reason string) Decision {
	d := Decision{Rule: -1, Action: a, Reason: reason}
	switch a.Kind {
	case ActRemove:
		d.lang = &v1.ProfileAction{Kind: &v1.ProfileAction_Remove{Remove: &v1.RemoveAction{}}}
	case ActEmpty:
		d.lang = &v1.ProfileAction{Kind: &v1.ProfileAction_Empty{Empty: &v1.EmptyAction{}}}
	case ActKeep:
		d.lang = &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}
	case ActClean:
		d.lang = &v1.ProfileAction{Kind: &v1.ProfileAction_Clean{Clean: &v1.CleanAction{}}}
	case ActShift:
		d.lang = &v1.ProfileAction{Kind: &v1.ProfileAction_Shift{Shift: &v1.ShiftAction{}}}
	case ActUID:
		d.lang = &v1.ProfileAction{Kind: &v1.ProfileAction_Uid{Uid: &v1.UidAction{}}}
	case ActDummy:
		d.lang = &v1.ProfileAction{Kind: &v1.ProfileAction_Dummy{Dummy: &v1.DummyAction{}}}
	}
	return d
}

// stricterOf returns the stricter of a layer's decision a and b, that of a
// layer above it, and whether a table made it (aTable and bTable say so of
// each). Of two that cannot be compared a rule stands over a table, whichever
// layer it is of, as it does within one layer: a site's hash of a text is not
// known to let through more than the table's clean of it. Otherwise the lower
// layer's stands, as for any element (profile.Program.Decide). A clean and a
// redact are both made (cutBoth), so each layer's cuts are.
func stricterOf(a Decision, aTable bool, b Decision, bTable bool) (Decision, bool) {
	ruleOverTable := aTable && !bTable && b.Rule >= 0
	switch profile.CompareActions(b.lang, a.lang) {
	case profile.OrderStricter:
		return b, bTable
	case profile.OrderSame:
		if ruleOverTable {
			return b, bTable
		}
	case profile.OrderIncomparable:
		if cuts(a.Action) && cuts(b.Action) && (a.Action.Kind == ActClean || b.Action.Kind == ActClean) {
			if ruleOverTable {
				b.Action = cutBoth(b.Action, a.Action)
				return b, bTable
			}
			a.Action = cutBoth(a.Action, b.Action)
			return a, aTable
		}
		if ruleOverTable {
			return b, bTable
		}
	}
	return a, aTable
}

// cuts reports whether an action cuts texts out of a value and keeps the
// rest.
func cuts(a Action) bool { return a.Kind == ActClean || a.Kind == ActRedact }

// cutBoth is the clean that does what the clean or redact a and b do, one of
// them a clean: the terms of both's lists go, and a redact's matches are cut
// before the clean (actClean).
func cutBoth(a, b Action) Action {
	out := Action{Kind: ActClean, Lists: a.Lists | b.Lists, Redact: a.Redact}
	if out.Redact == nil {
		out.Redact = b.Redact
	}
	for _, x := range []Action{a, b} {
		if x.Kind == ActRedact && out.Redact == nil {
			out.Redact = &x
		}
	}
	return out
}

// dummiedReport says which layers give the Content Sequence c a dummy, read
// as the report with each item a dummy of itself; nil when a layer with no
// table gives it one, which leaves the sequence with no items.
func (r *run) dummiedReport(c *target) []bool {
	cl := r.en.content
	if len(cl.tables) == 1 {
		return []bool{true}
	}
	loc := profile.Location{Sequences: c.seqs, Tag: uint32(c.tag), VR: "SQ"}
	if c.sc.valueType != "" {
		loc.ContentItem, loc.ValueType = c.sc.concept, c.sc.valueType
	}
	out := make([]bool, len(cl.tables))
	for k, d := range cl.decisions(loc, r.facts, Decide(r.en.dec, loc, r.facts)) {
		out[k] = d.Action.Kind == ActDummy
		if out[k] && cl.tables[k] == nil {
			return nil
		}
	}
	return out
}

// goneReportNeedles is reportNeedles for a sequence that is removed or
// emptied whole. Of a profile that is one layer it finds none: the layer took
// the sequence out itself, and never walked its items.
func (r *run) goneReportNeedles(c *target) {
	loc := profile.Location{Sequences: c.seqs, Tag: uint32(c.tag), VR: "SQ"}
	if c.sc.valueType != "" {
		loc.ContentItem, loc.ValueType = c.sc.concept, c.sc.valueType
	}
	r.reportNeedles(c.seq, loc, c.path, len(c.seqs)+1)
}

// reportNeedles keeps as needles the values of the content items of seq, a
// sequence at loc and path that goes with all it holds, at any depth, that
// name or identify by the table of a layer (itemDecision.identifies): they
// are searched for as where that layer's table removes each item. A layer
// counts where it would have walked the sequence, and not for an item whose
// value its own rule decides (siteDecides).
func (r *run) reportNeedles(seq *sequence.Sequence, loc profile.Location, path string, depth int) {
	cl := r.en.content
	if cl == nil || !profile.IsContentItemSequence(loc.Tag) || depth > MaxDepth {
		return
	}
	var walks []int
	dummies := make([]bool, len(cl.tables))
	for k, d := range cl.decisions(loc, r.facts, Decide(r.en.dec, loc, r.facts)) {
		together := k > 0 && k == len(cl.tables)-1
		if cl.tables[k] == nil || together {
			continue
		}
		switch d.Action.Kind {
		case ActDummy:
			dummies[k] = true
			walks = append(walks, k)
		case ActKeep, ActClean:
			walks = append(walks, k)
		}
	}
	if len(walks) == 0 {
		return
	}
	seqs := slices.Concat(loc.Sequences, []uint32{loc.Tag})
	for i, it := range seq.Items() {
		item, ok := it.(*dataset.Dataset)
		if !ok {
			continue
		}
		at := path + "[" + strconv.Itoa(i) + "]"
		sc := scope{version: conceptVersionOf(item)}
		sc.concept, sc.valueType = contentItemOf(item)
		for _, k := range walks {
			d, _ := cl.tables[k].decide(sc.concept, sc.version, sc.valueType, dummies[k])
			if d.identifies && r.siteDecides(item, seqs, sc, k) == 0 {
				r.identifyingNeedles(item, at, d, sc.valueType)
				break
			}
		}
		r.besideNeedles(item, at, sc.valueType, dummies)
		r.nestedNeedles(item, seqs, sc, at, depth)
	}
}

// nestedNeedles is reportNeedles for the Content Sequence of an item that
// goes, of the sequences seqs, its scope sc, at path.
func (r *run) nestedNeedles(item *dataset.Dataset, seqs []uint32, sc scope, path string, depth int) {
	elem, ok := item.Get(tag.Tag(tagContentSequence))
	if !ok {
		return
	}
	inner, ok := r.sequenceOf(item, tag.Tag(tagContentSequence), elem, depth)
	if !ok {
		return
	}
	loc := profile.Location{Sequences: seqs, Tag: tagContentSequence, VR: "SQ"}
	if sc.valueType != "" {
		loc.ContentItem, loc.ValueType = sc.concept, sc.valueType
	}
	r.reportNeedles(inner, loc, path+"/"+formatTag(tagContentSequence), depth+1)
}
