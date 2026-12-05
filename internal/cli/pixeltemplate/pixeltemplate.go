// SPDX-License-Identifier: Apache-2.0

// Package pixeltemplate reads a file of pixel templates, JSON or CSV, into the
// API's messages. The command line and the interactive program both import a
// list of templates from a file the person names, so the format and its bounds
// are read in one place.
package pixeltemplate

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// The bounds of a template import, the server's (CreatePixelTemplates).
const (
	// MaxTemplates is the most templates one import carries.
	MaxTemplates = 1000
	// maxFile bounds the file read: a thousand templates of 64 rectangles
	// each, every line at its longest.
	maxFile = 8 << 20
)

// templateJSON is a template in an import's JSON file.
type templateJSON struct {
	Manufacturer string     `json:"manufacturer"`
	Model        string     `json:"model"`
	Rows         int32      `json:"rows"`
	Columns      int32      `json:"columns"`
	SOPClass     string     `json:"sop_class"`
	Station      string     `json:"station"`
	Rectangles   []rectJSON `json:"rectangles"`
}

// rectJSON is a rectangle in an import's JSON file.
type rectJSON struct {
	X          int32 `json:"x"`
	Y          int32 `json:"y"`
	Width      int32 `json:"width"`
	Height     int32 `json:"height"`
	FromRight  bool  `json:"from_right"`
	FromBottom bool  `json:"from_bottom"`
}

// ReadFile reads an import's file: JSON, when its first character is [ or {,
// else CSV. It refuses a file past its bounds, a field or line that is not
// what its column holds, and an empty list, before anything is sent.
func ReadFile(path string) ([]*v1.PixelTemplate, error) {
	f, err := output.OpenRegular(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read "+path)
	}
	if len(b) > maxFile {
		return nil, fault.New(fault.Invalid, fmt.Sprintf("%s is larger than %d bytes, the most an import reads; split it", path, maxFile))
	}
	var out []*v1.PixelTemplate
	if t := bytes.TrimSpace(b); len(t) > 0 && (t[0] == '[' || t[0] == '{') {
		out, err = fromJSON(path, t)
	} else {
		out, err = fromCSV(path, b)
	}
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fault.New(fault.Invalid, path+" holds no template")
	}
	if len(out) > MaxTemplates {
		return nil, fault.New(fault.Invalid, fmt.Sprintf("%s holds more than %d templates, the most one import takes; split it", path, MaxTemplates))
	}
	return out, nil
}

// fromJSON reads {"templates": [...]} or a bare list, refusing a field it does
// not know.
func fromJSON(path string, b []byte) ([]*v1.PixelTemplate, error) {
	var list []templateJSON
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var err error
	if b[0] == '[' {
		err = dec.Decode(&list)
	} else {
		var doc struct {
			Templates []templateJSON `json:"templates"`
		}
		err = dec.Decode(&doc)
		list = doc.Templates
	}
	if err == nil && dec.More() {
		err = errors.New("more than one value")
	}
	if err != nil {
		return nil, fault.New(fault.Invalid, path+" is not a JSON list of templates: "+err.Error())
	}
	out := make([]*v1.PixelTemplate, 0, len(list))
	for _, t := range list {
		p := &v1.PixelTemplate{Manufacturer: t.Manufacturer, Model: t.Model, Rows: t.Rows, Columns: t.Columns, SopClass: t.SOPClass, Station: t.Station}
		for _, r := range t.Rectangles {
			p.Rectangles = append(p.Rectangles, &v1.PixelRectangle{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height, FromRight: r.FromRight, FromBottom: r.FromBottom})
		}
		out = append(out, p)
	}
	return out, nil
}

// columns are the columns of an import's CSV, in order. A line is one
// rectangle; the lines that follow one another with the same manufacturer,
// model, rows, columns, SOP class and station are one template's
// rectangles. The last three are optional, in order.
var columns = []string{"manufacturer", "model", "rows", "columns", "sop_class", "x", "y", "width", "height", "from_right", "from_bottom", "station"}

// csvProblem says where a CSV is wrong without quoting any of it: a value
// may be a manufacturer's own text.
func csvProblem(err error) string {
	var pe *csv.ParseError
	if errors.As(err, &pe) {
		return "line " + strconv.Itoa(pe.Line) + ", " + pe.Err.Error()
	}
	return "it cannot be read"
}

// fromCSV reads an import's CSV: a header of columns (the last two optional),
// then a line for each rectangle.
func fromCSV(path string, b []byte) ([]*v1.PixelTemplate, error) {
	notCSV := func(why string) error {
		return fault.New(fault.Invalid, fmt.Sprintf("%s is not a CSV of pixel templates: %s", path, why))
	}
	r := csv.NewReader(bytes.NewReader(b))
	r.FieldsPerRecord = -1
	head, err := r.Read()
	if err != nil {
		return nil, notCSV(csvProblem(err))
	}
	if len(head) < 9 || len(head) > len(columns) {
		return nil, notCSV("the first line names 9 to 12 columns: " + strings.Join(columns, ","))
	}
	for i, h := range head {
		if !strings.EqualFold(strings.TrimSpace(h), columns[i]) {
			return nil, notCSV("column " + strconv.Itoa(i+1) + " of the first line is not " + columns[i])
		}
	}
	var out []*v1.PixelTemplate
	var last [6]string
	for line := 2; ; line++ {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, notCSV(csvProblem(err))
		}
		if len(rec) != len(head) {
			return nil, notCSV("line " + strconv.Itoa(line) + " has " + strconv.Itoa(len(rec)) + " columns, the first line's " + strconv.Itoa(len(head)))
		}
		at := "line " + strconv.Itoa(line)
		var n [6]int32
		for i, col := range []int{2, 3, 5, 6, 7, 8} {
			v, perr := strconv.ParseInt(strings.TrimSpace(rec[col]), 10, 32)
			if perr != nil {
				return nil, notCSV(at + ": " + columns[col] + " is not a whole number")
			}
			n[i] = int32(v)
		}
		rect := &v1.PixelRectangle{X: n[2], Y: n[3], Width: n[4], Height: n[5]}
		for i, flag := range []*bool{&rect.FromRight, &rect.FromBottom} {
			if len(rec) > 9+i && strings.TrimSpace(rec[9+i]) != "" {
				v, perr := strconv.ParseBool(strings.TrimSpace(rec[9+i]))
				if perr != nil {
					return nil, notCSV(at + ": " + columns[9+i] + " is true or false")
				}
				*flag = v
			}
		}
		station := ""
		if len(rec) > 11 {
			station = rec[11]
		}
		key := [6]string{rec[0], rec[1], rec[2], rec[3], strings.TrimSpace(rec[4]), station}
		if len(out) > 0 && key == last {
			t := out[len(out)-1]
			t.Rectangles = append(t.Rectangles, rect)
			continue
		}
		last = key
		out = append(out, &v1.PixelTemplate{Manufacturer: rec[0], Model: rec[1], Rows: n[0], Columns: n[1], SopClass: key[4], Station: station,
			Rectangles: []*v1.PixelRectangle{rect}})
	}
	return out, nil
}
