// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestGivenLabelsAreSearchedForThePatient guards both sides of the search of a
// label a person typed: every plain spelling of the patient's name, identifiers
// and dates is found, and a label that only shares letters or digits with one,
// or that holds the value of a device, a place, a study or a physician, is not,
// or no study could be labeled at all.
func TestGivenLabelsAreSearchedForThePatient(t *testing.T) {
	const (
		patientName, birthName, physician, operator = "00100010", "00101005", "00080090", "00081070"
		patientID, otherIDs, oneOfIDs, idIssuer     = "00100020", "00101000", "00101002[0]/00100020", "00101002[0]/00100021"
		filler, oneOfIssuers, oneOfTypes            = "00402017", "00101002[0]/00100024[0]/00400032", "00101002[0]/00100022"
		accession, studyID, station, institution    = "00080050", "00200010", "00081010", "00080080"
		birthDate, studyDate, acquired, calibrated  = "00100030", "00080020", "0008002A", "00181200"
		private                                     = "00091001"
	)
	const name, id, date, uid = engine.NeedleName, engine.NeedleText, engine.NeedleDate, engine.NeedleUID
	for _, c := range []struct {
		kind         engine.NeedleKind
		path, value  string
		label        string
		namesPatient bool
	}{
		// Names, as people write them.
		{name, patientName, "SMITH^JOHN", "smith-01", true},
		{name, patientName, "SMITH^JOHN", "smithjohn", true},
		{name, patientName, "SMITH^JOHN", "cohort.John.Smith", true},
		{name, birthName, "SMITH", "smith-01", true},
		{name, patientName, "O'BRIEN^PAT", "obrien-1", true},
		{name, patientName, "O'BRIEN^PAT", "o-brien-1", true},
		{name, patientName, "O'DEA^PAT", "cohortodea", true},
		{name, patientName, "AL-SAYED^OMAR", "alsayed-1", true},
		{name, patientName, "MÜLLER^EVA", "muller-1", true},
		{name, patientName, "MÜLLER^EVA", "mueller-1", true},
		{name, patientName, "MÜLLER^EVA", "Mueller-1", true},
		{name, patientName, "STRAßE^EVA", "strasse", true},
		{name, patientName, "SØRENSEN^EVA", "sorensen", true},
		{name, patientName, "SØRENSEN^EVA", "soerensen", true},
		{name, patientName, "LI^WU", "wu-li", true},
		{name, patientName, "LI^WU", "wuli-01", true},
		{name, patientName, "LI^WU", "li-1", true},
		{name, patientName, "LI^WU", "li01", true},
		{name, patientName, "LI^WU=李^武", "li-wu", true},
		{name, patientName, "LI^WU=李^武", "s-wu.li", true},
		{name, patientName, "LI^WU^^DR", "li-wu", true},
		{name, patientName, "ANH^LE^THI", "thileanh", true},
		{name, patientName, "SMITH^ALI", "ali-01", true},
		{name, patientName, "LEE^JOHN", "S001LEE", true},
		{name, patientName, "LEE^JOHN", "s1lee", true},
		{name, patientName, "LEE^JOHN", "ptlee", true},
		{name, patientName, "LEE^JOHN", "jlee", true},
		{name, patientName, "LEE^JOHN", "leej-01", true},
		{name, patientName, "MUELLER^EVA", "muller-1", true},
		{name, patientName, "MUELLER^EVA", "mueller-1", true},
		{name, patientName, "SMITH^JOHN^MARY", "mary-1", true},
		{name, patientName, "SMITH^JOHN^^^JR=X^MAGNUS", "magnus-1", true},
		// Found inside an ordinary word, and so held.
		{name, patientName, "PARK^JIN", "parkinson-01", true},
		// A title is no name.
		{name, patientName, "SMITH^JOHN^^MR", "S-001-MR1", false},
		{name, patientName, "SMITH^JOHN^^^MD=X^Y^^DR", "md-1.dr2", false},
		{name, patientName, "LEE^JOHN", "sleep-01", false},
		{name, patientName, "LEE^JOHN", "leeds-01", false},
		{name, patientName, "SMITH^JOHN", "j-001", false},
		// Written in another alphabet, a name is not found.
		{name, patientName, "ИВАНОВ^ИВАН", "ivanov-1", false},
		// A short name is in many words.
		{name, patientName, "SMITH^ALI", "validation-01", false},
		{name, patientName, "SMITH^PAT", "patient-01", false},
		{name, patientName, "SMITH^IAN", "median-1", false},
		{name, patientName, "LI^DA", "validation-01", false},
		{name, patientName, "SMITH^S", "S-001", false},
		{name, patientName, "SMITH^JOHN", "cohort-7", false},
		{name, patientName, "^^^^", "cohort-7", false},
		// A physician is no patient.
		{name, physician, "HOUSE^GREG", "house-7", false},
		{name, operator, "HOUSE^GREG", "house-7", false},
		// Identifiers.
		{id, patientID, "42", "42", true},
		{id, patientID, "42", "cohort-42", true},
		{id, patientID, "101", "1-01", true},
		{id, patientID, "HOSP-0042", "HOSP-0042", true},
		{id, patientID, "HOSP-0042", "S-0042", true},
		{id, patientID, "HOSP-0042", "s-42", true},
		{id, patientID, "MRN123456", "123456", true},
		{id, patientID, "0012345", "12345", true},
		{id, patientID, "12345", "s-0012345", true},
		{id, patientID, "99-88-77 66", "x99887766", true},
		{id, patientID, "99887766", "99-88-77-66", true},
		{id, patientID, "HOSP/AB12", "s-ab12", true},
		{id, otherIDs, "AB778812", "s-778812", true},
		{id, oneOfIDs, "AB778812", "ab778812-1", true},
		{id, accession, "ACC99887", "acc99887", true},
		{id, patientID, "101", "S-1-01", false},
		{id, accession, "2", "visit-2", false},
		{id, patientID, "42", "S-1042", false},
		{id, patientID, "PID-0001", "visit-1", false},
		{id, patientID, "COHORT-42", "cohort-7", false},
		{id, patientID, "HOSP100427", "0042", false},
		{id, oneOfIDs, "42", "cohort-7", false},
		{id, idIssuer, "HOSPITAL", "hospital-7", false},
		{id, patientID, "123", "S123", true},
		{id, patientID, "123", "pt123", true},
		{id, patientID, "123", "000123", true},
		{id, patientID, "123", "s-0123", true},
		{id, patientID, "42", "s42", true},
		{id, patientID, "A123", "123", true},
		{id, patientID, "MRN123", "123", true},
		{id, patientID, "MRN-123", "s-123", true},
		{id, patientID, "HOSP123", "s-123", true},
		{id, patientID, "PID-0001", "pid-1", true},
		{id, patientID, "PID-0001", "pid1", true},
		{id, patientID, "PID0001", "pid-1", true},
		{id, patientID, "PID0001", "pid1", true},
		{id, patientID, "0012345", "12-345", true},
		{id, patientID, "S001", "S-001-MR1", true},
		{id, patientID, "001", "cohort-001", true},
		{id, patientID, "SITE01-0007", "site01-0007", true},
		{id, patientID, "SITE01-0042", "s-42", true},
		{id, patientID, "2025-00123", "s-123", true},
		{id, patientID, "2025-00123", "2025-123", true},
		{id, patientID, "2025", "cohort-2025", true},
		{id, patientID, "MRN123-1", "s-123", true},
		{id, filler, "FIL99887", "fil99887", true},
		{id, patientID, "0099887", "s-99887", true},
		{id, patientID, "2025-0012345", "12345", true},
		{id, patientID, "MR.123.456", "123456", true},
		{id, patientID, "MRN 123-456", "123456", true},
		{id, patientID, "MRN-123-456-789", "s-123456789", true},
		{id, patientID, "H123456-7", "1234567", true},
		{id, patientID, "MRN1-123-456", "s-1-123-456", true},
		{id, accession, "ACC99887", "99887", true},
		{id, accession, "ACC99887", "s-99887", true},
		{id, accession, "0099887", "s-99887", true},
		{id, accession, "2025-0012345", "12345", true},
		{id, accession, "MR.123.456", "123456", true},
		{id, filler, "FIL-123-456", "s-123456", true},
		{id, patientID, "MRN-12-3", "s-123", false},
		{id, patientID, "MRN 123-456", "cohort-7", false},
		{id, patientID, "MRN 123-456", "visit-1", false},
		{id, patientID, "2025-0012345", "ct-2025", false},
		{id, accession, "2025-0012345", "ct-2025", false},
		{id, accession, "ACC2025", "ct-2025", false},
		{id, accession, "ACC-20-25", "ct-2025", false},
		{id, accession, "ACC0001", "visit-1", false},
		{id, accession, "ACC123", "visit-123", false},
		{id, filler, "FIL-123-456", "cohort-7", false},
		{id, patientID, "123", "S-1234", false},
		{id, patientID, "A123", "a-124", false},
		{id, patientID, "PID0001", "visit-1", false},
		{id, patientID, "PID0001", "S-001", false},
		{id, patientID, "0012345", "12-346", false},
		{id, patientID, "SITE01-0007", "SITE01-0012", false},
		{id, patientID, "SITE12-0007", "SITE12-0012", false},
		{id, patientID, "2025-00123", "cohort-2025", false},
		{id, patientID, "MRN2025-00123", "mrn2025-00124", false},
		{id, filler, "2", "visit-2", false},
		{id, oneOfIssuers, "HOSPITAL", "hospital-7", false},
		{id, oneOfTypes, "TEXT", "text-7", false},
		// What identifies a device, a place or a study.
		{id, station, "MR1", "S-001-MR1", false},
		{id, studyID, "001", "S-001", false},
		{id, institution, "GENERAL", "general-7", false},
		{id, private, "GENERAL", "general-7", false},
		// Dates.
		{date, birthDate, "19700131", "s-1970-01-31", true},
		{date, birthDate, "19700131", "31-01-1970", true},
		{date, birthDate, "19700131", "31011970", true},
		{date, birthDate, "19700131", "31Jan1970", true},
		{date, birthDate, "19700131", "31-jan-1970", true},
		{date, birthDate, "19700131", "s-700131", true},
		{date, birthDate, "19700131", "70-01-31", true},
		{date, birthDate, "19700131", "31.1.1970", true},
		{date, birthDate, "19700131", "s19700131b", true},
		{date, studyDate, "20250203", "2025-02-03", true},
		{date, acquired, "20250203101500.000", "ct-20250203", true},
		{date, birthDate, "19700131", "1970-jan-31", true},
		{date, birthDate, "19700131", "1970jan31", true},
		{date, birthDate, "19700131", "1970-31-01", true},
		{date, birthDate, "19700102", "1-2-1970", true},
		{date, birthDate, "19700102", "s-1970-1-2", true},
		{date, birthDate, "19700102", "02-01-70", true},
		{date, studyDate, "20250101", "01-01-25", true},
		{date, studyDate, "20250101", "1-jan-2025", true},
		{date, studyDate, "20250101", "S-1-1-25", false},
		{date, studyDate, "20250102", "S-1-2-2025", false},
		{date, birthDate, "19700102", "S-1-2-70", false},
		// A year and month alone is no date.
		{date, birthDate, "19700131", "1970-01", false},
		{date, birthDate, "19700131", "jan1970", false},
		{date, birthDate, "20001012", "S-001-012", false},
		{date, birthDate, "20240305", "s-5324", false},
		{date, birthDate, "19700131", "s-1970", false},
		{date, calibrated, "20250203", "2025-02-03", false},
		// A UID, whole.
		{uid, "0020000D", "2.25.10", "s-2.25.10", true},
		{uid, "0020000D", "2.25.10", "s-2.25.101", false},
		{uid, "0020000D", "2.25.10", "s-22510", false},
	} {
		needles := engine.Needles{{Kind: c.kind, Path: c.path, Value: c.value}}
		for _, l := range []struct {
			level string
			path  label.Path
		}{{"patient", label.Path{Patient: c.label, Study: "v"}}, {"study", label.Path{Patient: "c", Study: c.label}}} {
			want := ""
			if c.namesPatient {
				want = l.level
			}
			got, kind := labelResidual(tenant.Receiver{}, l.path, givenLabels{patient: true, study: true}, needles)
			if got != want || (kind == "") != (want == "") {
				t.Errorf("the %s label %q with %s %q: found at %q (%s), want %q", l.level, c.label, c.path, c.value, got, kind, want)
			}
		}
	}
}

// TestALongIdentifierIsSearchedInTime guards the time the search takes over a
// value as long as a file can make it: one sender's file of 60 KB in a Patient
// ID must not hold up the reception, and is searched to its end all the same.
func TestALongIdentifierIsSearchedInTime(t *testing.T) {
	const size, bound = 60_000, 5 * time.Second
	for _, path := range []string{"00100020", "00101000", "00080050"} {
		for _, part := range []string{"2001-", "2001a", "7", "a", "7-"} {
			long := strings.Repeat(part, size/len(part))
			for _, c := range []struct {
				value string
				want  string
			}{{long, ""}, {long + "-MRN99887", "study"}} {
				start := time.Now()
				needles := engine.Needles{{Kind: engine.NeedleText, Path: path, Value: c.value}}
				got, _ := labelResidual(tenant.Receiver{}, label.Path{Patient: "c", Study: "s-99887"}, givenLabels{patient: true, study: true}, needles)
				if got != c.want {
					t.Errorf("%s of %d times %q: found at %q, want %q", path, size/len(part), part, got, c.want)
				}
				if took := time.Since(start); took > bound {
					t.Errorf("%s of %d times %q took %v, want under %v", path, size/len(part), part, took, bound)
				}
			}
		}
	}
}

// TestOnlyTheLabelsGivenAreSearchedAsTyped guards whose labels the search
// reads: one the naming rule made from the file is not searched as a person's,
// and where the rule puts values into labels as received, a label a person gave
// beside it is still searched for the patient alone.
func TestOnlyTheLabelsGivenAreSearchedAsTyped(t *testing.T) {
	needles := engine.Needles{{Kind: engine.NeedleName, Path: "00100010", Value: "SMITH^JOHN"}, {Kind: engine.NeedleText, Path: "00081010", Value: "MR1"}}
	plain := tenant.Receiver{Naming: preparedNaming}
	if len(plain.PlainPlaceholders()) == 0 {
		t.Fatal("the rule puts no value into a label, so it proves nothing")
	}
	for _, c := range []struct {
		what  string
		rcv   tenant.Receiver
		given givenLabels
		path  label.Path
		level string
	}{
		{"a study label the rule made", tenant.Receiver{}, givenLabels{patient: true}, label.Path{Patient: "c", Study: "smith-01"}, ""},
		{"labels the rule made", tenant.Receiver{}, givenLabels{}, label.Path{Patient: "smith-01", Study: "smith-01"}, ""},
		{"a station's name in the labels given beside a plain rule", plain, givenLabels{patient: true, study: true},
			label.Path{Patient: "S-001", Study: "S-001-MR1", Series: "1"}, ""},
		{"a station's name in a label the plain rule made", plain, givenLabels{patient: true}, label.Path{Patient: "S-001-MR1", Study: "S-001-MR1"}, "study"},
	} {
		if level, _ := labelResidual(c.rcv, c.path, c.given, needles); level != c.level {
			t.Errorf("%s: found at %q, want %q", c.what, level, c.level)
		}
	}
}

// TestAnArchivedFileKeepsNoPatientIDThroughItsLabel guards the way back a
// label has into a file: the patient's label is written where the profile
// removed the Patient ID, so a label equal to it, however short, would put it
// back. Such a file is held, and one under a label that is not carries the
// label, read from the archived file. A study labeled by its station's name and
// Study ID, which name no patient, is archived as it was labeled.
func TestAnArchivedFileKeepsNoPatientIDThroughItsLabel(t *testing.T) {
	e := newGivenEnv(t, envOptions{})
	idTag := tag.New(0x0010, 0x0020)
	file := func(study, patientID string) []byte {
		return rewrite(t, identifiedAs(t, study, study+"1", study+"2", patientID, ""), "", func(ds *dataset.Dataset) {
			_ = ds.SetTextValue(tag.New(0x0008, 0x1010), "SH", "MR1")
			_ = ds.SetTextValue(tag.New(0x0020, 0x0010), "SH", "001")
			_ = ds.SetTextValue(tag.New(0x0010, 0x0010), "PN", "SMITH^ALI")
		})
	}
	e.prepare("42", "visit-1", "2.25.10")
	e.prepare("S-001", "S-001-MR1", "2.25.20")
	e.sendBytes(file("2.25.10", "42"), Received)
	e.settle(1)
	held := e.heldNowAs(tenant.QuarantineResidualValue, map[string]string{"path": "patient", "kind": "identifier"})
	if len(held) != 1 {
		t.Fatalf("%d files held, want the one labeled with its Patient ID", len(held))
	}
	e.sendBytes(file("2.25.20", "4200"), Received)
	e.settle(2)
	e.archivedAt("S-001", "S-001-MR1", remapped("2.25.20"), "", "")
	read := 0
	for _, r := range e.receptions() {
		b, ok := archivedObjects(t, e, r)[remapped("2.25.202")]
		if !ok {
			continue
		}
		read++
		if got, _ := textAt(t, b, idTag); got != "S-001" {
			t.Errorf("the archived file's Patient ID is %q, want the label it is under", got)
		}
		if bytes.Contains(b, []byte("4200")) {
			t.Error("the archived file holds its original Patient ID")
		}
	}
	if read != 1 {
		t.Errorf("read %d archived files, want the one", read)
	}
}

// TestARerunSearchesGivenLabelsAsAReception guards a profile re-run over a
// study whose labels a person gave: a value the newer version takes out is
// looked for in them as a person writes it, which holds the file, and the name
// of a device is not, which does not. Labels the naming rule made are searched
// for every value as it stood.
func TestARerunSearchesGivenLabelsAsAReception(t *testing.T) {
	older := tightenEngine(t, tenant.ProfileRef{Name: "r", Version: 1}, tightenRule("date", "AcquisitionDate", keepAction), tightenRule("station", "StationName", keepAction))
	newer := tightenEngine(t, tenant.ProfileRef{Name: "r", Version: 2})
	file := archivedBy(t, older, rewrite(t, corpus(t, "MR_small.dcm"), "", func(ds *dataset.Dataset) {
		_ = ds.SetTextValue(tag.New(0x0008, 0x0022), "DA", "20250203")
		_ = ds.SetTextValue(tag.New(0x0008, 0x1010), "SH", "SCANNERX")
	}))
	for _, c := range []struct {
		what, study string
		given, held bool
	}{
		{"a date day first, in a label given", "v-03022025", true, true},
		{"a station's name in a label given", "v-scannerx", true, false},
		{"a station's name in a label the rule made", "v-scannerx", false, true},
	} {
		o := tightenOptions()
		o.PatientLabel, o.StudyLabel, o.SeriesLabel, o.GivenPatient, o.GivenStudy = "cohort-7", c.study, "x", c.given, c.given
		got, err := TightenFile(t.Context(), newer, older, file, engine.Reception{}, o)
		if err != nil || (got.Hold != nil) != c.held || c.held && got.Hold.Reason != tenant.QuarantineResidualValue {
			t.Errorf("%s: hold %+v, %v; want it held %v", c.what, got.Hold, err, c.held)
		}
	}
}

// TestGivenLabelsAtSaysWhichLabelsAPersonGave guards what a job over archived
// files reads: both labels of a study prepared with both, the patient's alone
// when the rule made the study's, and none of a study nobody prepared.
func TestGivenLabelsAtSaysWhichLabelsAPersonGave(t *testing.T) {
	e := newGivenEnv(t, envOptions{})
	e.prepare("cohort-7", "visit-1", "2.25.10")
	e.prepare("cohort-7", "", "2.25.20")
	for i, c := range []struct {
		uid, patientID string
		patient, study bool
	}{{"2.25.10", "PID-1", true, true}, {"2.25.20", "PID-1", true, false}, {"2.25.30", "PID-3", false, false}} {
		e.sendBytes(identifiedAs(t, c.uid, c.uid+"1", c.uid+"2", c.patientID, ""), Received)
		e.settle(i + 1)
		l, err := e.store.CatalogLabels(e.ctx, remapped(c.uid), nil)
		if err != nil || l.Study == nil {
			t.Fatalf("%s is not archived: %v; held %+v", c.uid, err, e.held())
		}
		patient, study, err := GivenLabelsAt(e.ctx, e.store, label.Path{Patient: l.Study.PatientLabel, Study: l.Study.StudyLabel})
		if err != nil || patient != c.patient || study != c.study {
			t.Errorf("%s: patient %v, study %v, %v; want %v, %v", c.uid, patient, study, err, c.patient, c.study)
		}
	}
	if patient, study, err := GivenLabelsAt(e.ctx, e.store, label.Path{Patient: "nobody", Study: "none"}); err != nil || patient || study {
		t.Errorf("a study the catalog does not hold: %v, %v, %v", patient, study, err)
	}
}
