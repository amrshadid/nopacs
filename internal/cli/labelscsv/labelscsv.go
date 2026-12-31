// SPDX-License-Identifier: Apache-2.0

// Package labelscsv reads a file of the labels given to the studies of a
// retrieve: a CSV (RFC 4180) of Study Instance UID, patient label and study
// label. The file stays on the machine of the person who names it.
package labelscsv

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// maxFile bounds the file read: a retrieve's most studies, each value quoted
// and at its longest, are under a third of it.
const maxFile = 1 << 20

// columns are the file's columns, which its first line names in this order.
var columns = []string{tenant.GivenLabelsUID, tenant.GivenLabelsPatient, tenant.GivenLabelsStudy}

// byteOrderMark is what some programs begin a UTF-8 file with.
var byteOrderMark = []byte("\ufeff")

// File is what a file of labels holds.
type File struct {
	// Labels are the labels of each study, in the file's order.
	Labels []tenant.GivenLabels
	name   string
	// lines holds the line each of Labels begins at.
	lines []int
}

// Line returns the line of the file the labels i begin at, from 1.
func (f *File) Line(i int) int { return f.lines[i] }

// Place names the labels i, or a field of theirs, by the line and the column:
// what a message says of them, since their values are an original UID and what
// may be a person's name written there by mistake.
func (f *File) Place(i int, field string) string {
	if i < 0 || i >= len(f.lines) {
		return f.name
	}
	at := f.name + " line " + strconv.Itoa(f.lines[i])
	if field != "" {
		at += ", column " + field
	}
	return at
}

// ReadFile reads the file at path.
func ReadFile(path string) (*File, error) {
	f, err := output.OpenRegular(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return Read(f, path)
}

// Read reads labels from src, which messages call name. The first line names
// the columns, so a file whose columns are in another order is refused and
// never read as one that is right.
func Read(src io.Reader, name string) (*File, error) {
	out := &File{name: output.Clean(name)}
	refused := func(why string) error { return fault.New(fault.Invalid, out.name+" "+why) }
	raw, err := io.ReadAll(io.LimitReader(src, maxFile+1))
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read "+out.name)
	}
	if len(raw) > maxFile {
		return nil, refused("is larger than 1 MiB, the most a file of labels holds")
	}
	raw = bytes.TrimPrefix(raw, byteOrderMark)
	if !utf8.Valid(raw) {
		return nil, refused("is not UTF-8 text: save it as CSV in UTF-8")
	}
	r := csv.NewReader(bytes.NewReader(raw))
	r.FieldsPerRecord = -1
	header, err := r.Read()
	if err != nil || !slices.Equal(header, columns) {
		return nil, refused("does not begin with the line " + strings.Join(columns, ","))
	}
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, refused(problem(err))
		}
		line, _ := r.FieldPos(0)
		if len(rec) != len(columns) {
			return nil, refused("line " + strconv.Itoa(line) + ": has " + strconv.Itoa(len(rec)) + " columns, not the 3 of the first line")
		}
		if len(out.Labels) == tenant.MaxRetrieveLabels {
			return nil, refused("holds more than " + strconv.Itoa(tenant.MaxRetrieveLabels) + " studies, the most one retrieve gives labels: split the file")
		}
		out.Labels = append(out.Labels, tenant.GivenLabels{StudyUID: rec[0], Patient: rec[1], Study: rec[2]})
		out.lines = append(out.lines, line)
	}
	if len(out.Labels) == 0 {
		return nil, refused("names no study under its first line")
	}
	if err := tenant.CheckGivenLabels(out.Labels, out.Place); err != nil {
		return nil, err
	}
	return out, nil
}

// problem says where a CSV is wrong without quoting any of it.
func problem(err error) string {
	var pe *csv.ParseError
	if errors.As(err, &pe) {
		return "line " + strconv.Itoa(pe.Line) + ": " + pe.Err.Error()
	}
	return "cannot be read as CSV"
}
