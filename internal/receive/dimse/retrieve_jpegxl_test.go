// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestACGetForJPEGXLLosslessIsSentInIt guards a C-GET whose requestor takes
// only JPEG XL Lossless (PS3.5 A.4.12, 1.2.840.10008.1.2.4.110) for the
// storage class: a listener with C-GET supports that syntax, and an
// instance archived in Explicit VR Little Endian is re-encoded and
// completes in it (PS3.4 C.4.3), its frame decoded by libjxl's djxl to the
// samples pydicom reads from the archived file. The outside check needs djxl
// and Python with pydicom and NumPy.
func TestACGetForJPEGXLLosslessIsSentInIt(t *testing.T) {
	const jxl = "1.2.840.10008.1.2.4.110"
	_, transfer := dimse.ListenSyntaxes(tenant.DIMSEReceiver{QueryRetrieve: &tenant.QueryRetrieve{Get: true, StudyRoot: true}})
	if !slices.Contains(transfer, jxl) {
		t.Fatal("a listener with C-GET does not support JPEG XL Lossless")
	}
	native, err := os.ReadFile(filepath.Join("..", "testdata", "CT_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	req, err := network.StoreStreamRequestFromFile(bytes.NewReader(native), int64(len(native)))
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(req.DataSet)
	if err != nil {
		t.Fatal(err)
	}
	held := stored{class: req.SOPClassUID, uid: req.SOPInstanceUID, syntax: req.TransferSyntaxUID, data: data}
	r := retrieve(t, true, []qr.Item{held.item(1 << 20)}, jxl)
	if r.result.Completed != 1 || r.result.Failed != 0 {
		t.Fatalf("final answer %+v, want 1 completed", r.result)
	}
	if o := r.done[held.uid]; o.NotSent != qr.Answered || o.TransferSyntaxUID != jxl {
		t.Fatalf("the instance ended %+v, want answered in JPEG XL Lossless", o)
	}
	ds := r.got[held.uid]
	if ds == nil {
		t.Fatal("the instance did not arrive")
	}
	stream, err := ds.GetEncapsulatedFrame(0)
	if err != nil {
		t.Fatalf("the instance that arrived holds no encapsulated frame: %v", err)
	}
	testkit.CheckJPEGXL(t, stream, native)
}
