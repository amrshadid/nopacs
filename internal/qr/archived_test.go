// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// tagImageType is Image Type (0008,0008).
const tagImageType uint32 = 0x00080008

// studyRootGet is a Study Root C-GET of the archived series' study with the
// extra keys given, from a caller the block lists.
func studyRootGet(t *testing.T, a *archived, extra map[uint32]string) RetrieveRequest {
	t.Helper()
	keys := map[uint32]string{tagStudyInstanceUID: a.values["study.study_uid"][0]}
	for k, v := range extra {
		keys[k] = v
	}
	r := getRequest(t, "STUDY", keys)
	r.Model = matching.StudyRoot
	r.Receiver.DIMSE.QueryRetrieve.StudyRoot = true
	return r
}

// dataSetOf returns the data set of a Part 10 file, the bytes a C-STORE of
// it carries.
func dataSetOf(t *testing.T, file []byte) []byte {
	t.Helper()
	_, ds := part10(t, file)
	return ds
}

// TestARetrieveTakesAnAccessionNumber guards a C-GET or C-MOVE whose
// identifier carries Accession Number (0008,0050), as SCUs that copy a
// study's answer into the retrieve send it, though it is no unique key
// (PS3.4 C.4.3.1.3, C.2.2.1.2): empty it is ignored and the study is
// planned and sent; with the study's own number the same; with another
// study's number the retrieve is refused A900, so the key narrows a
// retrieve and never widens one; and a Patient ID of another patient is
// still refused.
func TestARetrieveTakesAnAccessionNumber(t *testing.T) {
	a := newArchived(t)
	a.put(t, "main")
	s := a.service(t)
	for name, acc := range map[string]string{"empty": "", "the study's": "ACC-7"} {
		rv, err := s.Plan(t.Context(), studyRootGet(t, a, map[uint32]string{tagAccessionNumber: acc}))
		if err != nil || rv.Count() != 1 {
			t.Fatalf("%s Accession Number: %v; want the study's instance planned", name, err)
		}
		got := sendAll(t, s, rv)
		if !bytes.Equal(got[a.held.SOPInstanceUID], dataSetOf(t, a.file)) {
			t.Errorf("%s Accession Number: the instance's data set was not sent whole", name)
		}
	}
	for name, extra := range map[string]map[uint32]string{
		"another study's Accession Number": {tagAccessionNumber: "ACC-8"},
		"a pattern of it":                  {tagAccessionNumber: "ACC*"},
		"another patient's Patient ID":     {tagPatientID: "pat-02"},
	} {
		_, err := s.Plan(t.Context(), studyRootGet(t, a, extra))
		var r *Refusal
		if !errors.As(err, &r) || r.Status != StatusIdentifierDoesNotMatch || len(r.Comment) > 64 {
			t.Errorf("%s: %v, want A900 with a comment of at most 64 characters (PS3.5 6.2, LO)", name, err)
		}
	}
}

// TestAUIDListPastItsBoundIsRefused guards the bound on one key's list of
// UIDs (PS3.4 C.2.2.2.2): a C-GET naming more than maxListUIDs SOP Instance
// UIDs, and a C-FIND whose UID key lists as many, are refused C000 (Unable
// to process), as the other bounds of a key are, naming the key and the
// bound before the catalog is read; a list at the bound is read.
func TestAUIDListPastItsBoundIsRefused(t *testing.T) {
	st := &fakeStore{}
	s := runService(t, st, 1)
	uids := func(n int) string {
		var b strings.Builder
		for i := range n {
			if i > 0 {
				b.WriteByte('\\')
			}
			b.WriteString("1.2.3.")
			b.WriteString(strings.Repeat("9", 1+i%5))
		}
		return b.String()
	}
	past := uids(maxListUIDs + 1)
	want := "SOPInstanceUID: more than 10000 UIDs"
	_, err := s.Plan(t.Context(), getRequest(t, "IMAGE", map[uint32]string{tagPatientID: "S1", tagStudyInstanceUID: "1.2.3",
		tagSeriesInstanceUID: "1.2.3.4", tagSOPInstanceUID: past}))
	var r *Refusal
	if !errors.As(err, &r) || r.Status != StatusUnableToProcess || r.Comment != want {
		t.Errorf("a C-GET of %d UIDs: %v, want C000 %q", maxListUIDs+1, err, want)
	}
	err = s.Find(t.Context(), findRequest(t, "STUDY", map[uint32]string{tagStudyInstanceUID: "", tagSOPInstanceUID: past}),
		func(*dataset.Dataset, bool) error { return nil })
	if !errors.As(err, &r) || r.Status != StatusUnableToProcess || r.Comment != want {
		t.Errorf("a C-FIND of %d UIDs: %v, want C000 %q", maxListUIDs+1, err, want)
	}
	if st.searches != 0 {
		t.Errorf("a refused identifier read the catalog %d times", st.searches)
	}
	if _, err := prepare(identifier(t, "IMAGE", map[uint32]string{tagPatientID: "S1", tagStudyInstanceUID: "1.2.3", tagSeriesInstanceUID: "1.2.3.4",
		tagSOPInstanceUID: uids(maxListUIDs)}), matching.PatientRoot, matching.OperationRetrieve, Agreed{}); err != nil {
		t.Errorf("a list at the bound: %v, want it read", err)
	}
}

// TestAnImageKeyMatchesEachValue guards an IMAGE query's key on an
// attribute of several values that the instance search table holds (Image
// Type ORIGINAL\PRIMARY\AXIAL): a single value matches when it is any one
// of them (PS3.4 C.2.2.2.1, applied to each value), the image is answered
// with its values and not as unmatched (FF01); a value it does not hold
// matches nothing; a universal key answers the values and matches every
// image.
func TestAnImageKeyMatchesEachValue(t *testing.T) {
	for _, c := range []struct {
		key        string
		matches    bool
		searchedBy string
	}{
		{"AXIAL", true, `"AXIAL"`},
		{"ORIGINAL", true, `"ORIGINAL"`},
		{"LOCALIZER", false, `"LOCALIZER"`},
		{"", true, ""},
	} {
		a := newArchived(t)
		a.put(t, "main")
		s := a.service(t)
		var answers []*dataset.Dataset
		var unserved []bool
		err := s.Find(t.Context(), findRequest(t, "IMAGE", map[uint32]string{tagStudyInstanceUID: a.values["study.study_uid"][0],
			tagSeriesInstanceUID: a.series.SeriesUID, tagSOPInstanceUID: "", tagImageType: c.key}),
			func(ds *dataset.Dataset, u bool) error {
				answers = append(answers, ds)
				unserved = append(unserved, u)
				return nil
			})
		if err != nil {
			t.Fatalf("Image Type %q: %v", c.key, err)
		}
		if !c.matches {
			if len(answers) != 0 {
				t.Errorf("Image Type %q matched an image of ORIGINAL\\PRIMARY\\AXIAL", c.key)
			}
			continue
		}
		if len(answers) != 1 || unserved[0] {
			t.Fatalf("Image Type %q: %d answers, unmatched %v; want the image, matched", c.key, len(answers), unserved)
		}
		if v, _ := textValue(answers[0], tagImageType); v != `ORIGINAL\PRIMARY\AXIAL` {
			t.Errorf("Image Type %q: answered %q, want the image's values", c.key, v)
		}
		if len(a.instanceConds) != 1 || !strings.Contains(a.instanceConds[0], c.searchedBy) || !strings.Contains(a.instanceConds[0], a.series.SeriesUID) {
			t.Errorf("Image Type %q: the instances were searched %q, want one search of the series by it", c.key, a.instanceConds)
		}
	}
}

// TestARetrieveReadsAReplicaWhenThePrimaryCannot guards a C-GET's reads of
// the archive when the instance's primary copy cannot be read and a replica
// is in step: the plan reads the series' metadata and the instance's SOP
// class and transfer syntax from the replica (the store read the library's
// decoded size is then taken from), and the instance is sent from it, its
// data set whole; with no copy anywhere the plan answers the archive
// cannot answer now.
func TestARetrieveReadsAReplicaWhenThePrimaryCannot(t *testing.T) {
	a := newArchived(t)
	a.put(t, "copy")
	s := a.service(t)
	rv, err := s.Plan(t.Context(), studyRootGet(t, a, nil))
	if err != nil || rv.Count() != 1 {
		t.Fatalf("plan: %v; want the instance planned from the replica", err)
	}
	if it := rv.items[0]; it.class != "1.2.840.10008.5.1.4.1.1.4" || it.syntax != "1.2.840.10008.1.2.1" {
		t.Errorf("planned %+v, want the MR class and syntax read from the replica's file", it)
	}
	got := sendAll(t, s, rv)
	if !bytes.Equal(got[a.held.SOPInstanceUID], dataSetOf(t, a.file)) {
		t.Errorf("the instance was not sent whole from the replica: %d bytes", len(got[a.held.SOPInstanceUID]))
	}
	if e := a.ended[len(a.ended)-1]; e.State != tenant.JobDone {
		t.Errorf("the retrieve ended %+v, want done", e)
	}

	none := newArchived(t)
	_, err = none.service(t).Plan(t.Context(), studyRootGet(t, none, nil))
	var r *Refusal
	if !errors.As(err, &r) || r.Status != StatusUnableToProcess {
		t.Errorf("no copy anywhere: %v, want C000", err)
	}
}

// TestAnImageIsAnsweredItsClassAndNumberFromItsFile guards the image level
// for an instance whose line of the series' metadata omitted its data set
// for its length (an enhanced multi-frame image's header, which the line does
// not keep): the answer holds the SOP Class UID and Instance Number its file's
// header holds, where it held none (PS3.4 C.4.1.2). The series' file here
// has such a line, so the values can only come from the instance's own file.
func TestAnImageIsAnsweredItsClassAndNumberFromItsFile(t *testing.T) {
	a := newArchived(t)
	a.put(t, "main")
	s := a.service(t)
	var answers []*dataset.Dataset
	err := s.Find(t.Context(), findRequest(t, "IMAGE", map[uint32]string{tagStudyInstanceUID: a.values["study.study_uid"][0],
		tagSeriesInstanceUID: a.series.SeriesUID, tagSOPInstanceUID: "", tagSOPClassUID: "", tagInstanceNumber: ""}),
		func(ds *dataset.Dataset, _ bool) error {
			answers = append(answers, ds)
			return nil
		})
	if err != nil || len(answers) != 1 {
		t.Fatalf("%d answers, %v; want the one image", len(answers), err)
	}
	h, err := header.Read(bytes.NewReader(a.file), int64(len(a.file)))
	if err != nil {
		t.Fatal(err)
	}
	wantNumber, _ := h.Lookup(naming.Tag(tagInstanceNumber))
	if v, _ := textValue(answers[0], tagSOPClassUID); v != "1.2.840.10008.5.1.4.1.1.4" {
		t.Errorf("the image's SOP Class UID is %q, want the MR Image Storage class its file holds", v)
	}
	if v, _ := textValue(answers[0], tagInstanceNumber); wantNumber == "" || strings.TrimSpace(v) != strings.TrimSpace(wantNumber) {
		t.Errorf("the image's Instance Number is %q, want %q, the file's", v, wantNumber)
	}

	// A header past receiver.header-limit is not read, whatever else the
	// library would bear: the image is answered with no class or number.
	b := newArchived(t)
	b.put(t, "main")
	b.headerLimit = 64
	answers = nil
	err = b.service(t).Find(t.Context(), findRequest(t, "IMAGE", map[uint32]string{tagStudyInstanceUID: b.values["study.study_uid"][0],
		tagSeriesInstanceUID: b.series.SeriesUID, tagSOPInstanceUID: "", tagSOPClassUID: "", tagInstanceNumber: ""}),
		func(ds *dataset.Dataset, _ bool) error {
			answers = append(answers, ds)
			return nil
		})
	if err != nil || len(answers) != 1 {
		t.Fatalf("with a low limit: %d answers, %v; want the one image", len(answers), err)
	}
	if v, _ := textValue(answers[0], tagSOPClassUID); v != "" {
		t.Errorf("with the header past the limit the SOP Class UID is %q, want none", v)
	}
}

// TestAHeaderPastTheLimitSpendsOnlyItsOwnShare guards the bound on the
// headers one series' images are read from in all: a header that does not fit
// receiver.header-limit takes that limit from what is left, no more, so the
// series' later instances are still read; the whole of it was taken before.
func TestAHeaderPastTheLimitSpendsOnlyItsOwnShare(t *testing.T) {
	a := newArchived(t)
	a.put(t, "main")
	a.headerLimit = 64
	s := a.service(t)
	p, err := s.cfg.Store()
	if err != nil {
		t.Fatal(err)
	}
	budget := int64(1 << 20)
	// The storages it opens are closed before the test's directory is
	// removed: Windows refuses to remove a file still open.
	stores := s.cfg.Stores(p)
	defer stores.Close()
	if _, err := s.completeLine(t.Context(), stores, a.series, a.held, instanceLine{omitted: true}, 64, &budget); err != nil {
		t.Fatal(err)
	}
	if want := int64(1<<20 - 64); budget != want {
		t.Errorf("the budget after a header past the limit is %d, want %d", budget, want)
	}
}
