// SPDX-License-Identifier: Apache-2.0

package header

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
)

// TestEveryCutOfAFileIsRefused guards the end of the file: a public file cut
// at every byte after the start of its data set, inside an element's header,
// its value, a sequence or an item, is refused as not DICOM, with the
// library's fixed phrase for a truncated file (or the one for a data set cut
// before its first element), never with the text of an error. A cut
// exactly between two elements of the top level leaves a well formed file,
// which nothing can tell from a whole one, and is not counted. The files
// are an RT plan, in implicit VR with sequences nested deep, and a CT image.
func TestEveryCutOfAFileIsRefused(t *testing.T) {
	for _, name := range []string{"rtplan.dcm", "CT_small.dcm"} {
		t.Run(name, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("..", "testdata", name)) //nolint:gosec // G304: a corpus file of the repository.
			if err != nil {
				t.Fatal(err)
			}
			f, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(b)), filereader.ReadOptions{Logger: discard})
			if err != nil || f.Truncated {
				t.Fatalf("the whole file: %v (truncated %v)", err, f.Truncated)
			}
			boundary := map[int64]bool{}
			for _, e := range f.DataElements {
				boundary[e.Position.End] = true
			}
			phrases := map[string]bool{
				filereader.ReadErrorTruncated.String():          true,
				"its data set does not end where the file ends": true,
				"its data set is empty":                         true,
			}
			cuts := 0
			for size := f.DataSetOffset + 1; size < int64(len(b)); size++ {
				_, err := Read(bytes.NewReader(b[:size]), size)
				var nd *NotDICOMError
				switch {
				case boundary[size]:
				case !errors.As(err, &nd) || !phrases[nd.Why]:
					t.Fatalf("cut at %d of %d: %v, want a NotDICOMError with a fixed phrase", size, len(b), err)
				default:
					cuts++
				}
			}
			t.Logf("%d cuts refused", cuts)
		})
	}
}

// TestWhatTheLibraryDoesNotFlagIsRefused guards the comparison of the data
// set's end with the file's, which catches what the library's Truncated flag
// does not say: a stray sequence or item delimitation item at the top level,
// and a closed nest of sequences past the library's maximum depth, whose
// inner elements it drops without a flag. The header of CT_small.dcm, with
// each appended, is refused with the fixed phrase for a data set that does
// not end where the file does.
func TestWhatTheLibraryDoesNotFlagIsRefused(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "testdata", "CT_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(data)), filereader.ReadOptions{Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	head := data[:f.DataElements[len(f.DataElements)-1].Position.Offset]
	// A closed nest: each level a sequence of undefined length with one item
	// of undefined length, closed by its delimitation items (PS3.5 7.5).
	nest := func(depth int) []byte {
		b := []byte{0x40, 0x00, 0x07, 0x00, 'L', 'O', 2, 0, 'a', ' '}
		for range depth {
			w := []byte{0x40, 0x00, 0x75, 0x02, 'S', 'Q', 0, 0, 0xFF, 0xFF, 0xFF, 0xFF, 0xFE, 0xFF, 0x00, 0xE0, 0xFF, 0xFF, 0xFF, 0xFF}
			w = append(w, b...)
			w = append(w, 0xFE, 0xFF, 0x0D, 0xE0, 0, 0, 0, 0, 0xFE, 0xFF, 0xDD, 0xE0, 0, 0, 0, 0)
			b = w
		}
		return b
	}
	for name, tail := range map[string][]byte{
		"a stray sequence delimitation item": {0xFE, 0xFF, 0xDD, 0xE0, 0, 0, 0, 0},
		"a stray item delimitation item":     {0xFE, 0xFF, 0x0D, 0xE0, 0, 0, 0, 0},
		"a closed nest 100 deep":             nest(100),
		"a closed nest 3000 deep":            nest(3000),
	} {
		b := append(append([]byte{}, head...), tail...)
		var nd *NotDICOMError
		if _, err := Read(bytes.NewReader(b), int64(len(b))); !errors.As(err, &nd) {
			t.Errorf("%s: %v, want a NotDICOMError", name, err)
		}
	}
}

// TestElementsPastTheNestingMaximumAreRefused guards that elements nested
// past the library's maximum depth, which it cannot read, leave a file
// refused rather than held as the shorter one it reads as.
func TestElementsPastTheNestingMaximumAreRefused(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "testdata", "MR_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(data)), filereader.ReadOptions{Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	deep := []byte{0x40, 0x00, 0x75, 0x02, 'S', 'Q', 0, 0, 0xFF, 0xFF, 0xFF, 0xFF}
	for range 3000 {
		deep = append(deep, 0xFE, 0xFF, 0x00, 0xE0, 0xFF, 0xFF, 0xFF, 0xFF)
	}
	// The data set before the pixel data, kept whole, then the deep items.
	b := append(append([]byte{}, data[:f.DataElements[len(f.DataElements)-1].Position.Offset]...), deep...)
	var nd *NotDICOMError
	if _, err := Read(bytes.NewReader(b), int64(len(b))); !errors.As(err, &nd) {
		t.Errorf("sequences nested 3000 deep: %v, want a NotDICOMError", err)
	}
}
