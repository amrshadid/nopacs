// SPDX-License-Identifier: Apache-2.0

package packaging_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/fileset"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/dicomdir"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/packaging"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/receive/storedheader"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// fileHeaders is a HeaderSource over one instance's file held in memory.
type fileHeaders struct{ file []byte }

// memFile is a storage holding one object.
type memFile struct{ b []byte }

func (m memFile) Read(_ context.Context, _ string, offset, length int64) (io.ReadCloser, error) {
	end := int64(len(m.b))
	if length >= 0 && offset+length < end {
		end = offset + length
	}
	return io.NopCloser(bytes.NewReader(m.b[offset:end])), nil
}

func (m memFile) Stat(context.Context, string) (blob.Info, error) {
	return blob.Info{Size: int64(len(m.b))}, nil
}

func (f fileHeaders) Header(ctx context.Context, obj checkedread.Object, size, bound int64) ([]byte, error) {
	return storedheader.Dataset(ctx, memFile{f.file}, obj.Key, size, bound)
}

// TestComputedDICOMDIRIndexesAnInstanceWhoseHeaderIsPastItsLine guards the
// DICOMDIR of a file-set package: an instance whose data set was too long for
// its series' metadata line (sidecar.MaxDataset), as an enhanced multi-frame
// image's is, is indexed from its file's header, within
// receiver.header-limit, so the set is not refused for it (PS3.10 8, PS3.3
// F.5); a header past that limit is still refused with the reason, never a
// DICOMDIR that leaves the instance out.
func TestComputedDICOMDIRIndexesAnInstanceWhoseHeaderIsPastItsLine(t *testing.T) {
	ctx := context.Background()
	long := testkit.LongHeader(t, corpus(t, "MR_small.dcm"), 6000)
	path := label.Path{Patient: "pat-1", Study: "stu-1", Series: "ser-1"}
	key, err := layout.InstanceKey(path, "2.25.3")
	if err != nil {
		t.Fatal(err)
	}
	in := sidecar.Instance{SOPInstanceUID: "2.25.3", Key: key, Size: int64(len(long)), SHA256: tenant.SHA256{1}.String(), TransferSyntax: explicitLE,
		DatasetOmitted: true, Reception: "rc-1", HeldAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	members := []tenant.PackageMember{{SOPInstanceUID: "2.25.3", Path: "DICOM/P0000001/S0000001/R0000001/I0000001", SHA256: tenant.SHA256{1}}}
	db := &oneInstanceCatalog{fakeDB{instances: map[string]tenant.SeriesInstance{"2.25.3": {SOPInstanceUID: "2.25.3", Key: key, Size: in.Size}}}}
	media := tenant.Package{ID: "pkg1", Layout: tenant.PackageMedia}
	limit := int64(8 << 20)
	c := packaging.Computed{DB: db, Source: sidecarSource{metadataFileOf(t, in)}, Headers: fileHeaders{long},
		HeaderLimit: func(context.Context) (int64, error) { return limit, nil }}

	files, err := c.Files(ctx, media, members, nil)
	if err != nil || len(files) != 1 || files[0].Name != tenant.PackageFileDICOMDIR {
		t.Fatalf("a long header is indexed from its file: %v %+v", err, files)
	}
	dd, err := dicomdir.Read(ctx, bytes.NewReader(files[0].Content))
	if err != nil {
		t.Fatal(err)
	}
	var got [][]string
	dicomdir.Leaves(dd, func(r *fileset.Record, _ dicomdir.Above) { got = append(got, r.ReferencedFileID) })
	if len(got) != 1 || strings.Join(got[0], "/") != members[0].Path {
		t.Errorf("the DICOMDIR's records: %v, want the one file %s", got, members[0].Path)
	}
	checkWithDcmdump(t, files[0].Content, members[0].Path)

	// A header past the limit is refused with the reason, as before.
	limit = 1 << 20
	if _, err := c.Files(ctx, media, members, nil); fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "ask for another layout") {
		t.Errorf("a header past the limit: %v", err)
	}
	// An instance of which no file is read stays refused too.
	c.Headers = nil
	if _, err := c.Files(ctx, media, members, nil); fault.KindOf(err) != fault.Precondition {
		t.Errorf("no reader of files: %v", err)
	}
}

// checkWithDcmdump lists the DICOMDIR with dcmtk, when it is installed, and
// requires the record's file to be named in it.
func checkWithDcmdump(t *testing.T, index []byte, fileID string) {
	t.Helper()
	dump, err := exec.LookPath("dcmdump")
	if dir := os.Getenv("NOPACS_DCMTK"); dir != "" {
		dump, err = filepath.Join(dir, "dcmdump"), nil
	}
	if err != nil {
		testkit.NoDcmtk(t, "dcmtk is not installed")
	}
	f := filepath.Join(t.TempDir(), "DICOMDIR")
	if err := os.WriteFile(f, index, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(dump, f).CombinedOutput() // #nosec G204 G702 -- dcmtk's own tool on a file this test wrote.
	if err != nil {
		t.Fatalf("dcmdump: %v: %s", err, out)
	}
	want := strings.ReplaceAll(fileID, "/", "\\")
	if !strings.Contains(string(out), "ReferencedFileID") || !strings.Contains(string(out), want) {
		t.Errorf("dcmdump does not show the record's file %q:\n%s", want, out)
	}
}
