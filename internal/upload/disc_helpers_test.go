// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/testkit/disc"
)

// discFile is one file of a test disc: its File ID under the disc's root and
// the corpus file whose bytes it holds.
type discFile struct{ id, corpus string }

// makeDisc lays the files out under root and writes the DICOMDIR that indexes
// them, so a disc is read here as one nopacs makes. It returns the DICOMDIR's
// bytes.
func makeDisc(t *testing.T, root string, files []discFile) []byte {
	t.Helper()
	fs := make([]disc.File, len(files))
	for i, f := range files {
		fs[i] = disc.File{ID: f.id, Source: filepath.Join(corpus, f.corpus)}
	}
	return disc.Make(t, root, fs)
}

// discOf makes the usual test disc: two patients, three studies, four files,
// each File ID five components deep and without an extension as dcmmkdir
// writes them.
func discOf(t *testing.T) (root string, files []discFile) {
	t.Helper()
	root = t.TempDir()
	files = []discFile{
		{"DICOM/P0000001/S0000001/R0000001/I0000001", "ct2n-6293.dcm"},
		{"DICOM/P0000001/S0000001/R0000001/I0000002", "ct2n-6924.dcm"},
		{"DICOM/P0000002/S0000001/R0000001/I0000001", "MR_small.dcm"},
		{"DICOM/P0000003/S0000001/R0000001/I0000001", "liver_1frame.dcm"},
	}
	makeDisc(t, root, files)
	return root, files
}

// patientValues are the values a record of the index holds that belong to the
// patient: Patient's Name, Patient ID, Study Description and Series
// Description of the corpus files named.
func patientValues(t *testing.T, names ...string) []string {
	t.Helper()
	var out []string
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(corpus, n))
		if err != nil {
			t.Fatal(err)
		}
		df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(b)), filereader.ReadOptions{
			SkipBulkData: true, Logger: slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, tg := range []tag.Tag{tag.New(0x0010, 0x0010), tag.New(0x0010, 0x0020), tag.New(0x0008, 0x1030), tag.New(0x0008, 0x103E)} {
			if v, err := df.GetDataset().GetTextValue(tg); err == nil && len(strings.TrimSpace(v)) >= 4 {
				out = append(out, strings.TrimSpace(v))
			}
		}
	}
	return out
}
