// SPDX-License-Identifier: Apache-2.0

// Package ruleset reads a receiver's rule set from the JSON file a person
// wrote or "route export" made. The command line and the interactive program
// both create a rule set version from such a file, so the strict reading of it
// is in one place.
package ruleset

import (
	"encoding/json"
	"fmt"
	"io"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// MaxFile bounds a rule set file read: 128 rules of conditions of 256 KiB
// together fit with room to spare.
const MaxFile = 4 << 20

// ReadFile reads a rule set file from a path and parses it.
func ReadFile(path string) (*v1.RuleSet, error) {
	f, err := output.OpenRegular(path)
	var b []byte
	if err == nil {
		b, err = io.ReadAll(io.LimitReader(f, MaxFile+1))
		_ = f.Close()
	}
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read "+path)
	}
	return Parse(path, b)
}

// Parse reads the bytes of a rule set file, named from in a message, as the
// API's RuleSet in its JSON form, strictly: a field RuleSet does not have is
// refused, so a misspelled field is an error, never ignored.
func Parse(from string, b []byte) (*v1.RuleSet, error) {
	if len(b) > MaxFile {
		return nil, fault.New(fault.Invalid, from+" is larger than 4MiB")
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fault.New(fault.Invalid, from+" is not a JSON object: "+output.Clean(err.Error()))
	}
	// The schemaVersion "export" writes is the command line's, not the
	// rule set's: it is checked and dropped.
	if raw, ok := doc["schemaVersion"]; ok {
		var v int
		if json.Unmarshal(raw, &v) != nil || v != output.SchemaVersion {
			return nil, fault.New(fault.Invalid, fmt.Sprintf("%s is not of schemaVersion %d, which this command reads", from, output.SchemaVersion))
		}
		delete(doc, "schemaVersion")
		var err error
		if b, err = json.Marshal(doc); err != nil {
			return nil, fault.Wrap(fault.Internal, err, "reading the rule set")
		}
	}
	rs := &v1.RuleSet{}
	if err := protojson.Unmarshal(b, rs); err != nil {
		return nil, fault.New(fault.Invalid, from+" is not a rule set (the API's RuleSet as JSON): "+output.Clean(err.Error()))
	}
	return rs, nil
}
