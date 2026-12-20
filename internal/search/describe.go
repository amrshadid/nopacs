// SPDX-License-Identifier: Apache-2.0

package search

import (
	"fmt"

	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/query"
)

// Kinds an attribute or a catalog field can be described as. A person's
// name and a code are told apart from plain text because a person's name is
// matched by each of its component groups (PS3.5 6.2) and a code is a short
// word from a list the standard or the site keeps.
const (
	// KindText is free text.
	KindText = "text"
	// KindCode is a short coded word (a DICOM CS value).
	KindCode = "code"
	// KindPersonName is a person's name (a DICOM PN value).
	KindPersonName = "person name"
	// KindNumber is a number.
	KindNumber = "number"
	// KindDate is a calendar day.
	KindDate = "date"
	// KindTime is a time of day.
	KindTime = "time"
	// KindDateTime is a day and a time.
	KindDateTime = "date and time"
	// KindUID is a unique identifier (a DICOM UI value, PS3.5 9.1): digits
	// and dots, compared exactly.
	KindUID = "UID"
)

// Description says what a field a search can name holds, for a person
// choosing one: the keyword or catalog field it is named by, its kind, one
// line of plain words, and an example value as a condition writes it.
type Description struct {
	// Field is the attribute's keyword or the catalog field's name.
	Field string
	// Kind is one of the Kind constants.
	Kind string
	// Text is one line saying what the field holds.
	Text string
	// Example is a value of the field as a condition writes it.
	Example string
	// Level is the level that holds the field: "series" for an attribute, the
	// catalog field's own level otherwise.
	Level string
	// Multi says a series or row may hold several values of the field.
	Multi bool
	// Aliases are the other names a condition may give the field: each
	// DICOM attribute that names its value, by keyword and by tag
	// ("StudyInstanceUID", "(0020,000D)"). An alias kept to one level is
	// named there only; AliasLevel says which.
	Aliases []string
	// AliasLevel is the one level the aliases are named at, "" when they are
	// named wherever the field is.
	AliasLevel string
}

// Kind returns the attribute's kind: a person's name or a code by the
// attribute's value representation in the data dictionary, otherwise by the
// type of its column.
func (a Attribute) Kind() string {
	switch tag.Tag(a.Tag()).GetVR() {
	case "PN":
		return KindPersonName
	case "CS":
		return KindCode
	}
	return columnKind(a.Type)
}

// columnKind returns the kind of a column type.
func columnKind(t query.ColumnType) string {
	switch t {
	case query.TypeNumber:
		return KindNumber
	case query.TypeDate:
		return KindDate
	case query.TypeTime:
		return KindTime
	case query.TypeDateTime, query.TypeTimestamp:
		// A timestamp is shown as a day and a time (RFC 3339, UTC).
		return KindDateTime
	}
	return KindText
}

// catalogFields describe the fields of the catalog a search can name, in
// the order Descriptions lists them; each is a column of the registry.
var catalogFields = []Description{
	{Field: "study.date", Kind: KindDate, Level: "study", Text: "The day of the study (its Study Date).", Example: "2024-03-15"},
	{Field: "study.receiver", Kind: KindText, Level: "study", Text: "The name of the receiver the study arrived through.", Example: "scanner-a"},
	{Field: "calling_ae", Kind: KindText, Level: "study", Text: "The application entity title of the sender of the study's files.", Example: "MR_SCANNER_1"},
	{Field: "called_ae", Kind: KindText, Level: "study", Text: "The application entity title the files were sent to.", Example: "NOPACS"},
	{Field: "patient.label", Kind: KindText, Level: "patient", Text: "The patient's label in the archive.", Example: "pat-0042"},
	{Field: "study.label", Kind: KindText, Level: "study", Text: "The study's label in the archive.", Example: "stu-0007"},
	{Field: "series.label", Kind: KindText, Level: "series", Text: "The series' label in the archive.", Example: "ser-0003"},
	{Field: "study.study_uid", Kind: KindUID, Level: "study", Text: "The study's Study Instance UID, as archived.", Example: "1.2.826.0.1.3680043.8.498.1"},
	{Field: "series.series_uid", Kind: KindUID, Level: "series", Text: "The series' Series Instance UID, as archived.", Example: "1.2.826.0.1.3680043.8.498.2"},
	{Field: "patient.created", Kind: KindDateTime, Level: "patient", Text: "When the oldest study the patient holds now was first archived; a search sorts by it, never compares it.", Example: "2024-03-15T09:30:00Z"},
	{Field: "study.created", Kind: KindDateTime, Level: "study", Text: "When the oldest series the study holds now was first archived; a search sorts by it, never compares it.", Example: "2024-03-15T09:30:00Z"},
	{Field: "series.created", Kind: KindDateTime, Level: "series", Text: "When the series was first archived; a search sorts by it, no condition compares it.", Example: "2024-03-15T09:30:00Z"},
	// Each level holds its own topics: Level names the topmost, as an
	// attribute held by series and instances names the series.
	{Field: TopicField, Kind: KindCode, Level: "patient", Multi: true, Text: "A name a person attached to the row; a patient, a study and a series each hold their own.", Example: "trial-x"},
}

// Descriptions returns what every field a search can name holds: the
// catalog fields first, then each attribute in column order, each with its
// aliases. It is the one place the descriptions are kept; the registry's
// columns and these entries are checked against each other by a test.
func Descriptions() []Description {
	out := append([]Description(nil), catalogFields...)
	for _, a := range attributes {
		out = append(out, Description{Field: a.Keyword, Kind: a.Kind(), Level: "series", Text: a.Description, Example: a.Example, Multi: a.Multi})
	}
	for i := range out {
		for _, al := range aliases {
			if al.Target == out[i].Field {
				t := aliasTag(al)
				out[i].Aliases = append(out[i].Aliases, al.Field, fmt.Sprintf("(%04X,%04X)", t>>16, t&0xFFFF))
				out[i].AliasLevel = string(al.At)
			}
		}
	}
	return out
}
