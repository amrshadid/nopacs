// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// schemaShape is what the server reads of a tool's input schema: the names
// of its properties and those required. The rest of the schema is for the
// assistant; the tool's function checks values itself.
type schemaShape struct {
	properties map[string]bool
	required   []string
}

// readSchema reads the property names and the required list of a tool's
// input schema, which must be a JSON object of type "object" (MCP 2026-07-28,
// "Tool": inputSchema must be a valid JSON Schema object, not null).
func readSchema(raw json.RawMessage) (schemaShape, error) {
	var doc struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return schemaShape{}, err
	}
	if doc.Type != "object" {
		return schemaShape{}, fmt.Errorf(`the input schema's type is %q, not "object"`, doc.Type)
	}
	s := schemaShape{properties: map[string]bool{}, required: doc.Required}
	for name := range doc.Properties {
		s.properties[name] = true
	}
	for _, r := range doc.Required {
		if !s.properties[r] {
			return schemaShape{}, fmt.Errorf("the required argument %q is not a property", r)
		}
	}
	return s, nil
}

// Args is the arguments of one tool call, each by its exact name.
type Args struct {
	fields map[string]json.RawMessage
}

// parseArgs reads a call's arguments against the tool's schema: an object
// whose names are all properties of the schema and that holds every required
// one. Its error is worded for the assistant, which can correct the call.
func parseArgs(raw json.RawMessage, s schemaShape) (Args, error) {
	a := Args{fields: map[string]json.RawMessage{}}
	if len(raw) > 0 && string(compact(raw)) != "null" {
		f, err := objectFields(raw)
		if err != nil {
			return Args{}, fmt.Errorf("the arguments must be one JSON object: %s", clip(err.Error()))
		}
		a.fields = f
	}
	var unknown []string
	for name := range a.fields {
		if !s.properties[name] {
			unknown = append(unknown, clip(name))
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		if len(unknown) > 3 {
			// Enough to correct the call; the rest would only echo the
			// client's text back.
			unknown = append(unknown[:3], fmt.Sprintf("and %d more", len(unknown)-3))
		}
		known := make([]string, 0, len(s.properties))
		for p := range s.properties {
			known = append(known, p)
		}
		slices.Sort(known)
		return Args{}, fmt.Errorf("unknown argument %s; this tool takes %s", quoteList(unknown), quoteList(known))
	}
	for _, r := range s.required {
		if !a.Has(r) {
			return Args{}, fmt.Errorf("the argument %q is required", r)
		}
	}
	return a, nil
}

// ArgsOf reads a JSON object of arguments as a call's are read, each name
// exact and none repeated, without a schema to check them against: for a
// program that runs a tool's function outside a server, as a check of the
// function alone does.
func ArgsOf(raw json.RawMessage) (Args, error) {
	f, err := objectFields(raw)
	if err != nil {
		return Args{}, fmt.Errorf("the arguments must be one JSON object: %s", clip(err.Error()))
	}
	return Args{fields: f}, nil
}

// quoteList writes names quoted and joined, or "no arguments".
func quoteList(names []string) string {
	if len(names) == 0 {
		return "no arguments"
	}
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = fmt.Sprintf("%q", n)
	}
	return strings.Join(q, ", ")
}

// Has says whether the call gave the argument a value other than null.
func (a Args) Has(name string) bool {
	v, ok := a.fields[name]
	return ok && string(compact(v)) != "null"
}

// String returns a string argument, empty when it was not given, and an
// error when it is not a string or is longer than max bytes.
func (a Args) String(name string, max int) (string, error) {
	if !a.Has(name) {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(a.fields[name], &s); err != nil {
		return "", fmt.Errorf("the argument %q must be a string", name)
	}
	if len(s) > max {
		return "", fmt.Errorf("the argument %q is %d bytes, more than %d", name, len(s), max)
	}
	return s, nil
}

// Int returns an integer argument, def when it was not given, and an error
// when it is not an integer from lo to hi.
func (a Args) Int(name string, def, lo, hi int) (int, error) {
	if !a.Has(name) {
		return def, nil
	}
	var n json.Number
	if err := json.Unmarshal(a.fields[name], &n); err != nil {
		return 0, fmt.Errorf("the argument %q must be an integer", name)
	}
	v, err := n.Int64()
	if err != nil || v < int64(lo) || v > int64(hi) {
		return 0, fmt.Errorf("the argument %q must be an integer from %d to %d", name, lo, hi)
	}
	return int(v), nil
}

// Number returns a numeric argument and whether it was given, and an error
// when it is not a finite number from lo to hi.
func (a Args) Number(name string, lo, hi float64) (float64, bool, error) {
	if !a.Has(name) {
		return 0, false, nil
	}
	var v float64
	if err := json.Unmarshal(a.fields[name], &v); err != nil || v < lo || v > hi {
		return 0, false, fmt.Errorf("the argument %q must be a number from %g to %g", name, lo, hi)
	}
	return v, true, nil
}

// Bool returns a boolean argument, false when it was not given.
func (a Args) Bool(name string) (bool, error) {
	if !a.Has(name) {
		return false, nil
	}
	var b bool
	if err := json.Unmarshal(a.fields[name], &b); err != nil {
		return false, fmt.Errorf("the argument %q must be true or false", name)
	}
	return b, nil
}

// Object returns an argument that is a JSON object as its members, each by
// its exact name, nil when it was not given. It is read as the call's
// arguments are, so a name given twice is refused rather than the last one
// kept, and a name is never matched without regard to case; an object of
// more than maxMembers members is refused too.
func (a Args) Object(name string, maxMembers int) (map[string]json.RawMessage, error) {
	if !a.Has(name) {
		return nil, nil
	}
	f, err := objectFields(a.fields[name])
	if err != nil {
		return nil, fmt.Errorf("the argument %q must be one JSON object: %s", name, clip(err.Error()))
	}
	if len(f) > maxMembers {
		return nil, fmt.Errorf("the argument %q holds %d members, more than %d", name, len(f), maxMembers)
	}
	return f, nil
}

// Strings returns an argument that is an array of strings, nil when it was
// not given, and an error when it holds more than maxItems or a string
// longer than maxLen bytes.
func (a Args) Strings(name string, maxItems, maxLen int) ([]string, error) {
	if !a.Has(name) {
		return nil, nil
	}
	var out []string
	if err := json.Unmarshal(a.fields[name], &out); err != nil {
		return nil, fmt.Errorf("the argument %q must be an array of strings", name)
	}
	if len(out) > maxItems {
		return nil, fmt.Errorf("the argument %q holds %d values, more than %d", name, len(out), maxItems)
	}
	for _, s := range out {
		if len(s) > maxLen {
			return nil, fmt.Errorf("a value of the argument %q is %d bytes, more than %d", name, len(s), maxLen)
		}
	}
	return out, nil
}
