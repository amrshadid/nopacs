// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	dicomds "github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestCFindAnswersMoreRowsThanAListHolds guards a C-FIND of 150 patients or
// studies whose answer asks for a value read from their series (PS3.4
// C.4.1): the rows of one page are more than one list of a search condition
// may hold, and each is still answered, once, with its own name. It runs over
// a real database, which refuses a longer list.
func TestCFindAnswersMoreRowsThanAListHolds(t *testing.T) {
	t.Parallel()
	const n = 150
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("Roe^Ann%03d", i)
	}
	made := testkit.NamedStudyFiles(t, filepath.Join("..", "receive", "testdata"), names)
	files := make([][]byte, n)
	for i, m := range made {
		files[i] = m.Bytes
	}
	st := &seriesTenant{f: newPlaceFixture(t)}
	st.p = receiveArchive(t, st.f, files).p
	f := newFinder(t, st)
	for _, c := range []struct {
		level string
		asked uint32
		want  func(i int) string
	}{
		{"STUDY", 0x00100010, func(i int) string { return names[i] }},
		{"STUDY", 0x00081030, func(i int) string { return fmt.Sprintf("Study %04d", i) }},
		{"PATIENT", 0x00100010, func(i int) string { return names[i] }},
	} {
		ds := dicomds.NewDataset()
		for k, v := range map[uint32]string{0x00080052: c.level, 0x00100020: "", c.asked: ""} {
			if err := ds.Add(dataelem.NewDataElement(tag.Tag(k), dataelem.VR(tag.Tag(k).GetVR()), v)); err != nil {
				t.Fatal(err)
			}
		}
		if c.level == "STUDY" {
			_ = ds.Add(dataelem.NewDataElement(tag.Tag(0x0020000D), dataelem.UI, ""))
		}
		r := qr.Request{Model: matching.PatientRoot, Identifier: ds, Caller: qr.Caller{CallingAE: "VIEWER"},
			Receiver: tenant.Receiver{Name: "scanner1", DIMSE: tenant.DIMSEReceiver{QueryRetrieve: &tenant.QueryRetrieve{
				Find: true, PatientRoot: true, AllowIdentified: true, Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER"}})}}}}
		if c.level == "STUDY" {
			r.Model = matching.StudyRoot
			r.Receiver.DIMSE.QueryRetrieve.StudyRoot = true
		}
		got := map[string]int{}
		err := f.svc.Find(t.Context(), r, func(answer *dicomds.Dataset, _ bool) error {
			got[strings.TrimSpace(string(answer.GetValue(tag.Tag(c.asked))))]++
			return nil
		})
		if err != nil {
			t.Errorf("%s asking %08X: %v after %d answers", c.level, c.asked, err, len(got))
			continue
		}
		for i := range n {
			if got[c.want(i)] != 1 {
				t.Errorf("%s asking %08X: %q is answered %d times, want once", c.level, c.asked, c.want(i), got[c.want(i)])
			}
		}
		if len(got) != n {
			t.Errorf("%s asking %08X: %d values answered, want %d", c.level, c.asked, len(got), n)
		}
	}
}
