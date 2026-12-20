// SPDX-License-Identifier: Apache-2.0

package search

import (
	"encoding/json"
	"slices"
	"sync"

	"github.com/amrshadid/go-dicom/dataset"

	"github.com/amrshadid/nopacs/internal/query"
)

// The instance search table holds one row per instance: the attributes
// that vary inside a series, which the series' row, read from one file,
// cannot answer (PS3.3 C.12.1 SOP Common, C.7.6.1 General Image, C.7.6.6
// Multi-frame, C.8.3.1 MR Image). Each row is read from the instance's own
// line of its series' metadata file, the data set the archive keeps of it,
// so the archive step, an edit, a replace and an undo read the same values
// from the same text, as any later reader of the file does.

// The names of the instance search tables. A search over instances reads
// InstanceView, which adds the instance's series, study and patient from
// the catalog, and its size and archive time, so a move of its series
// changes no row of the table.
const (
	// InstanceTable holds one row per instance.
	InstanceTable = "instance_search"
	// InstanceView is InstanceTable with the instance's parents and the
	// catalog's facts of it.
	InstanceView = "instance_search_view"
	// InstanceKey is the instance row's own id: the key a search pages by,
	// and the key of the rows of its values tables. It is never shown.
	InstanceKey = "instance_id"
	// InstanceRows is the name the search attributes' states keep the
	// instance rows' state under: building while an instance the catalog
	// holds or a delete hid may have no row (it was archived before the
	// rows were kept), ready once a backfill has read every series' lines.
	// It names no attribute: a search of series never reads it, and the
	// list of attributes leaves it out.
	InstanceRows = "instance"
)

// instanceAttributes are the attributes an instance's row holds, in column
// order. The order is part of the table: a column added is added at the end.
var instanceAttributes = []Attribute{
	{Keyword: "SOPClassUID", Type: query.TypeText, UID: true, level: query.LevelInstance, Description: "The kind of object the instance is (its SOP Class UID), such as an MR image or a structured report.", Example: "1.2.840.10008.5.1.4.1.1.4"},
	{Keyword: "InstanceNumber", Type: query.TypeNumber, level: query.LevelInstance, Description: "The number that tells a series' instances apart, often their order in it.", Example: "12"},
	{Keyword: "AcquisitionNumber", Type: query.TypeNumber, level: query.LevelInstance, Description: "The number of the acquisition the instance was made in.", Example: "1"},
	{Keyword: "ContentDate", Type: query.TypeDate, level: query.LevelInstance, Description: "The day the instance's content (its image or its data) was made.", Example: "2024-03-15"},
	{Keyword: "ContentTime", Type: query.TypeTime, level: query.LevelInstance, Description: "The time of day the instance's content was made.", Example: "09:30:12"},
	{Keyword: "NumberOfFrames", Type: query.TypeNumber, level: query.LevelInstance, unindexed: true, Description: "How many frames the instance's pixel data holds.", Example: "120"},
	{Keyword: "EchoNumbers", Type: query.TypeNumber, level: query.LevelInstance, unindexed: true, Description: "The echo the image was made from, in a sequence with several echoes.", Example: "2"},
	{Keyword: "TemporalPositionIdentifier", Type: query.TypeNumber, level: query.LevelInstance, unindexed: true, Description: "The place of the image among images of the same place taken over time.", Example: "3"},
	{Keyword: "ImageType", Type: query.TypeText, Folded: true, Multi: true, level: query.LevelInstance, Description: "What the image is: each part of the value is one entry, such as ORIGINAL or LOCALIZER.", Example: "LOCALIZER"},
}

// InstanceAttributes returns the attributes an instance's row holds, in
// column order.
func InstanceAttributes() []Attribute { return append([]Attribute(nil), instanceAttributes...) }

// InstanceRow is what the instance search table holds of one instance
// beyond the catalog's columns (its series and its SOP Instance UID): one
// Cell for each attribute, in the order of InstanceAttributes. The zero
// row holds the catalog's columns only: the row of an instance whose line
// keeps no data set (one longer than the metadata file keeps), or whose
// data set cannot be read.
type InstanceRow struct {
	// Cells holds the attributes' values, as many as InstanceAttributes or
	// none.
	Cells []Cell `json:"c,omitempty"`
}

// Normal returns the row with a cell for every attribute: the zero row,
// and a row read from a version with fewer attributes, are extended with
// empty cells.
func (r InstanceRow) Normal() InstanceRow {
	if len(r.Cells) < len(instanceAttributes) {
		r.Cells = append(slices.Clone(r.Cells), make([]Cell, len(instanceAttributes)-len(r.Cells))...)
	}
	return r
}

// Cell returns the cell of the attribute with the given keyword, and
// whether the row has one.
func (r InstanceRow) Cell(keyword string) (Cell, bool) {
	for i, a := range instanceAttributes {
		if a.Keyword == keyword && i < len(r.Cells) {
			return r.Cells[i], true
		}
	}
	return Cell{}, false
}

// ExtractInstance reads an instance's row from its data set, each attribute
// as Extract reads the series' (cut, first of several, absent when not of
// its type; a multi-valued one in the order the file writes its values).
func ExtractInstance(ds *dataset.Dataset) InstanceRow {
	return InstanceRow{Cells: cellsOf(ds, instanceAttributes)}
}

// ExtractInstanceJSON is ExtractInstance for an instance's data set as its
// line of the series' metadata file keeps it, in the DICOM JSON Model
// (PS3.18 Annex F). Empty text, or text that cannot be read, gives the zero
// row, the catalog's columns only: a value that cannot be read never fails
// the archive of the file. The caller gives the text the line keeps, so
// nothing past the metadata file's bound for a data set is read here that a
// rebuild from the file would not read.
func ExtractInstanceJSON(js []byte) InstanceRow {
	ds := datasetOf(js, instanceKeys())
	if ds == nil {
		return InstanceRow{}
	}
	return ExtractInstance(ds)
}

// ExtractInstanceLine is ExtractInstanceJSON for a whole line of a series'
// metadata file, as JSON: the data set its "dataset" member keeps, the zero
// row for a line that keeps none (null, with "dataset_omitted") or that
// cannot be read.
func ExtractInstanceLine(line []byte) InstanceRow {
	js := lineDataset(line)
	if js == nil {
		return InstanceRow{}
	}
	return ExtractInstanceJSON(js)
}

// ExtractLine is ExtractJSON for a whole line of a series' metadata file, as
// JSON, the line of the file source: the row read from the data set its
// "dataset" member keeps, and whether it keeps one. A line that keeps none
// (null, with "dataset_omitted") or that cannot be read gives no row.
func ExtractLine(line []byte, source string) (Row, bool) {
	js := lineDataset(line)
	if js == nil {
		return Row{}, false
	}
	return ExtractJSON(js, source), true
}

// lineDataset returns the data set a line of a series' metadata file keeps,
// as DICOM JSON, or nil when it keeps none or cannot be read.
func lineDataset(line []byte) []byte {
	if len(line) == 0 {
		return nil
	}
	var in struct {
		Dataset json.RawMessage `json:"dataset"`
	}
	if json.Unmarshal(line, &in) != nil || len(in.Dataset) == 0 || string(in.Dataset) == "null" {
		return nil
	}
	return in.Dataset
}

// instanceKeys returns the DICOM JSON keys of the instance row's attributes.
var instanceKeys = sync.OnceValue(func() map[string]bool { return keysOf(instanceAttributes) })
