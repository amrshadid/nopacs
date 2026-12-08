// SPDX-License-Identifier: Apache-2.0

package leaktest

import (
	"bytes"
	"os"
	"path/filepath"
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
// Selection of IHE RAD-66) that names the one instance of target, in a study
// of its own: it carries identifying values like any seed, and what it names
// is an original UID the receiver must map. It sets s.path.
func writeNote(t *testing.T, dir string, s *seedFile, target seedFile) {
	t.Helper()
	nm, id, other, acc, staff, priv, birth, studyUID, uids := seedValues(s.n)
	_, _, _, _, _, _, _, _, targetUIDs := seedValues(target.n)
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
