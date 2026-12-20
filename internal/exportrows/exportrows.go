// SPDX-License-Identifier: Apache-2.0

// Package exportrows writes the rows of a search as CSV (RFC 4180) or JSON
// Lines: the columns every row of a level starts with, how a cell holding
// several values is written, and the guard against a cell that a spreadsheet
// would read as a formula. The export route of the API and the metadata table
// a download package carries both write their rows through it, so the two are
// the same table.
package exportrows

import (
	"bufio"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Column is one column of an export: its name and how its values are written
// in JSON Lines.
type Column struct {
	// Name is the column's header and its key in JSON Lines.
	Name string
	// Number says the values are numbers.
	Number bool
	// Multi says the column holds a list of values.
	Multi bool
}

// FixedColumns returns the columns every export of a level starts with: the
// labels that place the row, the stable ids of the row and the rows above it
// (what a platform keeps, since a label may change), the catalog's own fields,
// the running totals, and the topics of a patient, a study or a series. The
// search fields asked follow them.
func FixedColumns(level query.Level) []Column {
	text := func(names ...string) (out []Column) {
		for _, n := range names {
			out = append(out, Column{Name: n})
		}
		return out
	}
	num := func(names ...string) (out []Column) {
		for _, n := range names {
			out = append(out, Column{Name: n, Number: true})
		}
		return out
	}
	var cols []Column
	switch level {
	case query.LevelPatient:
		cols = append(text("patient", "patient_id"), num("studies", "instances", "bytes")...)
	case query.LevelStudy:
		cols = append(text("patient", "study", "patient_id", "study_id", "study_uid"), Column{Name: "modalities", Multi: true})
		cols = append(cols, num("series", "instances", "bytes")...)
	case query.LevelInstance:
		// An instance has no running totals and is archived once: its
		// size and the moment it was archived.
		cols = append(text("patient", "study", "series", "patient_id", "study_id", "series_id", "series_uid", "sop_instance_uid", "sop_class_uid"),
			num("instance_number", "bytes")...)
		return append(cols, text("archived")...)
	default:
		cols = append(text("patient", "study", "series", "patient_id", "study_id", "series_id", "series_uid"), num("instances", "bytes")...)
	}
	// The row's own topics, the names a person attached to it: joined by a
	// backslash in CSV, as every column of several values is, and a list in
	// JSON Lines. An instance holds none.
	return append(append(cols, text("created", "updated")...), Column{Name: "topics", Multi: true})
}

// Time writes a time as RFC 3339 in UTC, empty for none.
func Time(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// Cells returns the fixed cells of row i of the page, in the order of
// FixedColumns.
func Cells(level query.Level, res tenant.SearchResult, i int) [][]string {
	one := func(vals ...string) (out [][]string) {
		for _, v := range vals {
			out = append(out, []string{v})
		}
		return out
	}
	n := func(v int64) string { return strconv.FormatInt(v, 10) }
	var topics []string
	if i < len(res.Topics) {
		topics = res.Topics[i]
	}
	// when is a time's cell: none for a time that was never set.
	when := func(t time.Time) []string {
		if t.IsZero() {
			return nil
		}
		return []string{Time(t)}
	}
	switch level {
	case query.LevelPatient:
		s := res.Patients[i]
		return append(one(s.Label, s.ID, n(s.Studies), n(s.Instances), n(s.Bytes)), when(s.Created), when(s.Updated), topics)
	case query.LevelStudy:
		s := res.Studies[i]
		cells := one(s.PatientLabel, s.Label, s.PatientID, s.ID, s.StudyUID)
		cells = append(cells, append([]string(nil), s.Modalities...))
		return append(append(cells, one(n(s.Series), n(s.Instances), n(s.Bytes))...), when(s.Created), when(s.Updated), topics)
	case query.LevelInstance:
		s := res.Instances[i]
		var number []string
		if s.HasInstanceNumber {
			number = []string{n(s.InstanceNumber)}
		}
		cells := one(s.PatientLabel, s.StudyLabel, s.SeriesLabel, s.PatientID, s.StudyID, s.SeriesID, s.SeriesUID, s.SOPInstanceUID)
		cells = append(cells, NonEmpty(s.SOPClassUID), number)
		return append(cells, []string{n(s.Size)}, when(s.Archived))
	}
	s := res.Series[i]
	return append(one(s.PatientLabel, s.StudyLabel, s.Label, s.PatientID, s.StudyID, s.ID, s.SeriesUID, n(s.Instances), n(s.Bytes)),
		when(s.Created), when(s.Updated), topics)
}

// Rows returns how many rows a page holds at a level.
func Rows(level query.Level, res tenant.SearchResult) int {
	switch level {
	case query.LevelPatient:
		return len(res.Patients)
	case query.LevelStudy:
		return len(res.Studies)
	case query.LevelInstance:
		return len(res.Instances)
	}
	return len(res.Series)
}

// NonEmpty is the cell of a text that may be absent: none for empty text, so
// JSON Lines writes null and CSV an empty field.
func NonEmpty(v string) []string {
	if v == "" {
		return nil
	}
	return []string{v}
}

// Writer writes the rows of an export in its format.
type Writer struct {
	w     *bufio.Writer
	jsonl bool
	safe  bool
	cols  []Column
	// fixed is how many of cols are the level's own.
	fixed int
}

// NewWriter returns a writer of rows of level to w: JSON Lines or CSV, with
// the guard against formulas when safe, the level's fixed columns and then
// the columns given.
func NewWriter(w *bufio.Writer, jsonl, safe bool, level query.Level, columns []Column) *Writer {
	x := &Writer{w: w, jsonl: jsonl, safe: safe, cols: FixedColumns(level)}
	x.fixed = len(x.cols)
	x.cols = append(x.cols, columns...)
	return x
}

// csvRecord writes one record as RFC 4180 does: fields joined by commas, the
// record ended by CRLF, a field with a comma, a quote or a line break quoted
// with its quotes doubled. A line break inside a field is written as it is, so
// a reader gets back the bytes that were archived; the standard library's
// writer would make a lone LF a CRLF.
func csvRecord(w *bufio.Writer, rec []string) error {
	for i, f := range rec {
		if i > 0 {
			if err := w.WriteByte(','); err != nil {
				return err
			}
		}
		if strings.ContainsAny(f, ",\"\r\n") {
			f = `"` + strings.ReplaceAll(f, `"`, `""`) + `"`
		}
		if _, err := w.WriteString(f); err != nil {
			return err
		}
	}
	_, err := w.WriteString("\r\n")
	return err
}

// Begin writes what starts the body: the header line of a CSV.
func (x *Writer) Begin() error {
	if x.jsonl {
		return nil
	}
	rec := make([]string, len(x.cols))
	for i, c := range x.cols {
		rec[i] = c.Name
	}
	return csvRecord(x.w, rec)
}

// Page writes the rows of one page, in its order, at most most of them (all
// when most is negative), and returns how many.
func (x *Writer) Page(res tenant.SearchResult, level query.Level, most int) (int, error) {
	n := Rows(level, res)
	if most >= 0 {
		n = min(n, most)
	}
	for i := range n {
		cells := Cells(level, res, i)
		for j := x.fixed; j < len(x.cols); j++ {
			var vals []string
			if i < len(res.Values) {
				vals = res.Values[i][x.cols[j].Name]
			}
			cells = append(cells, vals)
		}
		if err := x.Row(cells); err != nil {
			return i, err
		}
	}
	return n, nil
}

// Row writes one row: a cell for each column, each cell the column's values.
func (x *Writer) Row(cells [][]string) error {
	if !x.jsonl {
		rec := make([]string, len(cells))
		for i, c := range cells {
			rec[i] = x.cell(strings.Join(c, `\`))
		}
		return csvRecord(x.w, rec)
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, c := range cells {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(jsonString(x.cols[i].Name))
		b.WriteByte(':')
		b.WriteString(jsonCell(x.cols[i], c))
	}
	b.WriteString("}\n")
	_, err := x.w.WriteString(b.String())
	return err
}

// cell guards a CSV cell against being read as a formula when asked: a cell
// that starts with =, +, -, @, a tab or a carriage return is written with a
// leading apostrophe, which a spreadsheet shows as text and drops (OWASP, CSV
// Injection). A negative number starts with - and gets it too.
func (x *Writer) cell(v string) string {
	if x.safe && v != "" && strings.IndexByte("=+-@\t\r", v[0]) >= 0 {
		return "'" + v
	}
	return v
}

// End writes what closes the body: the last line of JSON Lines, which says
// "more": true when a limit stopped the export before rows that match. A CSV
// has none; its end is proved by the trailers alone.
func (x *Writer) End(rows int, more bool) error {
	if !x.jsonl {
		return nil
	}
	line := `{"_end": true, "rows": ` + strconv.Itoa(rows)
	if more {
		line += `, "more": true`
	}
	_, err := x.w.WriteString(line + "}\n")
	return err
}

// jsonString returns s as a JSON string.
func jsonString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}

// jsonValue returns one value of a column as JSON: a number as a number when
// the column holds numbers and the text is one, anything else as a string.
func jsonValue(c Column, v string) string {
	if c.Number && json.Valid([]byte(v)) {
		var n json.Number
		if json.Unmarshal([]byte(v), &n) == nil {
			return v
		}
	}
	return jsonString(v)
}

// jsonCell returns the values of a cell as JSON: a list for a column that may
// hold several, else the value or null for none.
func jsonCell(c Column, vals []string) string {
	if c.Multi {
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = jsonValue(c, v)
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	if len(vals) == 0 {
		return "null"
	}
	return jsonValue(c, vals[0])
}
