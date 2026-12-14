// SPDX-License-Identifier: Apache-2.0

// Package disc lays out a file-set on a folder for tests: the DICOM files
// under their File IDs and the DICOMDIR that indexes them, written by the same
// index writer the media download uses.
package disc

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/mediaset"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// File is one file of a disc: its File ID under the disc's root, slash
// separated, the path of the DICOM file whose bytes it holds, and values to
// write into it (and so into its directory records) in place of the source's.
type File struct {
	ID, Source string
	Set        []Value
}

// Value is one attribute a test writes, as text, whatever its VR allows: a
// hostile file's Study Date may hold a name.
type Value struct {
	Tag  tag.Tag
	VR   dataelem.VR
	Text string
}

// Make writes the files under root and the DICOMDIR that indexes them, and
// returns the DICOMDIR's bytes. Each File ID must be one PS3.10 8.5 allows.
func Make(t testing.TB, root string, files []File) []byte {
	t.Helper()
	x := mediaset.NewIndex("TESTDISC", "")
	for _, f := range files {
		path := filepath.Join(root, filepath.FromSlash(f.ID))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		ds := Write(t, path, f.Source, f.Set...)
		if err := x.Add(strings.Split(f.ID, "/"), ds); err != nil {
			t.Fatal(err)
		}
	}
	idx, err := x.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "DICOMDIR"), idx, 0o600); err != nil { // #nosec G703 -- under the test's temporary directory.
		t.Fatal(err)
	}
	return idx
}

// Write writes the DICOM file source at path, with the values set in place
// of its own (the bytes as they are when there are none), and returns its
// data set as read.
func Write(t testing.TB, path, source string, set ...Value) *dataset.Dataset {
	t.Helper()
	b, err := os.ReadFile(source) // #nosec G304 -- a corpus file the test names.
	if err != nil {
		t.Fatal(err)
	}
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(b)), filereader.ReadOptions{
		SkipBulkData: len(set) == 0, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	ds := df.GetDataset()
	if len(set) == 0 {
		if err := os.WriteFile(path, b, 0o600); err != nil { // #nosec G703 -- under the test's temporary directory.
			t.Fatal(err)
		}
		return ds
	}
	for _, v := range set {
		if err := ds.SetTextValue(v.Tag, v.VR, v.Text); err != nil {
			t.Fatal(err)
		}
	}
	if err := testkit.WriteDataset(path, ds); err != nil {
		t.Fatal(err)
	}
	return ds
}
