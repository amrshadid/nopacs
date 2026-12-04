// SPDX-License-Identifier: Apache-2.0

package worklist

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strings"

	"github.com/amrshadid/go-dicom/config"
	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"
	"github.com/amrshadid/go-dicom/uid"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The attributes of a scheduled procedure step this package reads (PS3.4
// Table K.6-1, PS3.6).
var (
	tagSpecificCharacterSet  = tag.New(0x0008, 0x0005)
	tagAccessionNumber       = tag.New(0x0008, 0x0050)
	tagModality              = tag.New(0x0008, 0x0060)
	tagReferencedStudySeq    = tag.New(0x0008, 0x1110)
	tagReferencedSOPClass    = tag.New(0x0008, 0x1150)
	tagReferencedSOPInstance = tag.New(0x0008, 0x1155)
	tagPatientName           = tag.New(0x0010, 0x0010)
	tagPatientID             = tag.New(0x0010, 0x0020)
	tagStudyInstanceUID      = tag.New(0x0020, 0x000D)
	tagSeriesInstanceUID     = tag.New(0x0020, 0x000E)
	tagStationAETitle        = tag.New(0x0040, 0x0001)
	tagSPSStartDate          = tag.New(0x0040, 0x0002)
	tagSPSStartTime          = tag.New(0x0040, 0x0003)
	tagPerformingPhysician   = tag.New(0x0040, 0x0006)
	tagSPSID                 = tag.New(0x0040, 0x0009)
	tagStationName           = tag.New(0x0040, 0x0010)
	tagSPSLocation           = tag.New(0x0040, 0x0011)
	tagSPSStatus             = tag.New(0x0040, 0x0020)
	tagSPSSequence           = tag.New(0x0040, 0x0100)
	tagRequestedProcedureID  = tag.New(0x0040, 0x1001)
)

// detachedStudyManagement is the Referenced SOP Class UID of a Referenced
// Study Sequence item a step is given when it names none (PS3.4 Table
// K.6-1; IHE RAD TF-2 4.5, IHE-4: one reference whose UID is the study's).
const detachedStudyManagement = "1.2.840.10008.3.1.2.3.1"

// Step is a scheduled procedure step read from the DICOM JSON a platform
// gives (PS3.18 F.2): its attributes, made whole, and what the store keeps
// of it in the clear.
type Step struct {
	// JSON is its attributes as DICOM JSON, with a Study Instance UID and a
	// Referenced Study Sequence filled when it named none.
	JSON string
	// StudyUID is its Study Instance UID, as the modality writes it into
	// the images.
	StudyUID string
	// Modality, Stations, StartDate and StartTime are its SPS item's
	// Modality, Scheduled Station AE Titles and start date and time.
	Modality  string
	Stations  []string
	StartDate string
	StartTime string
}

// ParseStep reads a step from DICOM JSON. A step whose JSON does not read,
// that is longer than tenant.MaxWorklistStepBytes, or that lacks a type 1
// key of Table K.6-1 the worklist answers (Patient's Name, Patient ID,
// Requested Procedure ID, and in one SPS item Modality, SPS Start Date and
// Time and SPS ID) is an Invalid error naming the attribute, never a value.
// A Study Instance UID (2.25, from a UUID) and a Referenced Study Sequence
// naming it are filled when missing.
func ParseStep(text string) (Step, error) {
	if len(text) > tenant.MaxWorklistStepBytes {
		return Step{}, fault.New(fault.Invalid, "a step's attributes are at most 32 KiB of DICOM JSON")
	}
	ds, err := readStepJSON(text)
	if err != nil {
		return Step{}, fault.New(fault.Invalid, "a step's attributes are an object of the DICOM JSON model (PS3.18 F.2)")
	}
	sps, err := spsItem(ds)
	if err != nil {
		return Step{}, err
	}
	for _, k := range []struct {
		ds   *dataset.Dataset
		t    tag.Tag
		name string
	}{{ds, tagPatientName, "Patient's Name (0010,0010)"}, {ds, tagPatientID, "Patient ID (0010,0020)"},
		{ds, tagRequestedProcedureID, "Requested Procedure ID (0040,1001)"}, {sps, tagModality, "Modality (0008,0060)"},
		{sps, tagSPSStartDate, "Scheduled Procedure Step Start Date (0040,0002)"},
		{sps, tagSPSStartTime, "Scheduled Procedure Step Start Time (0040,0003)"}, {sps, tagSPSID, "Scheduled Procedure Step ID (0040,0009)"}} {
		if v, _ := Text(k.ds, k.t); v == "" {
			return Step{}, fault.New(fault.Invalid, "a step holds "+k.name+", a type 1 key of PS3.4 Table K.6-1")
		}
	}
	s := Step{}
	s.Modality, _ = Text(sps, tagModality)
	s.StartDate, _ = Text(sps, tagSPSStartDate)
	s.StartTime, _ = Text(sps, tagSPSStartTime)
	if stations, _ := Text(sps, tagStationAETitle); stations != "" {
		for _, st := range strings.Split(stations, `\`) {
			if st = strings.TrimSpace(st); st != "" {
				s.Stations = append(s.Stations, st)
			}
		}
	}
	s.StudyUID, _ = Text(ds, tagStudyInstanceUID)
	if s.StudyUID == "" {
		s.StudyUID = uid.Generate()
		ds.Remove(tagStudyInstanceUID)
		if err := ds.Add(dataelem.NewDataElement(tagStudyInstanceUID, dataelem.UI, s.StudyUID)); err != nil {
			return Step{}, fault.Wrap(fault.Internal, err, "the step's Study Instance UID could not be set")
		}
	}
	if !ds.Contains(tagReferencedStudySeq) {
		ref := dataset.NewDataset()
		_ = ref.Add(dataelem.NewDataElement(tagReferencedSOPClass, dataelem.UI, detachedStudyManagement))
		_ = ref.Add(dataelem.NewDataElement(tagReferencedSOPInstance, dataelem.UI, s.StudyUID))
		if err := ds.AddSequence(tagReferencedStudySeq, sequence.NewFromItems(ref)); err != nil {
			return Step{}, fault.Wrap(fault.Internal, err, "the step's Referenced Study Sequence could not be set")
		}
	}
	// The stored step keeps the values as given; the clear columns are
	// checked as the store keeps them, so a value outside their rule (a
	// modality in lower case, a time not of TM) is refused here, naming
	// the attribute.
	probe := tenant.WorklistStep{ID: "probe", Status: tenant.WorklistScheduled, Modality: s.Modality, Stations: s.Stations,
		StartDate: s.StartDate, StartTime: s.StartTime, JoinKey: strings.Repeat("0", 64), JoinKeyAsReceived: strings.Repeat("0", 64),
		Sealed: []byte{1}, Created: probeTime, RemoveAt: probeTime}
	if err := probe.Validate(); err != nil {
		return Step{}, fault.Wrap(fault.Invalid, err, "the step's SPS item: "+fault.Message(err))
	}
	if err := tenant.ValidateStudyUID(s.StudyUID); err != nil {
		return Step{}, fault.Wrap(fault.Invalid, err, "the step's Study Instance UID (0020,000D) is not a UID")
	}
	out, err := ds.ToDICOMJSONString()
	if err != nil {
		return Step{}, fault.Wrap(fault.Invalid, err, "the step's attributes could not be written as DICOM JSON")
	}
	if len(out) > tenant.MaxWorklistStepBytes {
		return Step{}, fault.New(fault.Invalid, "a step's attributes are at most 32 KiB of DICOM JSON")
	}
	s.JSON = out
	return s, nil
}

// spsItem returns a step's one Scheduled Procedure Step Sequence item
// (PS3.4 K.6.1.2.1: the sequence holds a single item), or an Invalid error.
func spsItem(ds *dataset.Dataset) (*dataset.Dataset, error) {
	seq, err := ds.GetSequence(tagSPSSequence)
	if err != nil || seq.Length() != 1 {
		return nil, fault.New(fault.Invalid, "a step holds a Scheduled Procedure Step Sequence (0040,0100) of exactly one item")
	}
	item, ok := seq.Items()[0].(*dataset.Dataset)
	if !ok {
		return nil, fault.New(fault.Invalid, "a step's Scheduled Procedure Step Sequence item is a data set")
	}
	return item, nil
}

// Text returns an attribute's text without its padding, and whether the
// data set holds it: a person's name in its DICOM form.
func Text(ds *dataset.Dataset, t tag.Tag) (string, bool) {
	e, ok := ds.Get(t)
	if !ok {
		return "", false
	}
	v, err := ds.GetTextValue(t)
	if err != nil {
		switch x := e.GetValue().(type) {
		case string:
			v = x
		case []string:
			v = strings.Join(x, `\`)
		case []byte:
			pn, perr := ds.GetPersonName(t)
			if perr != nil || pn == nil {
				return "", true
			}
			v = pn.String()
		default:
			return "", true
		}
	}
	// A UID is padded to an even length with a NUL, other text with a space
	// (PS3.5 6.2): neither is part of the value.
	return strings.TrimSpace(strings.TrimRight(v, "\x00")), true
}

// JoinKeys returns the join keys of a step's Study Instance UID under the
// tenant's UID key: HMAC-SHA-256 of the UID a receiver that de-identifies
// archives it under (its keyed remapping), and of the UID itself, as a
// receiver that archives as received keeps it.
func JoinKeys(uidKey []byte, studyUID string) (remapped, asReceived string) {
	return JoinKey(uidKey, engine.RemapUID(uidKey, studyUID)), JoinKey(uidKey, studyUID)
}

// JoinKey returns the join key of an archived Study Instance UID: what a
// study's Study Instance UID, or an MPPS's, finds its step by. The prefix keeps it
// apart from a UID remapped under the same key.
func JoinKey(uidKey []byte, archivedStudyUID string) string {
	m := hmac.New(sha256.New, uidKey)
	m.Write([]byte("worklist\x00"))
	m.Write([]byte(archivedStudyUID))
	return hex.EncodeToString(m.Sum(nil))
}

// readStepJSON reads a step's attributes, DICOM JSON (PS3.18 F.2), with the
// library's warnings discarded: a step is read on every worklist query and
// every change, and a retired attribute in it, which the library warns of on
// its package logger, would otherwise fill the server's log once per read.
// What is wrong with a step is answered by the checks that follow, not
// logged.
func readStepJSON(text string) (*dataset.Dataset, error) {
	ds := dataset.NewDataset()
	quiet := config.WithLogger(context.Background(), slog.New(slog.DiscardHandler))
	if err := ds.FromDICOMJSONStringWithContext(quiet, text); err != nil {
		return nil, err
	}
	return ds, nil
}
