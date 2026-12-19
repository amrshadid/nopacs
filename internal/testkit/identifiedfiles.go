// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"path/filepath"
	"strconv"
	"testing"
)

// IdentifiedFile is one synthetic file that holds every kind of value that
// identifies a patient, made from a public test file: a name, identifiers,
// a birth date, an address, an institution's and physicians' names, and
// free text that repeats the name.
type IdentifiedFile struct {
	// Bytes is the whole Part 10 file.
	Bytes []byte
	// Study, Series and SOP are its three UIDs.
	Study, Series, SOP string
	// StudyDate is its Study Date, "YYYYMMDD".
	StudyDate string
}

// IdentifiedSecrets are the texts IdentifiedFiles writes into every file
// that identify a patient whatever an option keeps: no answer that keeps a
// value only by an option of PS3.15 Table E.1-1 may hold one. The names and
// identifiers are made up, so a text found in an answer can only have come
// from these files.
var IdentifiedSecrets = []string{
	"Quorvanth", "Elspira", "MRN-58", "193105", "Quillfeather", "Halvorsen", "Drummond", "Ilsabet",
	"Opvaldsen", "Krumhilde", "ACX7731", "STXQ", "1.2.826.0.1.3680043.8.498.77",
}

// The values IdentifiedFiles writes that one option of the table keeps.
const (
	// IdentifiedTime is the Study Time, kept by a date option.
	IdentifiedTime = "093017"
	// IdentifiedAge is the Patient's Age, kept by the patient
	// characteristics option.
	IdentifiedAge = "047Y"
	// IdentifiedStation is the Station Name, kept by the device identity
	// option.
	IdentifiedStation = "QSTNWEST"
)

// IdentifiedFiles returns n files, one study and series of its own per
// patient, n at most 9, with the values IdentifiedSecrets names and a
// Modality, a Series Number and a Manufacturer the Basic Profile keeps.
// The patients' study dates are each two years after the one before, the
// first in 2001: a mask moves a date back by at most 365 days, so no
// patient's moved date is ever another patient's true one, and a true date
// found in a masked answer is always a leak.
func IdentifiedFiles(tb testing.TB, corpusDir string, n int) []IdentifiedFile {
	tb.Helper()
	if n > 9 {
		tb.Fatal("at most 9 identified patients")
	}
	out := make([]IdentifiedFile, 0, n)
	for i := range n {
		study := "1.2.826.0.1.3680043.8.498.77." + strconv.Itoa(i+1)
		date := strconv.Itoa(2001+2*i) + "0" + strconv.Itoa(i+1) + "2" + strconv.Itoa(i)
		out = append(out, identifiedFile(tb, corpusDir, i, study, date, "MR"))
	}
	return out
}

// IdentifiedVisit returns one more study of patient i of IdentifiedFiles,
// its visit-th (2 or more), of the date ("YYYYMMDD") and modality given.
func IdentifiedVisit(tb testing.TB, corpusDir string, i, visit int, date, modality string) IdentifiedFile {
	tb.Helper()
	study := "1.2.826.0.1.3680043.8.498.77." + strconv.Itoa(i+1) + "0" + strconv.Itoa(visit)
	return identifiedFile(tb, corpusDir, i, study, date, modality)
}

// identifiedFile writes patient i's file of a study, of one series and one
// instance.
func identifiedFile(tb testing.TB, corpusDir string, i int, study, date, modality string) IdentifiedFile {
	tb.Helper()
	d := strconv.Itoa(i)
	series, sop := study+".1", study+".1.1"
	values := map[string]string{
		"PatientName": "Quorvanth" + string("ABCDEFGHI"[i]) + "^Elspira", "PatientID": "MRN-58" + d + "0417",
		"PatientBirthDate": "1931051" + d, "PatientAddress": "17 Quillfeather Lane " + d,
		"InstitutionName": "Halvorsen Memorial Clinic", "ReferringPhysicianName": "Drummond^Ilsabet",
		"OperatorsName": "Opvaldsen^Krumhilde", "AccessionNumber": "ACX7731" + d, "StudyID": "STXQ" + d,
		"StudyDescription": "Follow-up of Quorvanth", "SeriesDescription": "Head Quorvanth " + d, "ProtocolName": "Quorvanth protocol",
		"StationName": IdentifiedStation, "StudyDate": date, "AcquisitionDate": date, "AcquisitionDateTime": date + IdentifiedTime,
		"StudyTime": IdentifiedTime, "PatientSex": "F", "PatientAge": IdentifiedAge,
		"Modality": modality, "SeriesNumber": "3", "Manufacturer": "GE", "InstanceNumber": "1",
		"StudyInstanceUID": study, "SeriesInstanceUID": series, "SOPInstanceUID": sop,
	}
	b := writeSearchFile(tb, filepath.Join(corpusDir, searchBases[0]), values)
	return IdentifiedFile{Bytes: b, Study: study, Series: series, SOP: sop, StudyDate: date}
}
