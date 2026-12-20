// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/checkedread"
)

// acceptJPEGLS asks for instances in JPEG-LS lossless, a compressed syntax
// that an instance already compressed lossily is never re-encoded in.
const acceptJPEGLS = `multipart/related; type="application/dicom"; transfer-syntax=1.2.840.10008.1.2.4.80`

// markedLossy returns the CT_small file of the corpus made another instance
// of its series whose header says its pixels were compressed lossily: Lossy
// Image Compression (0028,2110) "01", in Explicit VR Little Endian, put
// after Rescale Slope (0028,1053), so the elements stay in tag order (PS3.5
// 7.1). The catalog's line does not carry the flag; only the header does.
func markedLossy(t *testing.T) []byte {
	t.Helper()
	b := reUID(t, corpusFile(t, "CT_small.dcm"), '7')
	slope := []byte{0x28, 0x00, 0x53, 0x10, 'D', 'S'}
	if bytes.Count(b, slope) != 1 {
		t.Fatal("CT_small holds Rescale Slope other than once")
	}
	at := bytes.Index(b, slope)
	end := at + 8 + int(binary.LittleEndian.Uint16(b[at+6:]))
	if g, e := binary.LittleEndian.Uint16(b[end:]), binary.LittleEndian.Uint16(b[end+2:]); g == 0x0028 && e < 0x2110 {
		t.Fatalf("an element (0028,%04X) follows Rescale Slope", e)
	}
	flag := []byte{0x28, 0x00, 0x10, 0x21, 'C', 'S', 2, 0, '0', '1'}
	return append(append(append([]byte{}, b[:end]...), flag...), b[end:]...)
}

// withoutShort returns the Part 10 file with its one element (group,element),
// in Explicit VR Little Endian with a 16-bit length (PS3.5 7.1.2), cut out;
// a file holding it other than once fails the test.
func withoutShort(t *testing.T, file []byte, group, element uint16) []byte {
	t.Helper()
	key := binary.LittleEndian.AppendUint16(nil, group)
	key = binary.LittleEndian.AppendUint16(key, element)
	if n := bytes.Count(file, key); n != 1 {
		t.Fatalf("the file holds (%04X,%04X) %d times", group, element, n)
	}
	at := bytes.Index(file, key)
	end := at + 8 + int(binary.LittleEndian.Uint16(file[at+6:]))
	return append(append([]byte{}, file[:at]...), file[end:]...)
}

// TestRetrieveLeavesOutWhatOnlyAHeaderRefuses guards a retrieve of a study
// whose one instance's header, not the catalog, says its pixels were
// compressed lossily, asked for in a compressed syntax: that instance is
// left out and the others are answered, 206 (PS3.18 10.4.3.1), not the
// whole study refused; asked for alone, it is refused 406.
func TestRetrieveLeavesOutWhatOnlyAHeaderRefuses(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	plain, lossy := corpusFile(t, "CT_small.dcm"), markedLossy(t)
	receiveArchive(t, f, [][]byte{plain, lossy})
	s := serveWeb(t, f.env)
	ct, marked := uidsOfFile(t, plain), uidsOfFile(t, lossy)
	if ct.studyUID != marked.studyUID || ct.sop == marked.sop {
		t.Fatal("the marked copy is not another instance of the CT study")
	}
	a := s.get(t, http.MethodGet, webPath("studies/"+ct.studyUID), f.lab1Reader, "Accept", acceptJPEGLS)
	if a.status != http.StatusPartialContent {
		t.Fatalf("the study with one instance marked lossy is answered %d, want 206: %s", a.status, clipBody(a.body))
	}
	parts := partsOf(t, a, "application/dicom")
	if len(parts) != 1 || uidsOfFile(t, parts[0].body).sop != ct.sop {
		t.Fatalf("the partial answer holds %d parts, want the one CT_small", len(parts))
	}
	one := s.get(t, http.MethodGet, webPath("studies/"+ct.studyUID+"/series/"+marked.seriesUID+"/instances/"+marked.sop), f.lab1Reader, "Accept", acceptJPEGLS)
	if one.status != http.StatusNotAcceptable {
		t.Errorf("the marked instance alone is answered %d, want 406", one.status)
	}
}

// TestRetrieveWaitsForAPlaceAWhile guards a retrieve that must convert while
// every place among the server's transcodes is held: it waits its bound,
// then is answered 503 with Retry-After, never held for as long as the
// places are.
func TestRetrieveWaitsForAPlaceAWhile(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	b := corpusFile(t, "MR_small_RLE.dcm")
	receiveArchive(t, f, [][]byte{b})
	slots := &checkedread.Slots{Decodes: func() (int64, int) { return 1 << 30, 1 }}
	s := serveWebWith(t, f.env, slots)
	api.SetWebDecodeWait(s.h, 50*time.Millisecond)
	give, err := slots.TakeDecode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer give()
	u := uidsOfFile(t, b)
	start := time.Now()
	a := s.get(t, http.MethodGet, webPath("studies/"+u.studyUID), f.lab1Reader, "Accept", `multipart/related; type="application/dicom"`)
	if a.status != http.StatusServiceUnavailable || a.header.Get("Retry-After") != "30" {
		t.Fatalf("a conversion with no place free is answered %d, Retry-After %q; want 503, 30", a.status, a.header.Get("Retry-After"))
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("the answer took %v, past its bound", d)
	}
	bare := s.get(t, http.MethodGet, webPath("studies/"+u.studyUID+"/series/"+u.seriesUID+"/instances/"+u.sop), f.lab1Reader, "Accept", "application/dicom")
	if bare.status != http.StatusServiceUnavailable {
		t.Errorf("a bare instance with no place free is answered %d, want 503", bare.status)
	}
}
