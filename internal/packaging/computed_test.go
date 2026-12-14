// SPDX-License-Identifier: Apache-2.0

package packaging_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/packaging"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// sidecarSource serves one series' metadata file for every read.
type sidecarSource struct{ file []byte }

func (s sidecarSource) Open(context.Context, checkedread.Object, int64, int64) (checkedread.Opened, error) {
	return checkedread.Opened{Body: io.NopCloser(bytes.NewReader(s.file))}, nil
}

// oneInstanceCatalog is a catalog of one series holding the instances asked.
type oneInstanceCatalog struct{ fakeDB }

func (oneInstanceCatalog) InstanceSeriesPaths(_ context.Context, uids []string) (map[string]label.Path, error) {
	out := map[string]label.Path{}
	for _, u := range uids {
		out[u] = label.Path{Patient: "pat-1", Study: "stu-1", Series: "ser-1"}
	}
	return out, nil
}

func (oneInstanceCatalog) CatalogSeries(context.Context, label.Path) (tenant.CatalogSeries, error) {
	return tenant.CatalogSeries{SeriesUID: "2.25.2"}, nil
}

// metadataFileOf writes a series' metadata file of one instance with the
// given line.
func metadataFileOf(t *testing.T, in sidecar.Instance) []byte {
	t.Helper()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	var buf bytes.Buffer
	w := sidecar.NewWriterV3(&buf, sidecar.SeriesHeader{StudyUID: "2.25.1", SeriesUID: "2.25.2", Created: at, Updated: at})
	if err := w.Add(in); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestComputedFilesListWhatWasLeftOutAndRefuseWhatCannotBeIndexed guards the
// files an archive writes itself: the list of what was left out is one file
// a part with a line for each, a package of a file-set whose instance has no
// header to index (none kept, or no transfer syntax) is refused as a failed
// precondition with the reason instead of getting a DICOMDIR that omits it,
// one with a header that holds its UIDs gets a DICOMDIR made the same bytes
// twice (PS3.10 7, 8.1), and a package past the bound is invalid.
func TestComputedFilesListWhatWasLeftOutAndRefuseWhatCannotBeIndexed(t *testing.T) {
	ctx := context.Background()
	left := []tenant.PackageLeftOut{{Ref: "pat-1/stu-9", Reason: "archived as received, and the key is masked"}}
	members := []tenant.PackageMember{{Part: 0, SOPInstanceUID: "2.25.3", Path: "DICOM/P0000001/S0000001/R0000001/I0000001", SHA256: tenant.SHA256{1}}}
	sha := members[0].SHA256.String()

	plain := packaging.Computed{DB: &oneInstanceCatalog{}}
	files, err := plain.Files(ctx, tenant.Package{ID: "pkg1", Layout: tenant.PackagePlain}, members, left)
	if err != nil || len(files) != 1 || files[0].Name != tenant.PackageFileLeftOut || files[0].Part != 0 ||
		!strings.Contains(string(files[0].Content), "pat-1/stu-9\tarchived as received") {
		t.Fatalf("left out: %v %+v", err, files)
	}
	if files, err := plain.Files(ctx, tenant.Package{ID: "pkg1"}, members, nil); err != nil || len(files) != 0 {
		t.Errorf("nothing left out, nothing written: %v %+v", err, files)
	}

	media := tenant.Package{ID: "pkg1", Layout: tenant.PackageMedia}
	line := func(in sidecar.Instance) packaging.Computed {
		key, err := layout.InstanceKey(label.Path{Patient: "pat-1", Study: "stu-1", Series: "ser-1"}, "2.25.3")
		if err != nil {
			t.Fatal(err)
		}
		in.SOPInstanceUID, in.Key, in.Size, in.SHA256 = "2.25.3", key, 10, sha
		in.Reception, in.HeldAt = "rc-1", time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		return packaging.Computed{DB: &oneInstanceCatalog{}, Source: sidecarSource{metadataFileOf(t, in)}}
	}
	for name, in := range map[string]sidecar.Instance{
		"no dataset kept":       {TransferSyntax: explicitLE, DatasetOmitted: true},
		"no transfer syntax":    {Dataset: json.RawMessage(`{"00080018":{"vr":"UI","Value":["2.25.3"]}}`)},
		"a header without UIDs": {TransferSyntax: explicitLE, Dataset: json.RawMessage(`{"00100020":{"vr":"LO","Value":["P1"]}}`)},
	} {
		_, err := line(in).Files(ctx, media, members, nil)
		if fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "ask for another layout") {
			t.Errorf("%s: %v", name, err)
		}
	}

	good := line(sidecar.Instance{TransferSyntax: explicitLE, Dataset: json.RawMessage(
		`{"00080016":{"vr":"UI","Value":["1.2.840.10008.5.1.4.1.1.4"]},"00080018":{"vr":"UI","Value":["2.25.3"]},"00100020":{"vr":"LO","Value":["pat-1"]},` +
			`"0020000D":{"vr":"UI","Value":["2.25.1"]},"0020000E":{"vr":"UI","Value":["2.25.2"]},"00080060":{"vr":"CS","Value":["MR"]}}`)})
	a, err := good.Files(ctx, media, members, nil)
	if err != nil || len(a) != 1 || a[0].Name != tenant.PackageFileDICOMDIR || len(a[0].Content) < 132 || string(a[0].Content[128:132]) != "DICM" {
		t.Fatalf("DICOMDIR: %v %+v", err, a)
	}
	b, _ := good.Files(ctx, media, members, nil)
	if !bytes.Equal(a[0].Content, b[0].Content) {
		t.Errorf("a DICOMDIR made twice differs")
	}

	many := make([]tenant.PackageMember, packaging.MaxComputedMembers+1)
	_, err = plain.Files(ctx, tenant.Package{ID: "pkg1", Layout: tenant.PackageMedia}, many, nil)
	if fault.KindOf(err) != fault.Invalid {
		t.Errorf("past the bound: %v", err)
	}
}
