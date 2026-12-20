// SPDX-License-Identifier: Apache-2.0

package auditmsg

import (
	"encoding/base64"
	"encoding/xml"
	"strings"
)

// The types below are the elements and attributes of PS3.15 A.5.1.1's schema,
// in the order the schema's sequence gives them, so encoding/xml writes a
// message a validating reader accepts.

// auditMessage is the schema's AuditMessage root.
type auditMessage struct {
	XMLName      xml.Name            `xml:"AuditMessage"`
	Event        eventIdentification `xml:"EventIdentification"`
	Participants []activeParticipant `xml:"ActiveParticipant"`
	Source       auditSource         `xml:"AuditSourceIdentification"`
	Objects      []participantObject `xml:"ParticipantObjectIdentification"`
}

// codedValue is the schema's CodedValueType: csd-code, codeSystemName and
// originalText are required, displayName is optional (PS3.15 A.5.1.1).
type codedValue struct {
	Code     string `xml:"csd-code,attr"`
	System   string `xml:"codeSystemName,attr"`
	Display  string `xml:"displayName,attr,omitempty"`
	Original string `xml:"originalText,attr"`
}

// eventIdentification is the schema's EventIdentificationContents.
type eventIdentification struct {
	ID          codedValue   `xml:"EventID"`
	TypeCodes   []codedValue `xml:"EventTypeCode"`
	Description string       `xml:"EventOutcomeDescription,omitempty"`
	Action      string       `xml:"EventActionCode,attr,omitempty"`
	DateTime    string       `xml:"EventDateTime,attr"`
	Outcome     string       `xml:"EventOutcomeIndicator,attr"`
}

// activeParticipant is the schema's ActiveParticipantContents.
type activeParticipant struct {
	Roles         []codedValue `xml:"RoleIDCode"`
	UserID        string       `xml:"UserID,attr"`
	AlternativeID string       `xml:"AlternativeUserID,attr,omitempty"`
	UserName      string       `xml:"UserName,attr,omitempty"`
	IsRequestor   bool         `xml:"UserIsRequestor,attr"`
	AccessPointID string       `xml:"NetworkAccessPointID,attr,omitempty"`
	AccessPointTy string       `xml:"NetworkAccessPointTypeCode,attr,omitempty"`
}

// auditSource is the schema's AuditSourceIdentificationContents.
type auditSource struct {
	ID    string          `xml:"AuditSourceID,attr"`
	Types []sourceTypeVal `xml:"AuditSourceTypeCode"`
}

// sourceTypeVal is an AuditSourceTypeCode: the single digit of PS3.15
// A.5.1.2.1.
type sourceTypeVal struct {
	Code string `xml:"csd-code,attr"`
}

// valuePair is the schema's ValuePair: its value is base64, so a text with
// markup in it cannot break a message.
type valuePair struct {
	Type  string `xml:"type,attr"`
	Value string `xml:"value,attr"`
}

// participantObject is the schema's ParticipantObjectIdentificationContents.
// Exactly one of Name and Query is set: the schema takes one or the other. A
// query is a pointer so an empty one is still written.
type participantObject struct {
	IDType    codedValue  `xml:"ParticipantObjectIDTypeCode"`
	Name      string      `xml:"ParticipantObjectName,omitempty"`
	Query     *string     `xml:"ParticipantObjectQuery"`
	Details   []valuePair `xml:"ParticipantObjectDetail"`
	ID        string      `xml:"ParticipantObjectID,attr"`
	TypeCode  string      `xml:"ParticipantObjectTypeCode,attr,omitempty"`
	TypeRole  string      `xml:"ParticipantObjectTypeCodeRole,attr,omitempty"`
	Lifecycle string      `xml:"ParticipantObjectDataLifeCycle,attr,omitempty"`
}

// pair returns a ValuePair of a text, base64 encoded as the schema asks.
func pair(typ, value string) valuePair {
	return valuePair{Type: typ, Value: b64(value)}
}

// b64 returns s as the xsd:base64Binary the schema's query and detail values
// are.
func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// ptr returns a pointer to s.
func ptr(s string) *string { return &s }

// token returns s as one line with its white space collapsed, the form the
// schema's xsd:token needs, and "-" for an empty text, since an attribute the
// schema requires cannot be empty in a useful message.
func token(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return "-"
	}
	return s
}

// dcm returns a code of the DICOM controlled terminology (PS3.16 CID 400,
// 401, 402, 403 and the Audit Event ID value set of PS3.15 A.5.1.2).
func dcm(code, meaning string) codedValue {
	return codedValue{Code: code, System: "DCM", Display: meaning, Original: meaning}
}

// rfc3881 returns a code of the RFC 3881 value sets the schema's
// ParticipantObjectIDTypeCode takes (1 MRN ... 12 URI).
func rfc3881(code, meaning string) codedValue {
	return codedValue{Code: code, System: "RFC-3881", Display: meaning, Original: meaning}
}

// local returns a code nopacs defines for a participant object the standard's
// value sets have no code for; its system says so. The system, and the name
// nopacs takes part under, keep the capitals of the first release: a
// repository that filters audit messages compares them exactly.
func local(code, meaning string) codedValue {
	return codedValue{Code: code, System: "NoPACs", Display: meaning, Original: meaning}
}
