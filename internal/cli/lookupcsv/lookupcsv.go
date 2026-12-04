// SPDX-License-Identifier: Apache-2.0

// Package lookupcsv reads a file of chosen lookup codes, a CSV of value and
// code and optionally issuer and namespace, into the API's messages. The
// interactive program imports a file the person names, and the format and its
// bounds are the server's (ImportLookupCodes), read in one place.
package lookupcsv

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// The bounds of an import, the server's.
const (
	// MaxEntries is the most entries one import takes.
	MaxEntries = 10000
	maxValue   = 1 << 10
	// maxFile bounds the file read: every entry at its longest.
	maxFile = MaxEntries * (maxValue + 64)
)

// columns are the columns of an import's file, in order: the first two
// always, the others when the file has them.
var columns = []string{"value", "code", "issuer", "namespace"}

// ReadFile reads an import's file: each record a value and its code, and, in a
// file of three or four columns, the Issuer of Patient ID of a Patient ID
// value and the namespace of one with no issuer, empty for none; every record
// has the first record's count of columns, and a first record of the column
// names (any case) is taken as a header. No message names a value of the
// file, which may identify a person.
func ReadFile(path string) ([]*v1.LookupEntry, error) {
	f, err := output.OpenRegular(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return Read(f, path)
}

// Read reads an import's records from r, as ReadFile does from a file; name
// is what the messages call the source (a path, or "standard input").
func Read(src io.Reader, name string) ([]*v1.LookupEntry, error) {
	r := csv.NewReader(io.LimitReader(src, maxFile+1))
	r.FieldsPerRecord = 0
	r.ReuseRecord = true
	notCSV := func(why string) error {
		return fault.New(fault.Invalid, fmt.Sprintf("%s is not a CSV of value and code, and optionally issuer and namespace: %s", output.Clean(name), why))
	}
	var out []*v1.LookupEntry
	for line := 1; ; line++ {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, notCSV(problem(err))
		}
		if len(rec) < 2 || len(rec) > len(columns) {
			return nil, notCSV("line " + strconv.Itoa(line) + " has " + strconv.Itoa(len(rec)) + " columns, not 2 to 4")
		}
		if line == 1 && isHeader(rec) {
			continue
		}
		if len(out) == MaxEntries {
			return nil, fault.New(fault.Invalid, fmt.Sprintf("%s holds more than %d entries, the most one import takes; split it", output.Clean(name), MaxEntries))
		}
		e := &v1.LookupEntry{Value: rec[0], Code: strings.TrimSpace(rec[1])}
		if len(rec) > 2 && rec[2] != "" {
			e.Issuer = &v1.PatientIDIssuer{Issuer: rec[2]}
		}
		if len(rec) > 3 {
			e.Namespace = strings.TrimSpace(rec[3])
		}
		out = append(out, e)
	}
	if len(out) == 0 {
		return nil, fault.New(fault.Invalid, output.Clean(name)+" holds no entry")
	}
	return out, nil
}

// isHeader reports whether rec is the column names of an import's file, in
// their order, in any case.
func isHeader(rec []string) bool {
	for i, v := range rec {
		if !strings.EqualFold(strings.TrimSpace(v), columns[i]) {
			return false
		}
	}
	return true
}

// problem says where a CSV is wrong without quoting any of it.
func problem(err error) string {
	var pe *csv.ParseError
	if errors.As(err, &pe) {
		return "line " + strconv.Itoa(pe.Line) + ", " + pe.Err.Error()
	}
	return "it cannot be read"
}
