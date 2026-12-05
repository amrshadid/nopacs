// SPDX-License-Identifier: Apache-2.0

package check

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader/attributes"

	"github.com/amrshadid/nopacs/internal/deid/engine"
)

// TestDroppedElementsAreRefused guards files whose stated lengths do not
// hold their elements: a name in an element nested past the reader's
// maximum depth, an element that runs past the end of its item (a defined
// length shorter than the element) and an item that runs past the end of
// its sequence are refused as unreadable, not judged with text the search
// would not find where it lies. Sequences of a depth the reader keeps pass.
func TestDroppedElementsAreRefused(t *testing.T) {
	head := readBytes(t, writeFile(t))
	n := needle(engine.NeedleText, "zzz-not-in-the-file")
	name := explicitLE(0x0040, 0x0007, "LO", "first ")
	for _, c := range []struct {
		depth int
		pass  bool
	}{{20, true}, {40, true}, {100, false}, {3000, false}} {
		inner := name
		for range c.depth {
			inner = undefinedSequence(inner)
		}
		b := append(append([]byte{}, head...), inner...)
		_, err := checkBytes(t, Options{}, b, int64(len(b)), n)
		if c.pass {
			if err != nil {
				t.Errorf("sequences nested %d deep: %v", c.depth, err)
			}
			continue
		}
		wantRefusal(t, err, CauseUnreadable)
	}
	// An item of defined length 4 bytes short of its element.
	item := binary.LittleEndian.AppendUint32([]byte{0xFE, 0xFF, 0x00, 0xE0}, uint32(len(name)-4)) //nolint:gosec // G115: a few bytes.
	item = append(item, name...)
	seq := binary.LittleEndian.AppendUint32([]byte{0x40, 0x00, 0x75, 0x02, 'S', 'Q', 0, 0}, uint32(len(item))) //nolint:gosec // G115: a few bytes.
	b := append(append(append([]byte{}, head...), seq...), item...)
	_, err := checkBytes(t, Options{}, b, int64(len(b)), n)
	wantRefusal(t, err, CauseUnreadable)
	// A whole item in a sequence of defined length 4 bytes short of it.
	whole := binary.LittleEndian.AppendUint32([]byte{0xFE, 0xFF, 0x00, 0xE0}, uint32(len(name))) //nolint:gosec // G115: a few bytes.
	whole = append(whole, name...)
	seq = binary.LittleEndian.AppendUint32([]byte{0x40, 0x00, 0x75, 0x02, 'S', 'Q', 0, 0}, uint32(len(whole)-4)) //nolint:gosec // G115: a few bytes.
	b = append(append(append([]byte{}, head...), seq...), whole...)
	_, err = checkBytes(t, Options{}, b, int64(len(b)), n)
	wantRefusal(t, err, CauseUnreadable)
}

// TestEveryCutOfAFileIsRefused guards the end of the file: a public file cut
// at every byte after the start of its data set, inside an element's header,
// its value, a sequence or an item, is refused as unreadable, never judged
// as the shorter file it looks like. A cut exactly between two elements of
// the top level leaves a well formed file, which nothing can tell from a
// whole one, and is not counted. The files are an RT plan, in implicit VR
// with sequences nested deep, and a CT image, in explicit VR.
func TestEveryCutOfAFileIsRefused(t *testing.T) {
	for _, name := range []string{"rtplan.dcm", "CT_small.dcm"} {
		t.Run(name, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join(receiveTestdata, name)) //nolint:gosec // G304: a corpus file of the repository.
			if err != nil {
				t.Fatal(err)
			}
			f, err := attributes.Read(filebase.NewFileReader(bytes.NewReader(b)), attributes.ReadOptions{})
			if err != nil || f.Truncated {
				t.Fatalf("the whole file: %v (truncated %v)", err, f.Truncated)
			}
			boundary := map[int64]bool{}
			for _, e := range f.DataElements {
				boundary[e.Position.End] = true
			}
			n := needle(engine.NeedleText, "zzz-not-in-the-file")
			cuts, whole := 0, 0
			for size := f.DataSetOffset + 1; size < int64(len(b)); size++ {
				_, err := checkBytes(t, Options{}, b[:size], size, n)
				var r *Refusal
				switch {
				case boundary[size]:
					whole++
				case !errors.As(err, &r) || r.Cause != CauseUnreadable:
					t.Fatalf("cut at %d of %d: %v, want a refusal as unreadable", size, len(b), err)
				default:
					cuts++
				}
			}
			t.Logf("%d cuts refused; %d at the end of a top-level element", cuts, whole)
		})
	}
}

// TestAnItemLongerThanItsSequenceIsRefused guards an item whose declared
// length runs past the end of its defined-length sequence: the reader cuts
// the item at the sequence's end and raises no flag, so the elements past
// it are read at the top level, under the top level's character set. A
// Cyrillic name there in ISO_IR 144, which the item's own Specific
// Character Set declares, would not be found, so the file is refused as
// unreadable. The same elements inside a whole item find the name.
func TestAnItemLongerThanItsSequenceIsRefused(t *testing.T) {
	head := readBytes(t, writeFile(t))
	cs := explicitLE(0x0008, 0x0005, "CS", "ISO_IR 144")
	ru := explicitLE(0x0040, 0x0007, "LO", string(mustEncode(t, "Иванов", "ISO_IR 144")))
	n := needle(engine.NeedleText, "Иванов")
	build := func(seqLen, itemLen int) []byte {
		item := binary.LittleEndian.AppendUint32([]byte{0xFE, 0xFF, 0x00, 0xE0}, uint32(itemLen))               //nolint:gosec // G115: a few bytes.
		seq := binary.LittleEndian.AppendUint32([]byte{0x40, 0x00, 0x75, 0x02, 'S', 'Q', 0, 0}, uint32(seqLen)) //nolint:gosec // G115: a few bytes.
		b := append(append([]byte{}, head...), seq...)
		return append(append(append(b, item...), cs...), ru...)
	}
	whole := build(8+len(cs)+len(ru), len(cs)+len(ru))
	if rep, _ := checkBytes(t, Options{}, whole, int64(len(whole)), n); len(rep.Findings) == 0 {
		t.Fatal("the whole item: no finding, want the name found")
	}
	long := build(8+len(cs), len(cs)+len(ru))
	_, err := checkBytes(t, Options{}, long, int64(len(long)), n)
	wantRefusal(t, err, CauseUnreadable)
}
