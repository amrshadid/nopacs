// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"strings"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
)

// Agreed is what a C-FIND's requestor proposed for its SOP class by
// Extended Negotiation and the receiver agreed to (PS3.4 C.5.1.1). The zero
// value is what a requestor that proposed nothing has: hierarchical queries,
// a date and a time matched each alone, and names as written.
type Agreed struct {
	// Relational allows keys of any level of the model, and needs no unique
	// key of the levels above the one asked (C.4.1.3.2.1).
	Relational bool
	// CombinedDateTime matches a range of Study Date and one of Study Time
	// as one period (C.2.2.2.5.4).
	CombinedDateTime bool
	// FuzzyNames matches a person's name without regard to accents, to the
	// order of family and given name, or to what follows the letters given
	// (C.2.2.2.1.1; the algorithm is the DICOM library's, package matching).
	FuzzyNames bool
}

// options returns the matching the library does for what was agreed.
func (a Agreed) options() matching.Options {
	return matching.Options{CombinedDateTime: a.CombinedDateTime, FuzzyNames: a.FuzzyNames}
}

// takeBelow removes from the identifier the keys of levels below the one
// asked, which a relational query may hold (PS3.4 C.4.1.3.2.2): they select
// the rows with something below that matches, and are answered empty, since
// a row may have many below it with a value each.
func (id *prepared) takeBelow(keys []tag.Tag) {
	if len(keys) == 0 {
		return
	}
	id.below = dataset.NewDataset()
	for _, t := range keys {
		if e, ok := id.ds.Get(t); ok {
			_ = id.below.Add(e)
		}
		id.ds.Remove(t)
		id.empty = append(id.empty, t)
	}
}

// held reports whether a row of the level asked holds the attribute t, so a
// key on it is matched on the row. An image's row holds its series' values;
// hierarchical matching sets those keys aside first (prepare), and a query
// with something agreed leaves them in, to be matched as agreed.
func (id prepared) held(t uint32) bool {
	if held(id.level, t) {
		return true
	}
	return id.agreed != (Agreed{}) && id.level == matching.LevelImage && t != tagNumberOfSeriesRelatedInst &&
		held(matching.LevelSeries, t)
}

// pairedTimes returns the dates and the times among keys that are matched
// together as one period (PS3.4 C.2.2.2.5.4), a pair only when the row holds
// both.
func pairedTimes(keys []matching.Key, skipped map[uint32]bool) (dates, times map[uint32]bool) {
	dates, times = map[uint32]bool{}, map[uint32]bool{}
	for _, k := range keys {
		with, ok := k.CombinedWith()
		if !ok || skipped[uint32(k.Tag())] || skipped[uint32(with)] {
			continue
		}
		if k.VR() == dataelem.TM {
			times[uint32(k.Tag())] = true
		} else {
			dates[uint32(k.Tag())] = true
		}
	}
	return dates, times
}

// exactPeriod returns the identifier as its rows are matched, each paired
// time (pairedTimes) checked and its bounds written to the microsecond they
// name. The search tables keep the fraction of a second a file wrote, as
// text of HHMMSS.F on every database, so a row is inside the period or not
// to the microsecond: one at the start, or at the end, is in it. The DICOM
// library reads a short fraction at the end of a period as everything that
// begins with it (".95" up to .959999), where a time matched alone, here and
// in a QIDO-RS search, ends at .950000. A bound without a fraction is left as
// it is: an end to the second is the whole of that second. A time that is
// none is the refusal A900, as it is alone: the library would match no row,
// which reads as an answer.
func exactPeriod(ds *dataset.Dataset, keys []matching.Key, times map[uint32]bool) (*dataset.Dataset, error) {
	if len(times) == 0 {
		return ds, nil
	}
	out := ds.CloneWithSequences()
	for _, k := range keys {
		ck, ok := cfindKey(k)
		if !ok || !times[ck.Tag] {
			continue
		}
		if _, err := fromCFind([]query.CFindKey{ck}); err != nil {
			return nil, err
		}
		lo, hi, _ := strings.Cut(ck.Value, "-")
		out.Remove(k.Tag())
		_ = out.Add(dataelem.NewDataElement(k.Tag(), dataelem.TM, microseconds(lo)+"-"+microseconds(hi)))
	}
	return out, nil
}

// microseconds returns a TM value with its fraction, when it has one,
// written to its six digits (PS3.5 6.2).
func microseconds(v string) string {
	v = strings.TrimSpace(v)
	whole, f, ok := strings.Cut(v, ".")
	if !ok {
		return v
	}
	return whole + "." + (f + strings.Repeat("0", query.MaxFraction))[:query.MaxFraction]
}

// spacesAsComponents lets a person's name written with spaces and no "^" be
// read both ways under fuzzy matching: as one component ("van der Berg") and
// as components in order ("john smith"). Each reading is a value of the key,
// and a name that matches either matches.
func spacesAsComponents(v string) string {
	if strings.ContainsAny(v, `^=\`) {
		return strings.ReplaceAll(v, " ", "?")
	}
	return strings.ReplaceAll(v, " ", "?") + `\` + strings.Join(strings.Fields(v), "^")
}

// fuzzyNamePart is the condition the search narrows a fuzzy name by: every
// name the library's matching may take begins, folded, with the letters of
// the key's first component, or of its second when the two are swapped.
// ok is false when no beginning is sure (a single component may be the given
// name, a wildcard may come first): each row is then matched alone.
func fuzzyNamePart(level query.Level, t uint32, values []matching.Value) (part, bool) {
	var leaves []query.Node
	seen := map[string]bool{}
	asked := false
	for _, v := range values {
		for _, group := range strings.Split(v.Text, "=") {
			if strings.Trim(group, "^ ") == "" {
				continue
			}
			asked = true
			c := strings.SplitN(group, "^", 3)
			if len(c) < 2 {
				return part{}, false
			}
			for _, name := range c[:2] {
				p := sureStart(name)
				if p == "" {
					return part{}, false
				}
				if !seen[p] {
					seen[p] = true
					leaves = append(leaves, &query.Leaf{Op: query.OpPrefix, Fold: true, Values: []query.Value{{Kind: query.KindText, Text: p}}})
				}
			}
		}
	}
	if !asked {
		return part{}, false
	}
	n := leaves[0]
	if len(leaves) > 1 {
		n = &query.Or{Children: leaves}
	}
	cond, field, ok := search.KeyCondition(level, t, n)
	return part{field: field, node: cond, hint: true}, ok
}

// sureStart returns what a name component matching c begins with: c up to
// its first wildcard. A last Hangul syllable is left out: the library
// compares names decomposed, where a syllable without its final consonant
// begins one that has it, and the search's folded text is composed.
func sureStart(c string) string {
	c = strings.TrimSpace(c)
	if i := strings.IndexAny(c, "*?"); i >= 0 {
		c = c[:i]
	}
	rs := []rune(query.Fold(c))
	if n := len(rs); n > 0 && (rs[n-1] >= 0xAC00 && rs[n-1] <= 0xD7A3 || rs[n-1] >= 0x1100 && rs[n-1] <= 0x11FF) {
		rs = rs[:n-1]
	}
	return string(rs)
}

// belowParts returns the conditions of a relational query's keys of levels
// below the one asked, all of one thing below: each series a study is
// matched on holds for every series key, and one of its images for every
// image key. unserved says a key is left unmatched: the search holds no
// field of it, or it is a time that only means something with its date.
func (id prepared) belowParts() (parts []part, unserved bool, err error) {
	if id.below == nil {
		return nil, false, nil
	}
	m, err := matching.Compile(id.below, id.agreed.options())
	if err != nil {
		return nil, false, &Refusal{Status: StatusIdentifierDoesNotMatch, Comment: "the identifier cannot be read"}
	}
	keys := m.Keys()
	if err := boundKeys(keys, nil); err != nil {
		return nil, false, err
	}
	_, times := pairedTimes(keys, nil)
	if _, err := exactPeriod(id.below, keys, times); err != nil {
		return nil, false, err
	}
	inSeries := map[uint32]bool{}
	for _, k := range keys {
		t := uint32(k.Tag())
		if _, ok := cfindKey(k); !ok {
			unserved = unserved || k.Kind() == matching.KeySequence
			continue
		}
		if times[t] {
			unserved = true
			continue
		}
		if _, ok := search.CFindField(t); ok {
			inSeries[t] = true
			continue
		}
		p, ok, err := instancePart(k)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			unserved = true
			continue
		}
		parts = append(parts, p)
	}
	ofSeries, err := conditionParts(query.LevelSeries, keys, func(t uint32) bool { return inSeries[t] })
	if err != nil {
		return nil, false, err
	}
	for _, p := range ofSeries {
		p.below = query.LevelSeries
		parts = append(parts, p)
	}
	return parts, unserved, nil
}

// instancePart returns the condition of an image's key as one of the images
// below a row; false for an attribute the search keeps of no image.
func instancePart(k matching.Key) (part, bool, error) {
	ck, ok := cfindKey(k)
	if !ok {
		return part{}, false, nil
	}
	f, err := query.ParseField(tag.Tag(ck.Tag).GetKeyword())
	if err != nil {
		return part{}, false, nil //nolint:nilerr // a key no search field is named by is left unmatched, not an error.
	}
	if ck.Tag == tagSOPInstanceUID {
		if f, err = query.ParseField(search.InstanceSOPField); err != nil {
			return part{}, false, err
		}
	}
	if _, ok := search.Registry().ColumnAt(f, query.LevelInstance); !ok {
		return part{}, false, nil
	}
	nodes, err := fromCFind([]query.CFindKey{ck})
	if err != nil || nodes[0] == nil {
		return part{}, false, err
	}
	l, ok := nodes[0].(*query.Leaf)
	if !ok {
		return part{}, false, nil
	}
	on := *l
	on.Field = f
	return part{field: query.FieldString(f), node: &on, below: query.LevelInstance}, true, nil
}

// answerEmpty adds to an answer the keys of levels below, with no value.
func (id prepared) answerEmpty(answer *dataset.Dataset) {
	for _, t := range id.empty {
		answer.Remove(t)
		_ = answer.Add(dataelem.NewDataElement(t, dataelem.VR(t.GetVR()), ""))
	}
}
