// SPDX-License-Identifier: Apache-2.0

package leaktest

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filewriter"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/sr"
	"github.com/amrshadid/go-dicom/tag"
)

// noteSeedN numbers the rejection note's seed: its identifying values are its
// own, and the instance it names is a seed's.
const noteSeedN = 6

// hiddenSeedN numbers the seed a second note hides, and hidingNoteSeedN that
// note, which is of the hidden seed's study and patient: its series and
// instance UIDs are its own.
const (
	hiddenSeedN     = 7
	hidingNoteSeedN = 8
)

// hiddenSeed returns the seed the second rejection note hides, not yet
// written: an image received by the receiver that de-identifies, in a study
// of its own, whose values are searched for like every seed's.
func hiddenSeed() seedFile {
	nm, id, other, acc, staff, priv, birth, studyUID, uids := seedValues(hiddenSeedN)
	return seedFile{name: "hidden", base: "CT_small.dcm", n: hiddenSeedN, seriesDescription: func(seedFile) string { return "Head routine" },
		values: []string{nm, id, other[0], other[1], acc, staff, priv, birth, studyUID, uids[0], uids[1], uids[2]}}
}

// hidingNoteSeed returns the seed of the note that hides the hidden seed's
// instance, not yet written. The values it holds of its own are its series
// and instance UIDs; the rest are the hidden seed's.
func hidingNoteSeed() seedFile {
	_, _, _, _, _, _, _, _, uids := seedValues(hidingNoteSeedN)
	return seedFile{name: "hiding-note", n: hidingNoteSeedN, values: []string{uids[1], uids[2]}}
}

// noteSeed returns the seed of the rejection note, not yet written. Its
// values are searched for like every seed's.
func noteSeed() seedFile {
	nm, id, other, acc, staff, priv, birth, studyUID, uids := seedValues(noteSeedN)
	return seedFile{name: "rejection-note", n: noteSeedN,
		values: []string{nm, id, other[0], other[1], acc, staff, priv, birth, studyUID, uids[0], uids[1], uids[2]}}
}

// codeItem returns a code sequence item.
func codeItem(value, scheme, meaning string) *dataset.Dataset {
	d := dataset.NewDataset()
	_ = d.Add(dataelem.NewDataElement(tag.New(0x0008, 0x0100), dataelem.SH, value))
	_ = d.Add(dataelem.NewDataElement(tag.New(0x0008, 0x0102), dataelem.SH, scheme))
	_ = d.Add(dataelem.NewDataElement(tag.New(0x0008, 0x0104), dataelem.LO, meaning))
	return d
}

// sopRef returns a referenced SOP sequence item.
func sopRef(class, instance string) *dataset.Dataset {
	d := dataset.NewDataset()
	_ = d.Add(dataelem.NewDataElement(tag.New(0x0008, 0x1150), dataelem.UI, even("UI", class)))
	_ = d.Add(dataelem.NewDataElement(tag.New(0x0008, 0x1155), dataelem.UI, even("UI", instance)))
	return d
}

// seqItem returns a sequence of the items.
func seqItem(items ...*dataset.Dataset) *sequence.Sequence {
	s := sequence.New()
	for _, it := range items {
		_ = s.Append(it)
	}
	return s
}

// writeNote writes a rejection note for quality reasons (a Key Object
// Selection of IHE RAD-66) that names the one instance of target: it carries
// identifying values like any seed, and what it names is an original UID the
// receiver must map. With sameStudy false the note is of a study of its own,
// so the receiver ends its target as of another study; with it true the note
// is of the target's patient and study (IHE RAD TF-2 4.66.4.1.3: a note names
// instances of its own study), so the receiver hides the instance. It sets
// s.path.
func writeNote(t *testing.T, dir string, s *seedFile, target seedFile, sameStudy bool) {
	t.Helper()
	nm, id, other, acc, staff, priv, birth, studyUID, uids := seedValues(s.n)
	_, _, _, _, _, _, _, _, targetUIDs := seedValues(target.n)
	if sameStudy {
		var own [3]string
		nm, id, other, acc, staff, priv, birth, studyUID, own = seedValues(target.n)
		uids = [3]string{own[0], uids[1], uids[2]}
	}
	ds := dataset.NewDataset()
	str := func(g, e uint16, vr dataelem.VR, v string) {
		t.Helper()
		if err := ds.Add(dataelem.NewDataElement(tag.New(g, e), vr, even(string(vr), v))); err != nil {
			t.Fatalf("%s: element (%04x,%04x): %v", s.name, g, e, err)
		}
	}
	str(0x0008, 0x0016, dataelem.UI, sr.KeyObjectSelectionSOPClassUID)
	str(0x0008, 0x0018, dataelem.UI, uids[2])
	str(0x0020, 0x000D, dataelem.UI, uids[0])
	str(0x0020, 0x000E, dataelem.UI, uids[1])
	str(0x0008, 0x0060, dataelem.CS, "KO")
	str(0x0010, 0x0010, dataelem.PN, nm)
	str(0x0010, 0x0020, dataelem.LO, id)
	str(0x0010, 0x1000, dataelem.LO, other[0]+`\`+other[1])
	str(0x0008, 0x0050, dataelem.SH, acc)
	str(0x0020, 0x4000, dataelem.LT, "Scanned by "+staff+" on the night shift")
	str(0x0009, 0x0010, dataelem.LO, privateCreator)
	str(0x0009, 0x1001, dataelem.LO, priv)
	str(0x0010, 0x0030, dataelem.DA, birth)
	str(0x0008, 0x0020, dataelem.DA, studyUID)
	str(0x0040, 0xA040, dataelem.CS, "CONTAINER")
	str(0x0040, 0xA050, dataelem.CS, "SEPARATE")
	const ctClass = "1.2.840.10008.5.1.4.1.1.2"
	_ = ds.Add(dataelem.NewDataElement(tag.New(0x0040, 0xA043), dataelem.SQ,
		seqItem(codeItem(sr.KOSTitleRejectedForQualityReasons, "DCM", "Rejected for Quality Reasons"))))
	item := dataset.NewDataset()
	_ = item.Add(dataelem.NewDataElement(tag.New(0x0040, 0xA010), dataelem.CS, "CONTAINS"))
	_ = item.Add(dataelem.NewDataElement(tag.New(0x0040, 0xA040), dataelem.CS, "IMAGE"))
	_ = item.Add(dataelem.NewDataElement(tag.New(0x0008, 0x1199), dataelem.SQ, seqItem(sopRef(ctClass, targetUIDs[2]))))
	_ = ds.Add(dataelem.NewDataElement(tag.New(0x0040, 0xA730), dataelem.SQ, seqItem(item)))
	series := dataset.NewDataset()
	_ = series.Add(dataelem.NewDataElement(tag.New(0x0020, 0x000E), dataelem.UI, even("UI", targetUIDs[1])))
	_ = series.Add(dataelem.NewDataElement(tag.New(0x0008, 0x1199), dataelem.SQ, seqItem(sopRef(ctClass, targetUIDs[2]))))
	study := dataset.NewDataset()
	_ = study.Add(dataelem.NewDataElement(tag.New(0x0020, 0x000D), dataelem.UI, even("UI", targetUIDs[0])))
	_ = study.Add(dataelem.NewDataElement(tag.New(0x0008, 0x1115), dataelem.SQ, seqItem(series)))
	_ = ds.Add(dataelem.NewDataElement(tag.New(0x0040, 0xA375), dataelem.SQ, seqItem(study)))

	s.path = filepath.Join(dir, s.name+".dcm")
	f, err := os.Create(s.path) // #nosec G304 -- the test's own temporary file.
	if err != nil {
		t.Fatal(err)
	}
	fw := filewriter.NewDICOMFileWriter(filebase.NewFileWriter(f))
	fw.SetFileMetaInfo(&filewriter.FileMetaInfo{MediaStorageSOPClassUID: sr.KeyObjectSelectionSOPClassUID, MediaStorageSOPInstanceUID: uids[2],
		TransferSyntaxUID: "1.2.840.10008.1.2.1"})
	if err := fw.AddDataElements(filewriter.ElementsFromDataset(ds)); err != nil {
		t.Fatal(err)
	}
	if err := fw.Write(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	back, err := os.ReadFile(s.path) // #nosec G304 -- the test's own temporary file.
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range s.values {
		if !bytes.Contains(back, []byte(v)) {
			t.Fatalf("%s: the written file does not hold %q", s.name, v)
		}
	}
	for _, v := range targetUIDs {
		if !bytes.Contains(back, []byte(v)) {
			t.Fatalf("%s: the written file does not name %q", s.name, v)
		}
	}
}

// checkHidden requires the image the second note hid to be gone from what a
// reader is shown: the catalog lists its series no more, and its metadata
// is not served (IHE RAD TF-2 4.66.4.1.3 to 4.66.4.3.3: a rejected instance
// is hidden). A note that hid nothing would leave the hidden seed's values
// unsearched where it matters.
func (s *site) checkHidden(t *testing.T, w *world) {
	t.Helper()
	var list struct {
		Series []struct{ SeriesInstanceUid string } `json:"series"`
	}
	s.postInto("/nopacs.v1.CatalogService/ListSeries", `{"tenant":"lab1"}`, &list)
	for _, sc := range list.Series {
		if sc.SeriesInstanceUid == w.hidden.seriesUID {
			t.Fatalf("the series %s/%s/%s a rejection note hid is still listed", w.hidden.patient, w.hidden.study, w.hidden.series)
		}
	}
	status, body := s.tryPost("/nopacs.v1.MetadataService/GetSeriesMetadata", fmt.Sprintf(`{"tenant":"lab1","patientLabel":%q,"studyLabel":%q,"seriesLabel":%q}`,
		w.hidden.patient, w.hidden.study, w.hidden.series))
	if status == http.StatusOK {
		t.Fatalf("the metadata of the series a rejection note hid is served: %s", body)
	}
}

// readingGroup reports whether label is one of the surfaces that show what
// the catalog holds: every route but those that ask for the hidden series
// by name, and the methods and commands that list or read patients,
// studies, series and instances.
// An identifier of the hidden series on one of them is a hidden image
// served. The rejection's, the correction's, the audit's and the events'
// surfaces name it by design, as what was hidden.
func readingGroup(label string) bool {
	g := groupOf(label)
	switch {
	case strings.HasPrefix(g, "http/hidden-"):
		return false
	case strings.HasPrefix(g, "http/"), strings.HasPrefix(g, "cli/catalog "), g == "cli/search":
		return true
	}
	switch g {
	case "api/GetPatient", "api/GetStudy", "api/GetSeries", "api/GetSeriesMetadata", "api/GetInstanceMetadata", "api/ListPatients",
		"api/ListStudies", "api/ListSeries", "api/Search", "api/ResolveInstances", "api/BatchGetPatients",
		"api/BatchGetStudies":
		return true
	}
	return false
}

// checkHiddenAnswers requires every request for the hidden series (by its
// labels, its instance's id and its UIDs, as each key made them) to be
// answered as for something that is not there: never 200 but for a search
// that answers no match, []. It then requires no reading surface to name
// the hidden series' label, its Series Instance UID, its instance's id or
// its SOP Instance UID, as the profile gave them (IHE RAD TF-2 4.66.4.1.3
// to 4.66.4.3.3: a rejected instance is hidden from every read), and the
// same search to find the identifiers of a series that shows, so it read
// what a hidden one would have been served on.
func checkHiddenAnswers(t *testing.T, items []surface, w *world) {
	t.Helper()
	asked := 0
	for _, it := range items {
		if !strings.HasPrefix(it.label, "http/hidden-") {
			continue
		}
		asked++
		if strings.HasPrefix(it.text, "status 200\n") && !strings.HasSuffix(strings.TrimSpace(it.text), "[]") {
			t.Errorf("%s as %s served the series a rejection note hid:\n%.400s", it.label, it.who, it.text)
		}
	}
	if asked == 0 {
		t.Error("no request asked for the series a rejection note hid")
	}
	ids := func(r seriesRef) []string { return []string{r.series, r.seriesUID, r.instanceID, r.sopUID} }
	shown := 0
	for _, it := range items {
		if !readingGroup(it.label) {
			continue
		}
		for _, v := range ids(w.hidden) {
			if v != "" && strings.Contains(it.text, v) {
				t.Errorf("%s as %s names %q of the series a rejection note hid", it.label, it.who, v)
			}
		}
		for _, v := range ids(w.deid) {
			if strings.Contains(it.text, v) {
				shown++
			}
		}
	}
	if shown == 0 {
		t.Error("no reading surface names a series that shows: the search for the hidden one proves nothing")
	}
}
