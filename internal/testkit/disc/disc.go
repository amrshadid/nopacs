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

	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"

	"github.com/amrshadid/nopacs/internal/mediaset"
)

// File is one file of a disc: its File ID under the disc's root, slash
// separated, and the path of the DICOM file whose bytes it holds.
type File struct {
	ID, Source string
}

// Make writes the files under root and the DICOMDIR that indexes them, and
// returns the DICOMDIR's bytes. Each File ID must be one PS3.10 8.5 allows.
func Make(t testing.TB, root string, files []File) []byte {
	t.Helper()
	x := mediaset.NewIndex("TESTDISC", "")
	for _, f := range files {
		b, err := os.ReadFile(f.Source) // #nosec G304 -- a corpus file the test names.
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, filepath.FromSlash(f.ID))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil { // #nosec G703 -- under the test's temporary directory.
			t.Fatal(err)
		}
		df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(b)), filereader.ReadOptions{
			SkipBulkData: true, Logger: slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := x.Add(strings.Split(f.ID, "/"), df.GetDataset()); err != nil {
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
