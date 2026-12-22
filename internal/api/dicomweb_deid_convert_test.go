// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"mime"
	"net/http"
	"testing"
)

// TestAFileOfADeidentifyingTenantIsConvertedByItsOwnHeadersUIDs guards what a
// download's conversion to Explicit VR Little Endian relies on: at a tenant
// that de-identifies, the archived file's header holds the replaced study,
// series and instance UIDs, the ones the archive answers a DICOMweb retrieve
// by, so a client that reads them from the file it downloaded can ask for its
// copy in another syntax and be answered (PS3.18 10.4.1.1.1, 8.7.3.5).
func TestAFileOfADeidentifyingTenantIsConvertedByItsOwnHeadersUIDs(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	file := corpusFile(t, "MR_small_RLE.dcm")
	deid := f.deidReceiver(t, "deid1", 11121, basicDocument())
	receiveArchiveAt(t, f, deid, [][]byte{file})
	web := serveWeb(t, f.env)
	archived := f.archivedUIDs(t, file)
	if archived.sop == uidsOfFile(t, file).sop {
		t.Fatal("the tenant kept the UIDs as sent, so the case is not one that de-identifies")
	}
	stored := web.get(t, http.MethodGet, webPath(instancePath(archived)), f.lab1Reader, "Accept", `multipart/related; type="application/dicom"`)
	if stored.status != http.StatusOK {
		t.Fatalf("the instance as archived: %d %s", stored.status, clipBody(stored.body))
	}
	held := uidsOfFile(t, partsOf(t, stored, "application/dicom")[0].body)
	if held != archived {
		t.Fatalf("the archived file's header holds %+v, the archive answers by %+v", held, archived)
	}
	got := web.get(t, http.MethodGet, webPath(instancePath(held)), f.lab1Reader, "Accept", `multipart/related; type="application/dicom"; transfer-syntax=1.2.840.10008.1.2.1`)
	if got.status != http.StatusOK {
		t.Fatalf("the copy in Explicit VR Little Endian by the header's UIDs: %d %s", got.status, clipBody(got.body))
	}
	part := partsOf(t, got, "application/dicom")[0]
	if _, params, err := mime.ParseMediaType(part.contentType); err != nil || params["transfer-syntax"] != "1.2.840.10008.1.2.1" {
		t.Errorf("the part is %q, want Explicit VR Little Endian", part.contentType)
	}
	if uidsOfFile(t, part.body) != held {
		t.Errorf("the copy is another instance than the one asked for")
	}
}
