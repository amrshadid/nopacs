// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
)

// TestABadReferenceCostsOnePassOverTheItems guards the work a report costs in
// which one identifier among many empty items names nothing (PS3.3 C.17.3.2.5),
// and its item goes: the memory taken grows with the items, not with their
// square, so a small file cannot hold a reception for seconds.
func TestABadReferenceCostsOnePassOverTheItems(t *testing.T) {
	_, option := contentBases()
	en := reportEngine(t, option)
	taken := func(n int) uint64 {
		items := make([]*dataset.Dataset, n)
		for i := range items {
			items[i] = dataset.NewDataset()
		}
		items[n/2] = reference(t, pointer(1, 999_999))
		ds := namedReport(t, nil, items...)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		apply(t, en, ds)
		runtime.ReadMemStats(&after)
		if seq, err := ds.GetSequence(tagOf(0x0040A730)); err != nil || seq.Length() != n-1 {
			t.Fatalf("the report does not hold the other items: %v", err)
		}
		return after.TotalAlloc - before.TotalAlloc
	}
	small, large := taken(3000), taken(12000)
	if large > 7*small {
		t.Errorf("four times the items took %d bytes where %d were taken, %.1f times as much", large, small, float64(large)/float64(small))
	}
}

// TestAReferenceWithoutATableTakesNoItemAlong guards a profile of a person's
// own rules alone, built on no basic profile, which decides no content item:
// an identifier that names an item stays as it is, one that never named one
// stays too, as the profile says nothing of it, and one whose target a rule
// took out with the sequence around it leaves its item, which says nothing
// without it, or is removed alone from an item with a value.
func TestAReferenceWithoutATableTakesNoItemAlong(t *testing.T) {
	en := newTestEngine(t, testKeys, Options{}, rule("inner", pathSel("ContentSequence[*]/ContentSequence"), aRemove))
	note := func(code string, own ...el) *dataset.Dataset {
		return localItem(t, code, "TEXT", append([]el{{0x0040A160, "UT", "a note"}}, own...)...)
	}
	ds := namedReport(t, nil, note("LOC1"), localItem(t, "LOC2", "CONTAINER", el{0x0040A730, "SQ", []*dataset.Dataset{note("LOC21")}}),
		reference(t, pointer(1, 1)), reference(t, pointer(1, 99)), reference(t, pointer(1, 2, 1)), note("LOC6", pointer(1, 2, 1)),
		note("LOC7", pointer(1, 6)))
	apply(t, en, ds)
	seq, err := ds.GetSequence(tagOf(0x0040A730))
	if err != nil || seq.Length() != 6 {
		t.Fatalf("the report holds %d items, want the item by reference to the removed item alone gone", seq.Length())
	}
	for i, want := range map[int][]int{2: {1, 1}, 3: {1, 99}, 4: nil, 5: {1, 5}} {
		got := item(t, ds, 0x0040A730, i).Ints(tagOf(tagReferencedContentItem))
		if len(got) != len(want) || len(want) == 2 && (got[0] != want[0] || got[1] != want[1]) {
			t.Errorf("item %d names %v, want %v", i, got, want)
		}
	}
}

// TestABadReferenceOutsideAContentItemGoesAlone guards an identifier that
// names nothing in an item that is neither a content item nor a cell of a
// table: the element goes and its item stays, as a sequence that must hold one
// (Referenced SOP Sequence, Type 1, PS3.3 Table C.18-3) is not left empty.
func TestABadReferenceOutsideAContentItemGoesAlone(t *testing.T) {
	_, option := contentBases()
	ds := namedReport(t, nil, localItem(t, "LOC1", "IMAGE", el{0x00081199, "SQ", []*dataset.Dataset{build(t, el{0x00081155, "UI", "1.2.3.9"}, pointer(1, 99))}}))
	rec := apply(t, reportEngine(t, option), ds)
	in := item(t, item(t, ds, 0x0040A730, 0), 0x00081199, 0)
	if in.Contains(tagOf(tagReferencedContentItem)) || !in.Contains(tagOf(0x00081155)) {
		t.Errorf("the identifier stays is %v, the reference beside it stays is %v; want the identifier alone gone",
			in.Contains(tagOf(tagReferencedContentItem)), in.Contains(tagOf(0x00081155)))
	}
	said := false
	for _, e := range rec.Entries {
		said = said || e.Path == "0040A730[0]/00081199[0]/0040DB73" && e.Changed && e.Action == "remove"
	}
	if !said {
		t.Error("the record does not say the identifier is removed")
	}
}

// TestItemsRemovedLeaveTheOthersInOnePass guards the items a sequence holds
// once very many are removed from it: the others, in their order. Ten seconds
// are some thousand times what one pass takes; looking each item up among those
// removed takes longer.
func TestItemsRemovedLeaveTheOthersInOnePass(t *testing.T) {
	const n = 600_000
	items := make([]sequence.Item, n)
	var removed []int
	for i := range items {
		items[i] = dataset.NewDataset()
		if i%2 == 1 {
			removed = append(removed, i)
		}
	}
	began := time.Now()
	kept := without(items, removed)
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("%v for %d items", took, n)
	}
	if len(kept) != n/2 {
		t.Fatalf("%d items are left, want %d", len(kept), n/2)
	}
	for i, it := range kept {
		if it != items[2*i] {
			t.Fatalf("item %d is not the one that stays", i)
		}
	}
}

// TestReferencesStopWithTheContext guards the last step over a report's items,
// its identifiers written anew: a reception that is canceled leaves it, on the
// identifiers, on the items to remove and on the sequences alike.
func TestReferencesStopWithTheContext(t *testing.T) {
	_, option := contentBases()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for name, r := range map[string]*run{
		"identifiers": {references: []*itemReference{{}}},
		"sequences":   {placed: []*placedSequence{{}}},
	} {
		r.en, r.ctx, r.record = reportEngine(t, option), ctx, &Record{}
		if err := r.planReferences(); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v, want the context's error", name, err)
		}
	}
	r := &run{en: reportEngine(t, option), ctx: ctx, record: &Record{}}
	// An item the table removes is never walked.
	seq := sequence.NewFromItems(contentItem(t, "121106", "Comment", "TEXT", el{0x0040A160, "UT", srComment}))
	if _, err := r.items(seq, nil, tagOf(0x0040A730), "", scope{}, nil, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("the items of a sequence: %v, want the context's error", err)
	}
}
