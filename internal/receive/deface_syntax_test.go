// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// rleLossless is RLE Lossless (PS3.5 A.4.2), a lossless syntax go-dicom
// both decodes and codes.
const rleLossless = "1.2.840.10008.1.2.5"

// rleHeadFiles writes the synthetic head series of spec in RLE Lossless and
// returns the files' bytes.
func rleHeadFiles(t *testing.T, spec testkit.HeadSpec) [][]byte {
	t.Helper()
	return headFilesIn(t, spec, rleLossless)
}

// headFilesIn writes the synthetic head series of spec in the transfer
// syntax ts, RLE Lossless or a little endian native one, the extra data sets after
// it, and returns the files' bytes.
func headFilesIn(t *testing.T, spec testkit.HeadSpec, ts string, extra ...*dataset.Dataset) [][]byte {
	t.Helper()
	series, err := testkit.HeadSeries(spec)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	var out [][]byte
	for k, ds := range append(series, extra...) {
		if ts == rleLossless {
			if err := ds.CompressRLELosslessInPlace(); err != nil {
				t.Fatal(err)
			}
		}
		path := filepath.Join(dir, "slice.dcm")
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		err = writeDataset(f, ds, ts, nil, true)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			t.Fatalf("slice %d: %v", k, err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
	return out
}

// TestDefaceKeepsALosslessSeriesInItsSyntax guards the syntax of a defaced
// copy: a head series received in RLE Lossless is archived defaced in RLE
// Lossless, not decoded, so the archive does not grow; and its pixels,
// decoded, are those of the same series received uncompressed and defaced,
// so coding the copy again lost nothing. A lossy syntax is not coded again
// (PS3.3 C.7.6.1.1.5); that is the engine's own test. Without the coding
// again the copies are written native and the syntax read back is Explicit
// VR Little Endian.
func TestDefaceKeepsALosslessSeriesInItsSyntax(t *testing.T) {
	spec := testkit.DefaultHead()
	native := newEnv(t, envOptions{deface: tenant.DefaceOn})
	native.sendAll(headFiles(t, spec))
	native.settle(1)
	rle := newEnv(t, envOptions{deface: tenant.DefaceOn})
	rle.sendAll(rleHeadFiles(t, spec))
	rle.settle(1)
	for _, e := range []*env{native, rle} {
		got, err := e.store.SeriesDefacing(e.ctx, spec.SeriesUID)
		if err != nil || got == nil || !got.Defaced {
			t.Fatalf("the series' defacing: %+v, %v", got, err)
		}
	}
	want, got := native.archivedFiles(), rle.archivedFiles()
	if len(got) != spec.Slices || len(want) != spec.Slices {
		t.Fatalf("%d and %d files archived, want %d each", len(want), len(got), spec.Slices)
	}
	changed := 0
	for sop, a := range got {
		if ts := a.ds.TransferSyntaxUID(); ts != rleLossless {
			t.Fatalf("a defaced slice is archived in %s, not in RLE Lossless", ts)
		}
		w, ok := want[sop]
		if !ok {
			t.Fatalf("slice %s is archived from RLE only", sop)
		}
		px, ok := a.c.DecodedPixels(1 << 30)
		if !ok {
			t.Fatalf("slice %s does not decode", sop)
		}
		if !bytes.Equal(px, w.c.PixelValue()) {
			t.Fatalf("slice %s defaced from RLE differs from the one defaced uncompressed", sop)
		}
		if !bytes.Equal(a.c.PixelValue(), w.c.PixelValue()) {
			changed++
		}
	}
	if changed == 0 {
		t.Fatal("no slice's stored pixels differ from native ones; the series was not read as RLE")
	}
	pydicomReadsTheDefacedCopy(t, got, want)
}

// defacePythonEnv names the Python, with pydicom and NumPy, that reads the
// defaced copies back (listed in docs/develop/testing.md). Set, even to
// nothing, it means the check was asked for, and a missing interpreter
// fails it.
const defacePythonEnv = "NOPACS_CHECK_DEFACE_PYTHON"

// pydicomReadsTheDefacedCopy hands every copy defaced from RLE Lossless to
// pydicom (scripts/check/deface-syntax-pydicom.py), which reads its syntax
// from the file's meta information and decodes its pixels with its own RLE
// decoder: they must be RLE Lossless and the pixels of the same series
// defaced uncompressed. It runs when defacePythonEnv is set.
func pydicomReadsTheDefacedCopy(t *testing.T, got, want map[string]archivedFile) {
	t.Helper()
	python, asked := os.LookupEnv(defacePythonEnv)
	if !asked {
		testkit.PartLeftOut(t, defacePythonEnv+" is not set; pydicom does not read the defaced copies")
		return
	}
	if python == "" {
		t.Fatal(defacePythonEnv + " is empty; name an interpreter that has pydicom and NumPy")
	}
	dir := t.TempDir()
	type entry struct {
		File   string `json:"file"`
		Syntax string `json:"syntax"`
		Pixels string `json:"pixels"`
	}
	var entries []entry
	n := 0
	for sop, a := range got {
		n++
		file := filepath.Join(dir, fmt.Sprintf("defaced-%03d.dcm", n))
		pixels := filepath.Join(dir, fmt.Sprintf("defaced-%03d.raw", n))
		if err := os.WriteFile(file, a.raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pixels, want[sop].c.PixelValue(), 0o600); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, entry{File: file, Syntax: rleLossless, Pixels: pixels})
	}
	b, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	list := filepath.Join(dir, "copies.json")
	if err := os.WriteFile(list, b, 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join("..", "..", "scripts", "check", "deface-syntax-pydicom.py")
	out, err := exec.Command(python, "-I", script, "check", list).CombinedOutput() // #nosec G204 G702 -- the operator's interpreter and the test's own files.
	t.Logf("%s", out)
	if err != nil {
		t.Fatalf("pydicom does not read the defaced copies as wanted: %v", err)
	}
	if !strings.Contains(string(out), fmt.Sprintf("%d files, 0 differ", len(entries))) {
		t.Fatal("pydicom did not report that no copy differs")
	}
}
