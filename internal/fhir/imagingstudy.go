// SPDX-License-Identifier: Apache-2.0

// Package fhir writes a study of the catalog as an HL7 FHIR 4.0.1
// ImagingStudy resource (hl7.org/fhir/r4/imagingstudy.html), the body of a
// webhook of that format and what it puts on a FHIR server. One resource
// does not justify a FHIR library's size, so it is written here with
// encoding/json, and checked against an outside validator (a FHIR server's
// $validate) in the tests that reach one.
//
// What it holds is what the tenant archives: the archived Study, Series
// and SOP Instance UIDs, the archived study date, modality and series
// description, and the patient's and study's labels, so in a tenant that
// de-identifies it carries no original identifier. A study or series
// archived as received holds the sender's own values: unless the webhook is
// marked to carry them, Load leaves them out, and the resource names those
// parts by label and count only. The patient is a
// logical reference, by identifier, to the patient's label: no Patient
// resource is made or named, since the archive holds no person's record,
// and a platform joins the study to its own Patient by that identifier.
package fhir

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// The URIs a resource names.
const (
	// StudyIdentifierSystem is the system of an ImagingStudy's identifier
	// that holds its Study Instance UID, written as "urn:oid:<uid>"
	// (FHIR 4.0.1 ImagingStudy, notes: "use urn:dicom:uid").
	StudyIdentifierSystem = "urn:dicom:uid"
	// ModalitySystem is the code system of DICOM's modalities (PS3.16 CID
	// 29, the value set ImagingStudy.modality is bound to).
	ModalitySystem = "http://dicom.nema.org/resources/ontology/DCM"
	// SOPClassSystem is the system of a SOP Class UID written as a URI,
	// "urn:oid:<uid>" (RFC 3986; FHIR 4.0.1 ImagingStudy.series.instance.sopClass).
	SOPClassSystem = "urn:ietf:rfc:3986"
	// StatusAvailable is the status of a study whose files the archive
	// holds and serves (FHIR 4.0.1 ImagingStudyStatus).
	StatusAvailable = "available"
	// StatusEnteredInError is the status of a study the archive no longer
	// holds, which a platform that cannot delete is told (FHIR 4.0.1
	// ImagingStudyStatus).
	StatusEnteredInError = "entered-in-error"
	// OtherModality is the code a series of no modality in the catalog is
	// written with: ImagingStudy.series.modality is required (1..1), and
	// DICOM's "OT" (Other, PS3.3 C.7.3.1.1.1) says nothing more than that.
	OtherModality = "OT"
	// EndpointConnectionSystem is the code system of an Endpoint's
	// connectionType (FHIR 4.0.1 Endpoint.connectionType, example binding
	// to the endpoint-connection-type value set).
	EndpointConnectionSystem = "http://terminology.hl7.org/CodeSystem/endpoint-connection-type"
	// EndpointConnectionDICOMweb is the connection type of a DICOMweb
	// WADO-RS service, the one that serves a study's instances and frames.
	EndpointConnectionDICOMweb = "dicom-wado-rs"
	// EndpointPayloadSystem is the code system of an Endpoint's
	// payloadType (FHIR 4.0.1 Endpoint.payloadType, example binding to the
	// endpoint-payload-type value set).
	EndpointPayloadSystem = "http://terminology.hl7.org/CodeSystem/endpoint-payload-type"
	// EndpointPayloadAny says the endpoint serves any payload: payloadType
	// is required (1..*), and a WADO-RS root serves DICOM objects, metadata
	// and renderings rather than one document type a code of that value set
	// could name.
	EndpointPayloadAny = "any"
	// endpointID is the id of the contained Endpoint that
	// ImagingStudy.endpoint refers to as "#dicomweb".
	endpointID = "dicomweb"
	// maxUnsignedInt is the largest FHIR unsignedInt (FHIR 4.0.1 datatypes:
	// a 32-bit signed integer that is not negative); an instance number
	// past it is left out.
	maxUnsignedInt = 1<<31 - 1
)

// IDSystem returns the system of the identifier that holds a study's
// stable id in a tenant: "urn:nopacs:<tenant>:study-id". The id is kept
// by every relabel and move, where the label is not, so a platform follows
// the study by it, and it is random, never a value of the data.
func IDSystem(tenantName string) string {
	return "urn:nopacs:" + tenantName + ":study-id"
}

// StudyIDCondition returns the search token that names a study by the
// study's stable id.
func StudyIDCondition(tenantName, studyID string) string {
	return IDSystem(tenantName) + "|" + studyID
}

// LabelSystem returns the system of the identifiers of a tenant's labels at
// a level ("patient" or "study"): "urn:nopacs:<tenant>:<level>", so a
// label of one tenant is never taken for another tenant's.
func LabelSystem(tenantName, level string) string {
	return "urn:nopacs:" + tenantName + ":" + level
}

// StudyUIDCondition returns the search token that names a study by its Study
// Instance UID ("identifier" with a token of system and value, FHIR 4.0.1
// search, token parameters).
func StudyUIDCondition(studyUID string) string {
	return StudyIdentifierSystem + "|urn:oid:" + studyUID
}

// StudyCondition returns the search token that names a study by the
// tenant's study label (its secondary identifier).
func StudyCondition(tenantName, patientLabel, studyLabel string) string {
	return LabelSystem(tenantName, "study") + "|" + patientLabel + "/" + studyLabel
}

// Conditions returns the "identifier" values a conditional update of s
// names, each a parameter of its own, which a FHIR server joins with AND
// (FHIR 4.0.1 search: a parameter repeated is AND): the study's stable id
// in the tenant when s holds it, else the tenant's study label, so two
// tenants that archive one Study Instance UID never overwrite each other's
// resource and a relabel or a move updates the resource it made rather
// than making another; and the Study Instance UID when s holds it.
func Conditions(s Study) []string {
	out := []string{StudyCondition(s.Tenant, s.PatientLabel, s.StudyLabel)}
	if s.StudyID != "" {
		out = []string{StudyIDCondition(s.Tenant, s.StudyID)}
	}
	if s.UID != "" {
		out = append([]string{StudyUIDCondition(s.UID)}, out...)
	}
	return out
}

// Study is what an ImagingStudy is written from: one study of a tenant as
// the catalog holds it.
type Study struct {
	// Tenant names the tenant, the namespace of its labels.
	Tenant string
	// PatientLabel and StudyLabel place it.
	PatientLabel, StudyLabel string
	// StudyID is the study's stable id in the tenant, written as an
	// identifier of system IDSystem; empty for none.
	StudyID string
	// UID is its Study Instance UID as archived; empty when it is left out
	// (a study archived as received), and the resource is then named by
	// its study label alone.
	UID string
	// StudyDate is its study date as archived, "YYYYMMDD", or empty.
	StudyDate string
	// Series are its series, in the order written.
	Series []Series
	// SeriesLeftOut and InstancesLeftOut count the series, and their
	// instances, left out of Series (archived as received): counted in the
	// totals, which name no value.
	SeriesLeftOut    int
	InstancesLeftOut int64
	// DICOMwebBase is the absolute URL of the tenant's DICOMweb root, which
	// the resource names as its study access endpoint so a FHIR client can
	// fetch the images; empty names none, and the resource is then what it
	// was without the field.
	DICOMwebBase string
}

// Series is one series of a Study.
type Series struct {
	// UID is its Series Instance UID as archived.
	UID string
	// Number is its Series Number, when HasNumber and not negative.
	Number int32
	// HasNumber says it has one.
	HasNumber bool
	// Modality is its modality, or empty.
	Modality string
	// Description is its series description, or empty.
	Description string
	// Instances is how many instances it holds.
	Instances int64
	// Listed are its instances, each with its SOP class; empty when they
	// are not listed (a study too large to list, or a series whose classes
	// cannot be read), which ImagingStudy allows (series.instance 0..*).
	Listed []Instance
}

// Instance is one instance of a Series.
type Instance struct {
	// UID is its SOP Instance UID as archived.
	UID string
	// SOPClass is its SOP Class UID.
	SOPClass string
	// Number is its Instance Number, when HasNumber and not negative.
	Number int64
	// HasNumber says it has one.
	HasNumber bool
}

// The resource's parts, in FHIR 4.0.1's JSON form (hl7.org/fhir/r4/json.html):
// an absent value is left out, never null.
type (
	coding struct {
		System string `json:"system"`
		Code   string `json:"code"`
	}
	identifier struct {
		Use    string `json:"use,omitempty"`
		System string `json:"system"`
		Value  string `json:"value"`
	}
	reference struct {
		Type       string     `json:"type,omitempty"`
		Identifier identifier `json:"identifier"`
	}
	instanceJSON struct {
		UID      string `json:"uid"`
		SOPClass coding `json:"sopClass"`
		Number   *int64 `json:"number,omitempty"`
	}
	seriesJSON struct {
		UID               string         `json:"uid"`
		Number            *int32         `json:"number,omitempty"`
		Modality          *coding        `json:"modality,omitempty"`
		Description       string         `json:"description,omitempty"`
		NumberOfInstances int64          `json:"numberOfInstances"`
		Instance          []instanceJSON `json:"instance,omitempty"`
	}
	codeableConcept struct {
		Coding []coding `json:"coding"`
	}
	// endpointJSON is a contained Endpoint (FHIR 4.0.1 Endpoint: status,
	// connectionType, payloadType and address are required).
	endpointJSON struct {
		ResourceType   string            `json:"resourceType"`
		ID             string            `json:"id"`
		Status         string            `json:"status"`
		ConnectionType coding            `json:"connectionType"`
		PayloadType    []codeableConcept `json:"payloadType"`
		Address        string            `json:"address"`
	}
	resourceRef struct {
		Reference string `json:"reference"`
	}
	imagingStudy struct {
		ResourceType string         `json:"resourceType"`
		Contained    []endpointJSON `json:"contained,omitempty"`
		Identifier   []identifier   `json:"identifier"`
		Status       string         `json:"status"`
		Modality     []coding       `json:"modality,omitempty"`
		// Subject is the Patient the study is of: FHIR names the element
		// ImagingStudy.subject (1..1), whatever the archive calls the level.
		Subject reference `json:"subject"`
		Started string    `json:"started,omitempty"`
		// Endpoint is the study's access endpoint (ImagingStudy.endpoint,
		// 0..*), which applies to every series that names none of its own.
		Endpoint          []resourceRef `json:"endpoint,omitempty"`
		NumberOfSeries    int           `json:"numberOfSeries"`
		NumberOfInstances int64         `json:"numberOfInstances"`
		Series            []seriesJSON  `json:"series,omitempty"`
	}
)

// errNoStudy is a study without the parts an ImagingStudy needs.
var errNoStudy = errors.New("fhir: a study is written with its tenant and its labels")

// ImagingStudy returns s as an HL7 FHIR 4.0.1 ImagingStudy in JSON
// (application/fhir+json): the Study Instance UID as its official
// identifier when s holds it, the study's stable id as its usual one
// when s holds it, the study's label as a secondary one,
// status available, the modalities of its series each once, the patient by
// identifier, started from the study date, the counts, and each series with
// its instances when listed. withInstances false leaves every series' list
// of instances out, for a body that would be too large with them.
func ImagingStudy(s Study, withInstances bool) ([]byte, error) {
	if s.Tenant == "" || s.PatientLabel == "" || s.StudyLabel == "" {
		return nil, errNoStudy
	}
	r := imagingStudy{
		ResourceType: "ImagingStudy",
		Status:       StatusAvailable,
		Subject:      reference{Type: "Patient", Identifier: identifier{System: LabelSystem(s.Tenant, "patient"), Value: s.PatientLabel}},
		Started:      started(s.StudyDate),
		// The series left out are counted: a count names no value.
		NumberOfSeries:    len(s.Series) + s.SeriesLeftOut,
		NumberOfInstances: s.InstancesLeftOut,
	}
	if base := strings.TrimRight(s.DICOMwebBase, "/"); base != "" {
		// Contained, so the resource stands alone: a receiving FHIR server
		// needs no Endpoint of its own to resolve the reference. One
		// endpoint at the study applies to all its series (ImagingStudy.endpoint),
		// so no series names one.
		r.Contained = []endpointJSON{{ResourceType: "Endpoint", ID: endpointID, Status: "active",
			ConnectionType: coding{System: EndpointConnectionSystem, Code: EndpointConnectionDICOMweb},
			PayloadType:    []codeableConcept{{Coding: []coding{{System: EndpointPayloadSystem, Code: EndpointPayloadAny}}}},
			Address:        base}}
		r.Endpoint = []resourceRef{{Reference: "#" + endpointID}}
	}
	if s.UID != "" {
		r.Identifier = append(r.Identifier, identifier{Use: "official", System: StudyIdentifierSystem, Value: "urn:oid:" + s.UID})
	}
	if s.StudyID != "" {
		r.Identifier = append(r.Identifier, identifier{Use: "usual", System: IDSystem(s.Tenant), Value: s.StudyID})
	}
	r.Identifier = append(r.Identifier, identifier{Use: "secondary", System: LabelSystem(s.Tenant, "study"), Value: s.PatientLabel + "/" + s.StudyLabel})
	seen := map[string]bool{}
	for _, se := range s.Series {
		r.NumberOfInstances += se.Instances
		out := seriesJSON{UID: se.UID, Description: se.Description, NumberOfInstances: se.Instances}
		if se.HasNumber && se.Number >= 0 {
			n := se.Number
			out.Number = &n
		}
		m := strings.TrimSpace(se.Modality)
		if m == "" {
			m = OtherModality
		}
		out.Modality = &coding{System: ModalitySystem, Code: m}
		if !seen[m] {
			seen[m] = true
			r.Modality = append(r.Modality, coding{System: ModalitySystem, Code: m})
		}
		if withInstances {
			for _, in := range se.Listed {
				ij := instanceJSON{UID: in.UID, SOPClass: coding{System: SOPClassSystem, Code: "urn:oid:" + in.SOPClass}}
				if in.HasNumber && in.Number >= 0 && in.Number <= maxUnsignedInt {
					n := in.Number
					ij.Number = &n
				}
				out.Instance = append(out.Instance, ij)
			}
		}
		r.Series = append(r.Series, out)
	}
	return json.Marshal(r)
}

// Removed returns the ImagingStudy of a study the archive no longer holds, as
// a notification: the identifiers it was sent with and the status
// entered-in-error, with no series or instance. The patient is the study's
// label at the removal.
func Removed(s Study) ([]byte, error) {
	if s.Tenant == "" || s.PatientLabel == "" || s.StudyLabel == "" {
		return nil, errNoStudy
	}
	r := imagingStudy{
		ResourceType: "ImagingStudy",
		Status:       StatusEnteredInError,
		Subject:      reference{Type: "Patient", Identifier: identifier{System: LabelSystem(s.Tenant, "patient"), Value: s.PatientLabel}},
	}
	if s.StudyID != "" {
		r.Identifier = append(r.Identifier, identifier{Use: "usual", System: IDSystem(s.Tenant), Value: s.StudyID})
	}
	r.Identifier = append(r.Identifier, identifier{Use: "secondary", System: LabelSystem(s.Tenant, "study"), Value: s.PatientLabel + "/" + s.StudyLabel})
	return json.Marshal(r)
}

// started returns a study date "YYYYMMDD" (DA, PS3.5 6.2) as a FHIR
// dateTime "YYYY-MM-DD" (a date alone is a dateTime of that precision), or
// empty for none or one that is not a date that exists, which a server's
// validator would refuse.
func started(d string) string {
	t, err := time.Parse("20060102", d)
	if err != nil || t.Year() < 1 {
		return ""
	}
	return t.Format("2006-01-02")
}
