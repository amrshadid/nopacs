// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"slices"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tui"
)

// searchField is how each surface takes one field of a search request: the
// flag of "nopacs search" (or why it has none), the property of the search
// tool's input (or why it has none), and whether the interactive program
// sets it (or why it does not). A field no surface takes without a reason is
// a field a person or an assistant cannot reach.
type searchField struct {
	flag, flagWhy string
	prop, propWhy string
	programWhy    string // empty when the program sets the field
}

// searchFields has one entry for each field of the contract's search
// request.
var searchFields = map[string]searchField{
	"tenant":       {flagWhy: "the first argument", prop: "tenant"},
	"level":        {flag: "level", prop: "level"},
	"query":        {flagWhy: "the second argument", prop: "condition"},
	"page_size":    {flag: "limit", prop: "limit"},
	"page_token":   {flagWhy: "--all follows the pages itself", prop: "page_token"},
	"count":        {flag: "count", prop: "count"},
	"facet":        {flag: "facet", prop: "facet"},
	"order":        {flag: "order", prop: "order"},
	"saved_search": {flag: "saved", prop: "saved_search"},
}

// TestSurfacesTakeEverySearchField guards that each field of the search
// request is taken by the command line, by the assistant's search tool and
// by the program, or listed with the reason it is not: the methods table
// cannot see a field added to a request, so a field added to the contract is
// caught here. The command's flag and the tool's property named must exist,
// and the program must set the fields it is not excused from.
func TestSurfacesTakeEverySearchField(t *testing.T) {
	fields := (&v1.SearchRequest{}).ProtoReflect().Descriptor().Fields()
	var contract []string
	for i := range fields.Len() {
		contract = append(contract, string(fields.Get(i).Name()))
	}
	for _, f := range contract {
		if _, ok := searchFields[f]; !ok {
			t.Errorf("the search request has the field %s, which no surface is listed as taking: name the flag, the tool property and the program's part, or the reason for each", f)
		}
	}
	for f := range searchFields {
		if !slices.Contains(contract, f) {
			t.Errorf("searchFields names %s, which is not a field of the search request", f)
		}
	}

	root := Command(Env{})
	cmd := commandAt(root, "search")
	if cmd == nil {
		t.Fatal("the command line has no search command")
	}
	var props map[string]json.RawMessage
	for _, tool := range (&mcpTools{root: root}).list() {
		if tool.Name != "search" {
			continue
		}
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Fatalf("the search tool's input schema is not JSON: %v", err)
		}
		props = schema.Properties
	}
	if props == nil {
		t.Fatal("nopacs mcp lists no search tool")
	}
	program := tui.SearchRequestFields()

	for f, s := range searchFields {
		switch {
		case (s.flag == "") == (s.flagWhy == ""):
			t.Errorf("%s: name the flag or say why there is none, not both or neither", f)
		case s.flag != "" && cmd.Flags().Lookup(s.flag) == nil:
			t.Errorf("%s: nopacs search has no flag --%s", f, s.flag)
		}
		switch {
		case (s.prop == "") == (s.propWhy == ""):
			t.Errorf("%s: name the tool property or say why there is none, not both or neither", f)
		case s.prop != "" && props[s.prop] == nil:
			t.Errorf("%s: the search tool has no property %q", f, s.prop)
		}
		if has := slices.Contains(program, f); !has && s.programWhy == "" {
			t.Errorf("%s: the program never sets it and no reason says why", f)
		}
	}
}
