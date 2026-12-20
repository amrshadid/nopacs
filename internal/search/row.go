// SPDX-License-Identifier: Apache-2.0

package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/amrshadid/go-dicom/config"
	"github.com/amrshadid/go-dicom/dataset"

	"github.com/amrshadid/nopacs/internal/query"
)

// Cell is what a series' row holds of one attribute.
type Cell struct {
	// Texts are the attribute's values written as its column holds them
	// (query.ColumnValue): at most one for an attribute held in the series'
	// row; for a multi-valued one every value in the order the file writes
	// them, an empty one between two others kept as "" so each keeps its
	// place, and a person's name whole, its component groups joined by "="
	// (query.Written). Empty when the series' file has none, or none of the
	// attribute's type.
	Texts []string `json:"t,omitempty"`
	// Number is a number attribute's value, nil for none.
	Number *float64 `json:"n,omitempty"`
}

// Row is what the search table holds of one series: one Cell for each
// attribute, in the order of Attributes.
type Row struct {
	// Source is the SOP Instance UID of the file the values were read
	// from: the series' file with the lowest UID, so the row is the same
	// whichever order the files arrived in and a rebuild from the metadata
	// file makes the row an archive step made. Empty for a row with no
	// header (the zero Row).
	Source string `json:"s,omitempty"`
	// Cells holds the attributes' values, as many as Attributes.
	Cells []Cell `json:"c,omitempty"`
	// Extra holds the values of the tenant's extra attributes the row was
	// read with, by keyword, each as ExtractExtras gives it: an attribute
	// read and found without a value has an empty cell, so a row given
	// back later (an undo, an activation of a rebuilt catalog) tells an
	// attribute with no value from one added after the row was read, whose
	// values it keeps as they are.
	Extra map[string]Cell `json:"x,omitempty"`
	// Header is the header the row was read from, in the DICOM JSON form
	// the series' metadata file keeps (ExtractJSON), kept for the write in
	// the same process: the extra attributes the tenant holds when the row
	// is written are read from it then, so an attribute added between the
	// reading and the write is not missed. Never stored; nil for a row not
	// read from a header, whose Extra is written instead.
	Header []byte `json:"-"`
}

// WithExtras returns the row with Extra read from its header for extras
// (ExtractExtras) and the header dropped, for a row kept before it is
// written (a rebuild's shadow) or carried in pages (a search backfill); a
// row with no header is returned as it is.
func (r Row) WithExtras(extras []Extra) Row {
	if r.Header == nil {
		return r
	}
	r.Extra = ExtractExtras(r.Header, extras)
	r.Header = nil
	return r
}

// Searchable returns the row with its header cut to the elements an extra
// attribute may be (CheckExtra): the sequences and the binary elements, most
// of a long header, are dropped. An attribute added before the row is written
// is still read from what is left.
func (r Row) Searchable() Row {
	var all map[string]json.RawMessage
	if json.Unmarshal(r.Header, &all) != nil {
		return r
	}
	for k, raw := range all {
		var e struct {
			VR string `json:"vr"`
		}
		if json.Unmarshal(raw, &e) != nil {
			return r
		}
		if _, err := extraKind(e.VR); err != nil {
			delete(all, k)
		}
	}
	if b, err := json.Marshal(all); err == nil {
		r.Header = b
	}
	return r
}

// IsZero reports whether the row was made from no file.
func (r Row) IsZero() bool { return r.Source == "" }

// Cell returns the cell of the attribute with the given keyword, and
// whether there is one.
func (r Row) Cell(keyword string) (Cell, bool) {
	for i, a := range attributes {
		if a.Keyword == keyword && i < len(r.Cells) {
			return r.Cells[i], true
		}
	}
	return Cell{}, false
}

// MaxText is the most bytes a single-valued text column of the search row
// holds, its folded form too: 256 bytes holds every valid value of the
// attributes the row keeps whole, whose longest representation is LO, 64
// characters (PS3.5 6.2), at up to 4 bytes each in UTF-8. A longer value is
// not one the standard allows, from a hostile or careless writer; kept
// whole it would go into the page token of every search sorted by its
// field, which carries the sort values of a page's last row, and pass the
// token's bound, so one such file would stop every ordered search and
// export by that field. It is cut at extraction (Cap); the whole header
// stays in the archived file and its metadata file. Conditions and orders
// compare the stored value, so two values that differ only past the cut tie
// and come by the row's id. Three such values, framed and sealed, fit a
// page token's bound (sqlkit.MaxCursorLength).
const MaxText = 256

// Cap returns s cut to at most MaxText bytes, at the start of a UTF-8
// character so the value stays valid text: the cut moves back over at most
// three continuation bytes (10xxxxxx), the longest a valid character has
// after its first byte. The tenant schema's order migration cuts a stored
// value the same way (OrderDDL), so a row written before the cut and one
// written after it hold the same text.
func Cap(s string) string {
	if len(s) <= MaxText {
		return s
	}
	i := MaxText
	for n := 0; n < 3 && i > 0 && !utf8.RuneStart(s[i]); n++ {
		i--
	}
	return s[:i]
}

// Extract reads the row of a series from the data set of its file source (the
// file's SOP Instance UID): each attribute's values as routing reads them
// (query.Values) in the form its column holds (query.ColumnValue). An
// attribute the file does not hold, holds only empty values, or holds
// values that are not of its type has an empty cell; a value that cannot be
// read never fails the archive of the file, since a search is a way to find
// what is held, not a condition of holding it. A single-valued attribute
// with several values keeps the first. A multi-valued attribute keeps its
// values as the file writes them (query.Written), in their order, so a
// reader is given back Image Type's ORIGINAL\PRIMARY\M\ND, and not its
// values sorted; the values tables hold each with its place (Values). A
// single-valued text is cut to MaxText bytes (Cap); a multi-valued one is
// kept whole, since no order reads it and a person's name in three component
// groups is longer than MaxText while still valid.
func Extract(ds *dataset.Dataset, source string) Row {
	return Row{Source: source, Cells: cellsOf(ds, attributes)}
}

// cellsOf reads the cells of attrs from a data set, one for each in their
// order, as Extract describes.
func cellsOf(ds *dataset.Dataset, attrs []Attribute) []Cell {
	cells := make([]Cell, len(attrs))
	for i, a := range attrs {
		if a.Multi {
			cells[i].Texts = written(ds, a)
			continue
		}
		vals, err := query.Values(ds, a.Field(), false)
		if err != nil {
			continue
		}
		c := &cells[i]
		for _, v := range vals {
			text, num, ok := query.ColumnValue(a.Type, v)
			if !ok {
				continue
			}
			if a.Type == query.TypeNumber {
				c.Number = &num
			} else {
				c.Texts = []string{Cap(text)}
			}
			break
		}
	}
	return cells
}

// written returns the values of a multi-valued attribute of a data set as a
// cell keeps them: in their order, a value that is not of the attribute's
// type kept as "" so the others keep their places, the empty values at the
// end left out, nothing when no value is left.
func written(ds *dataset.Dataset, a Attribute) []string {
	vals, err := query.Written(ds, a.Field(), false)
	if err != nil {
		return nil
	}
	out := make([]string, len(vals))
	for i, v := range vals {
		if text, _, ok := query.ColumnValue(a.Type, v); ok {
			out[i] = text
		}
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ExtractJSON is Extract for a file's data set as its metadata file keeps
// it, in the DICOM JSON Model (PS3.18 Annex F), which holds text decoded
// under the file's character set, so the archive step and a rebuild or
// backfill read the same values. A header that cannot be read gives an
// empty row from source.
//
// Only the elements of the table's attributes are made a data set: the
// rest would be built and dropped, and the DICOM library checks each
// element it is given against its dictionary and logs, to its process-wide
// logger, one warning for each retired or unknown one. A rebuild reads
// every series' metadata, so a restore of an archive of older files wrote
// one such line for each of their retired attributes.
//
// The row keeps the header (Row.Header), from which the tenant's extra
// attributes are read when it is written.
func ExtractJSON(js []byte, source string) Row {
	ds := datasetOf(js, attributeKeys())
	if ds == nil {
		return Row{Source: source, Cells: make([]Cell, len(attributes)), Header: js}
	}
	r := Extract(ds, source)
	r.Header = js
	return r
}

// datasetOf returns the data set of the elements of a DICOM JSON object
// whose keys are among keys, nil when the text is empty or cannot be read.
// Each member is first kept as its text, and only those kept are decoded:
// a header's other elements, most of its text, are never built.
func datasetOf(js []byte, keys map[string]bool) *dataset.Dataset {
	if len(js) == 0 {
		return nil
	}
	var all map[string]json.RawMessage
	if json.Unmarshal(js, &all) != nil {
		return nil
	}
	kept := make(map[string]dataset.DICOMJSONElement, len(keys))
	for k, raw := range all {
		if !keys[strings.ToUpper(k)] {
			continue
		}
		// As the library decodes it (dataset.FromDICOMJSONString): an
		// integer above 2^53 read through float64 is no longer the integer
		// written.
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var e dataset.DICOMJSONElement
		if dec.Decode(&e) != nil {
			return nil
		}
		kept[k] = e
	}
	// A retired one among the table's own attributes is still warned of:
	// the context's logger discards it, so a rebuild writes no line per
	// series for an attribute the archive keeps as it was sent.
	quiet := config.WithLogger(context.Background(), slog.New(slog.DiscardHandler))
	ds := dataset.NewDataset()
	if ds.FromDICOMJSONWithContext(quiet, kept) != nil {
		return nil
	}
	return ds
}

// keysOf returns the DICOM JSON keys of attrs: each tag as eight upper-case
// hexadecimal digits (PS3.18 F.2.1.1).
func keysOf(attrs []Attribute) map[string]bool {
	out := make(map[string]bool, len(attrs))
	for _, a := range attrs {
		out[fmt.Sprintf("%08X", a.Tag())] = true
	}
	return out
}

// attributeKeys returns the DICOM JSON keys of the series row's attributes.
var attributeKeys = sync.OnceValue(func() map[string]bool { return keysOf(attributes) })

// Empty returns the row of a series whose header gave no value: every cell
// empty, from the source NoSource.
func Empty() Row { return Row{Source: NoSource, Cells: make([]Cell, len(attributes))} }

// Normal returns the row with a cell for every attribute: a row read from
// a version with fewer attributes is extended with empty cells.
func (r Row) Normal() Row {
	if len(r.Cells) < len(attributes) {
		r.Cells = append(slices.Clone(r.Cells), make([]Cell, len(attributes)-len(r.Cells))...)
	}
	return r
}
