// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// TestGoneItemsMoveThePathsAfterThem guards how a path of the file as archived
// is read in the file a run left: each index less the items removed before it
// from that very sequence, at every level; and which paths were in a removed
// item, never one whose number only begins alike.
func TestGoneItemsMoveThePathsAfterThem(t *testing.T) {
	gone := goneOf([]string{"0040A730[10]", "0040A730[1]", "0040A730[3]/0040A730[0]", "0040A730[1]"})
	for path, want := range map[string]string{
		"00100010": "00100010", "0040A730[0]/0040A160": "0040A730[0]/0040A160", "0040A730[3]": "0040A730[2]",
		"0040A730[3]/0040A730[2]/0040A160": "0040A730[2]/0040A730[1]/0040A160", "0040A730[12]/0040A730[2]/0040A160": "0040A730[10]/0040A730[2]/0040A160",
	} {
		if got := gone.compacted(path); got != want {
			t.Errorf("%s is read at %s, want %s", path, got, want)
		}
	}
	for path, want := range map[string]bool{"0040A730[1]/0040A160": true, "0040A730[10]/0040A730[4]/0040A160": true, "0040A730[1]": false,
		"0040A730[11]/0040A160": false, "0040A730[3]/0040A160": false} {
		if got := gone.around(path); got != want {
			t.Errorf("%s is in a removed item: %v, want %v", path, got, want)
		}
	}
}

// TestChangesToManyItemsCostOnePass guards the work of a re-run over a report
// of very many items, half of them removed and the rest changed: each change
// finds its element without a copy of the items, and without reading the list
// of those removed. Ten seconds are some hundred times what it takes, and a
// tenth of what one pass for each change would.
func TestChangesToManyItemsCostOnePass(t *testing.T) {
	const n = 100_000
	items := make([]*dataset.Dataset, n)
	var removed []string
	for i := range items {
		items[i] = built(t, element{0x0040A160, "UT", strconv.Itoa(i)})
		if i%2 == 0 {
			removed = append(removed, "0040A730["+strconv.Itoa(i)+"]")
		}
	}
	ds := built(t, element{0x0040A730, "SQ", items})
	began := time.Now()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	gone := goneOf(removed)
	for i := 1; i < n; i += 2 {
		path := "0040A730[" + strconv.Itoa(i) + "]/0040A160"
		if _, _, ok := locate(ds, path); !ok || gone.around(path) || gone.compacted(path) != "0040A730["+strconv.Itoa(i/2)+"]/0040A160" {
			t.Fatalf("%s is read at %s", path, gone.compacted(path))
		}
	}
	if err := gone.removeFrom(ds); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("the changes took %v", took)
	}
	if b := after.TotalAlloc - before.TotalAlloc; b > 200<<20 {
		t.Errorf("the changes took %d bytes of memory", b)
	}
	seq, err := ds.GetSequence(tag.New(0x0040, 0xA730))
	if err != nil || seq.Length() != n/2 {
		t.Fatalf("the sequence holds %d items, %v", seq.Length(), err)
	}
	if last, _ := ds.GetSequenceDataset(tag.New(0x0040, 0xA730), n/2-1); dsUID(last, tag.New(0x0040, 0xA160)) != strconv.Itoa(n-1) {
		t.Error("the items left are not those that stay, in their order")
	}
}
