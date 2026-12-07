// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bufio"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// exportColumn is one column of an export: its name and how its values are
// written in JSON Lines.
type exportColumn struct {
	name string
	// number says the values are numbers.
	number bool
	// multi says the column holds a list of values.
	multi bool
}

// fixedExportColumns returns the columns every export of a level starts with:
// the labels that place the row, the stable ids of the row and the rows
// above it (what a platform keeps, since a label may change), the catalog's
// own fields, the running totals, and the topics of a patient, a study or a
// series. The search fields asked follow them.
func fixedExportColumns(level query.Level) []exportColumn {
	text := func(names ...string) (out []exportColumn) {
		for _, n := range names {
			out = append(out, exportColumn{name: n})
		}
		return out
	}
	num := func(names ...string) (out []exportColumn) {
		for _, n := range names {
			out = append(out, exportColumn{name: n, number: true})
		}
		return out
	}
	var cols []exportColumn
	switch level {
	case query.LevelPatient:
		cols = append(text("patient", "patient_id"), num("studies", "instances", "bytes")...)
	case query.LevelStudy:
		cols = append(text("patient", "study", "patient_id", "study_id", "study_uid"), exportColumn{name: "modalities", multi: true})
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
	return append(append(cols, text("created", "updated")...), exportColumn{name: "topics", multi: true})
}

// exportTime writes a time as RFC 3339 in UTC, empty for none.
func exportTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// exportCells returns the fixed cells of row i of the page, in the order of
// fixedExportColumns.
func exportCells(level query.Level, res tenant.SearchResult, i int) [][]string {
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
		return []string{exportTime(t)}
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
		cells = append(cells, nonEmpty(s.SOPClassUID), number)
		return append(cells, []string{n(s.Size)}, when(s.Archived))
	}
	s := res.Series[i]
	return append(one(s.PatientLabel, s.StudyLabel, s.Label, s.PatientID, s.StudyID, s.ID, s.SeriesUID, n(s.Instances), n(s.Bytes)),
		when(s.Created), when(s.Updated), topics)
}

// exportRows returns how many rows a page holds at a level.
func exportRows(level query.Level, res tenant.SearchResult) int {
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

// nonEmpty is the cell of a text that may be absent: none for empty text,
// so JSON Lines writes null and CSV an empty field.
func nonEmpty(v string) []string {
	if v == "" {
		return nil
	}
	return []string{v}
}

// exportWriter writes the rows of an export in its format.
type exportWriter struct {
	w     *bufio.Writer
	jsonl bool
	safe  bool
	cols  []exportColumn
	// fixed is how many of cols are the level's own.
	fixed int
}

// newExportWriter returns a writer of req's rows to w.
func newExportWriter(w *bufio.Writer, req exportRequest) *exportWriter {
	x := &exportWriter{w: w, jsonl: !req.csv, safe: req.safe, cols: fixedExportColumns(req.level)}
	x.fixed = len(x.cols)
	for _, f := range req.columns {
		x.cols = append(x.cols, exportColumn(f))
	}
	return x
}

// csvRecord writes one record as RFC 4180 does: fields joined by commas, the
// record ended by CRLF, a field with a comma, a quote or a line break
// quoted with its quotes doubled. A line break inside a field is written as
// it is, so a reader gets back the bytes that were archived; the standard
// library's writer would make a lone LF a CRLF.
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

// begin writes what starts the body: the header line of a CSV.
func (x *exportWriter) begin() error {
	if x.jsonl {
		return nil
	}
	rec := make([]string, len(x.cols))
	for i, c := range x.cols {
		rec[i] = c.name
	}
	return csvRecord(x.w, rec)
}

// page writes the rows of one page, in its order, at most most of them (all
// when most is negative), and returns how many.
func (x *exportWriter) page(res tenant.SearchResult, level query.Level, most int) (int, error) {
	n := exportRows(level, res)
	if most >= 0 {
		n = min(n, most)
	}
	for i := range n {
		cells := exportCells(level, res, i)
		for j := x.fixed; j < len(x.cols); j++ {
			var vals []string
			if i < len(res.Values) {
				vals = res.Values[i][x.cols[j].name]
			}
			cells = append(cells, vals)
		}
		if err := x.row(cells); err != nil {
			return i, err
		}
	}
	return n, nil
}

// row writes one row.
func (x *exportWriter) row(cells [][]string) error {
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
		b.WriteString(exportJSONString(x.cols[i].name))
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
func (x *exportWriter) cell(v string) string {
	if x.safe && v != "" && strings.IndexByte("=+-@\t\r", v[0]) >= 0 {
		return "'" + v
	}
	return v
}

// end writes what closes the body: the last line of JSON Lines, which says
// "more": true when a limit stopped the export before rows that match. A CSV
// has none; its end is proved by the trailers alone.
func (x *exportWriter) end(rows int, more bool) error {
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

// exportJSONString returns s as a JSON string.
func exportJSONString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}

// jsonValue returns one value of a column as JSON: a number as a number when
// the column holds numbers and the text is one, anything else as a string.
func jsonValue(c exportColumn, v string) string {
	if c.number && json.Valid([]byte(v)) {
		var n json.Number
		if json.Unmarshal([]byte(v), &n) == nil {
			return v
		}
	}
	return exportJSONString(v)
}

// jsonCell returns the values of a cell as JSON: a list for a column that may
// hold several, else the value or null for none.
func jsonCell(c exportColumn, vals []string) string {
	if c.multi {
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
