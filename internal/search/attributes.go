// SPDX-License-Identifier: Apache-2.0

// Package search is the search tables of a tenant: the registry of the
// attributes a series' row holds a column for, the row built from a file's
// header, and the SQL and DDL that write and read it.
package search

import (
	"strings"
	"sync"

	"github.com/amrshadid/nopacs/internal/query"
)

// Attribute is one DICOM attribute the search table holds a column for. The
// table describes a series by one of its files, the one with the lowest SOP
// Instance UID, so an attribute here is one a series keeps the same across
// its files (PS3.3 C.7.3.1 Series, C.7.5 Equipment, C.7.6.1 General Study
// and the acquisition parameters of its images).
type Attribute struct {
	// Keyword is the attribute's PS3.6 keyword, as a condition names it.
	Keyword string
	// Type is the type of its column.
	Type query.ColumnType
	// Folded says a text attribute also keeps its folded form
	// (query.Fold) in a second column, so a case- and accent-blind
	// comparison is an index probe.
	Folded bool
	// Trigram says the folded column also has a trigram index: contains,
	// words and patterns. Only a folded attribute can.
	Trigram bool
	// Multi says the attribute may hold several values (VM greater than
	// one, or a person's name with component groups): each value is a row
	// of the attribute's values table, not a column of the series' row.
	Multi bool
	// Description is one line, in plain words, saying what the attribute
	// holds: what a person choosing a field to search on reads.
	Description string
	// Example is a value of the attribute as a condition writes it.
	Example string
	// UID says the attribute holds a unique identifier (PS3.5 9.1): text of
	// digits and dots, with no case or accent, so it has no folded column
	// and is compared exactly (query.Column.UID).
	UID bool
	// level is the level whose search table holds the attribute: the zero
	// level for the series' row, query.LevelInstance for an instance's.
	level query.Level
	// unindexed says the instance table keeps no index of the attribute's
	// column: a value most instances lack (Number of Frames, Echo Numbers,
	// Temporal Position Identifier), searched with other conditions that
	// narrow the rows first, for which an index costs more space than it
	// saves time.
	unindexed bool
}

// attributes are the attributes the search table holds, in column order.
// The order is part of the table: a column added is added at the end.
var attributes = []Attribute{
	{Keyword: "Modality", Type: query.TypeText, Folded: true, Description: "The kind of equipment that made the series, as a DICOM code.", Example: "MR"},
	{Keyword: "SeriesDescription", Type: query.TypeText, Folded: true, Trigram: true, Description: "The free text the operator gave the series (its Series Description).", Example: "T1 axial"},
	{Keyword: "SeriesNumber", Type: query.TypeNumber, Description: "The number that tells a study's series apart.", Example: "3"},
	{Keyword: "ProtocolName", Type: query.TypeText, Folded: true, Trigram: true, Description: "The name of the acquisition protocol.", Example: "t1_mprage_sag"},
	{Keyword: "StudyDescription", Type: query.TypeText, Folded: true, Trigram: true, Description: "The free text describing the whole study.", Example: "Brain without contrast"},
	{Keyword: "BodyPartExamined", Type: query.TypeText, Folded: true, Description: "The part of the body the series covers, as a DICOM code.", Example: "HEAD"},
	{Keyword: "Manufacturer", Type: query.TypeText, Folded: true, Description: "The maker of the equipment.", Example: "Siemens"},
	{Keyword: "ManufacturerModelName", Type: query.TypeText, Folded: true, Description: "The model name of the equipment.", Example: "Skyra"},
	{Keyword: "StationName", Type: query.TypeText, Folded: true, Description: "The name the site gave the scanner.", Example: "MR1"},
	{Keyword: "SequenceName", Type: query.TypeText, Folded: true, Description: "The name of the pulse sequence.", Example: "tfl3d1"},
	{Keyword: "PatientSex", Type: query.TypeText, Description: "The patient's sex as the file holds it: M, F or O.", Example: "F"},
	{Keyword: "PatientAge", Type: query.TypeText, Description: "The patient's age as the file holds it: three digits and a unit (D, W, M or Y).", Example: "034Y"},
	{Keyword: "MagneticFieldStrength", Type: query.TypeNumber, Description: "The strength of the scanner's magnet, in tesla.", Example: "3"},
	{Keyword: "SliceThickness", Type: query.TypeNumber, Description: "The thickness of a slice, in millimeters.", Example: "1.2"},
	{Keyword: "RepetitionTime", Type: query.TypeNumber, Description: "The time between pulses, in milliseconds.", Example: "2300"},
	{Keyword: "EchoTime", Type: query.TypeNumber, Description: "The time to the echo, in milliseconds.", Example: "2.98"},
	{Keyword: "FlipAngle", Type: query.TypeNumber, Description: "The flip angle of the pulse, in degrees.", Example: "9"},
	{Keyword: "AcquisitionDate", Type: query.TypeDate, Description: "The day the series was acquired.", Example: "2024-03-15"},
	{Keyword: "AcquisitionDateTime", Type: query.TypeDateTime, Description: "The day and time the series was acquired.", Example: "2024-03-15T09:30:00"},
	{Keyword: "ImageType", Type: query.TypeText, Folded: true, Multi: true, Description: "What the images are: each part of the value is one entry, such as ORIGINAL.", Example: "ORIGINAL"},
	{Keyword: "ScanningSequence", Type: query.TypeText, Folded: true, Multi: true, Description: "The kind of sequence used, as DICOM codes: each part of the value is one entry.", Example: "GR"},
	{Keyword: "OperatorsName", Type: query.TypeText, Folded: true, Multi: true, Description: "The name of each operator of the equipment.", Example: "Smith^Jane"},
	{Keyword: "PatientName", Type: query.TypeText, Folded: true, Multi: true, Description: "The patient's name as the archive holds it after de-identification: each part of a name is matched.", Example: "Doe^Jane"},
	{Keyword: "PatientID", Type: query.TypeText, Folded: true, Description: "The patient's identifier as the archive holds it after de-identification.", Example: "SUBJ-0042"},
	{Keyword: "AccessionNumber", Type: query.TypeText, Folded: true, Description: "The number the site gave the order for the study.", Example: "A1234567"},
	{Keyword: "StudyID", Type: query.TypeText, Folded: true, Description: "The identifier the site gave the study.", Example: "S17"},
	{Keyword: "StudyTime", Type: query.TypeTime, Description: "The time of day the study began.", Example: "09:30:00"},
}

// Attributes returns the attributes the table holds, in column order.
func Attributes() []Attribute { return append([]Attribute(nil), attributes...) }

// Field returns the attribute as a condition's field, the form the
// registry keys it by.
func (a Attribute) Field() query.Field {
	f, err := query.ParseField(a.Keyword)
	if err != nil {
		// The keywords are constants of this package; one the grammar does
		// not read is a mistake caught by the registry's test.
		panic("search: " + a.Keyword + " is not a field: " + err.Error())
	}
	return f
}

// Tag returns the attribute's tag, from the data dictionary.
func (a Attribute) Tag() uint32 { return a.Field().Path[0].Tag }

// Column is the name of the attribute's exact column: its keyword in
// lower case with an underscore before each capital that follows a lower
// case letter or a digit, and before the last capital of a run of capitals
// followed by a lower case letter ("SliceThickness" is "slice_thickness",
// "SOPClassUID" is "sop_class_uid"). The names come from the keywords here,
// never from a condition's text.
func (a Attribute) Column() string { return snake(a.Keyword) }

// table returns the name of the search table that holds the attribute.
func (a Attribute) table() string {
	if a.level == query.LevelInstance {
		return InstanceTable
	}
	return SeriesTable
}

// FoldedColumn is the name of the folded column, "" for an attribute that
// has none.
func (a Attribute) FoldedColumn() string {
	if !a.Folded {
		return ""
	}
	return a.Column() + "_folded"
}

// Values is the name of the attribute's values table, "" for an attribute
// held in its level's row.
func (a Attribute) Values() string {
	if !a.Multi {
		return ""
	}
	return a.table() + "_" + a.Column()
}

// TrigramName is the name of the attribute's trigram structure on SQLite
// (an FTS5 table), "" for an attribute without one.
func (a Attribute) TrigramName() string {
	if !a.Trigram {
		return ""
	}
	return a.table() + "_" + a.Column() + "_fts"
}

// index returns the indexes the attribute's columns have: its exact column
// always, its folded one and its trigram structure when it has them.
func (a Attribute) index() query.Index {
	i := query.IndexExact
	if a.Folded {
		i |= query.IndexFolded
	}
	if a.Trigram {
		i |= query.IndexTrigram
	}
	return i
}

// snake returns a keyword in lower snake case.
func snake(k string) string {
	var b strings.Builder
	upper := func(c byte) bool { return 'A' <= c && c <= 'Z' }
	lower := func(c byte) bool { return 'a' <= c && c <= 'z' }
	for i := 0; i < len(k); i++ {
		c := k[i]
		if upper(c) {
			if i > 0 && (!upper(k[i-1]) || i+1 < len(k) && lower(k[i+1])) {
				b.WriteByte('_')
			}
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

// The names of the search tables. A series' row is SeriesTable; a search over
// series reads SeriesView, which adds the series' study and patient from the
// catalog, so a series moved to another study is found under it without
// the search table being written; the study and patient levels are the
// catalog's own tables.
const (
	// SeriesTable holds one row per series.
	SeriesTable = "series_search"
	// SeriesView is SeriesTable with the series' study and patient ids.
	SeriesView = "series_search_view"
	// NoSource is the source of a row written without a header: it sorts
	// after every SOP Instance UID, so the first header given replaces it.
	NoSource = "~"
)

var (
	registryOnce sync.Once
	registry     *query.Registry
)

// Registry returns the registry of every attribute and catalog field a
// search can name: the only source of the identifiers a compiled query
// holds. It is built once and shared.
func Registry() *query.Registry {
	registryOnce.Do(func() {
		r, err := query.NewRegistry(searchTables(), builtinColumns(), registryAliases()...)
		if err != nil {
			// The attributes are constants of this package; a registry
			// that does not build is a mistake caught by its test.
			panic("search: the registry does not build: " + err.Error())
		}
		registry = r
	})
	return registry
}

// builtinColumns returns the columns of every catalog field and built-in
// attribute: the registry's, which a tenant's extra attributes are added to
// (RegistryWith).
func builtinColumns() []query.Column {
	cols := []query.Column{
		// The study's catalog columns keep an absent value as empty
		// text (NOT NULL DEFAULT ''), never NULL.
		{Field: "study.date", Level: query.LevelStudy, Type: query.TypeDate, Exact: "study_date", Index: query.IndexExact, EmptyAbsent: true},
		{Field: "study.receiver", Level: query.LevelStudy, Type: query.TypeText, Exact: "receiver", Index: query.IndexExact, EmptyAbsent: true},
		{Field: "calling_ae", Level: query.LevelStudy, Type: query.TypeText, Exact: "calling_ae", Index: query.IndexExact, EmptyAbsent: true},
		{Field: "called_ae", Level: query.LevelStudy, Type: query.TypeText, Exact: "called_ae", Index: query.IndexExact, EmptyAbsent: true},
		// A label is ASCII and its folded form its letters in lower
		// case (label.Fold), which is what query.Fold makes of it, so
		// the catalog's folded column serves a folded comparison. Each
		// column has an index of its own (DDL).
		{Field: "patient.label", Level: query.LevelPatient, Type: query.TypeText, Exact: "label", Folded: "folded", Index: query.IndexExact | query.IndexFolded},
		{Field: "study.label", Level: query.LevelStudy, Type: query.TypeText, Exact: "label", Folded: "folded", Index: query.IndexExact | query.IndexFolded},
		{Field: "series.label", Level: query.LevelSeries, Type: query.TypeText, Exact: "label", Folded: "label_folded", Index: query.IndexExact | query.IndexFolded},
		// The unique keys of a study and a series (PS3.4 C.6.2.1.2,
		// C.6.1.1.4), each a column the catalog holds unique, so a
		// Query/Retrieve identifier's UIDs are matched by the index of
		// the catalog's own uniqueness. A UID's value is checked as one
		// (PS3.5 9.1) and compared exactly, its folded form itself.
		{Field: "study.study_uid", Level: query.LevelStudy, Type: query.TypeText, Exact: "study_uid", Index: query.IndexExact, UID: true},
		{Field: "series.series_uid", Level: query.LevelSeries, Type: query.TypeText, Exact: "series_uid", Index: query.IndexExact, UID: true},
		// The catalog's own moment at each level: when a series was
		// first archived, and for a study or a patient the earliest of
		// those of what it holds now (a delete moves it to the oldest
		// that stays): a search is sorted by it, newest or
		// oldest first, walking the catalog's index on (created, id).
		// The series' is read through the view's join of the catalog's
		// row, whose id the view holds as catalog_id.
		{Field: "patient.created", Level: query.LevelPatient, Type: query.TypeTimestamp, Exact: "created", Index: query.IndexExact},
		{Field: "study.created", Level: query.LevelStudy, Type: query.TypeTimestamp, Exact: "created", Index: query.IndexExact},
		{Field: "series.created", Level: query.LevelSeries, Type: query.TypeTimestamp, Exact: "created", Index: query.IndexExact, JoinKey: "catalog_id"},
	}
	for _, a := range attributes {
		cols = append(cols, query.Column{
			Field: a.Keyword, Level: query.LevelSeries, Type: a.Type, Exact: a.Column(), Folded: a.FoldedColumn(),
			Index: a.index(), Trigram: a.TrigramName(), Values: a.Values(),
		})
	}
	cols = append(cols, instanceRegistryColumns()...)
	return append(cols, topicColumns()...)
}

// searchTables returns the search table of each level the registry reads.
func searchTables() []query.Table {
	return []query.Table{
		{Level: query.LevelPatient, Name: "patients", Key: "id"},
		{Level: query.LevelStudy, Name: "studies", Key: "id", Parents: map[query.Level]string{query.LevelPatient: "patient_id"}},
		// The view's parent columns come through outer joins, which
		// SQLite does not reorder, so there a "has" of a study or a
		// patient finds the series through the catalog's index of a
		// study's series (series_by_study_created) instead, and a
		// patient's studies through studies_by_patient_created.
		{Level: query.LevelSeries, Name: SeriesView, Key: "series_id",
			Parents: map[query.Level]string{query.LevelPatient: "parent_patient_id", query.LevelStudy: "parent_study_id"},
			Through: map[query.Level]query.Link{
				query.LevelPatient: {Table: "series", Key: "id", Parent: "study_id", Via: query.LevelStudy},
				query.LevelStudy:   {Table: "series", Key: "id", Parent: "study_id", Via: query.LevelStudy},
			}},
		instanceTable(),
	}
}
