// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"net/http"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// orderOf writes the order of a request as the command's --order does.
func orderOf(req *v1.SearchRequest) string {
	var parts []string
	for _, o := range req.GetOrder() {
		parts = append(parts, o.GetField()+map[bool]string{true: " desc", false: ""}[o.GetDescending()])
	}
	return strings.Join(parts, ", ")
}

// TestMCPSearchTakesAnOrder guards the order argument of search and
// export_search: it is read as the command's --order reads it (a comma list
// of FIELD [asc|desc], a tag's comma kept in its parentheses) and reaches the
// search request and the export's order parameter; a text that is not that
// form is refused naming the argument before any request; a field the level
// cannot sort by is refused by the server with its reason as a tool error;
// and both tools' schemas describe the argument and point to the sortable
// mark of search_attributes.
func TestMCPSearchTakesAnOrder(t *testing.T) {
	r := maskedRig(t)
	var exportOrder string
	inner := r.fake.ExportHandler
	r.fake.ExportHandler = func(w http.ResponseWriter, req *http.Request) {
		exportOrder = req.URL.Query().Get("order")
		inner(w, req)
	}
	m := startMCP(t, r.env)

	for _, tool := range m.request("tools/list", "")["tools"].([]any) {
		tl := tool.(map[string]any)
		if tl["name"] != "search" && tl["name"] != "export_search" {
			continue
		}
		props := tl["inputSchema"].(map[string]any)["properties"].(map[string]any)
		order, ok := props["order"].(map[string]any)
		if !ok {
			t.Errorf("%v takes no order argument", tl["name"])
			continue
		}
		if d, _ := order["description"].(string); !strings.Contains(d, "search_attributes") || !strings.Contains(d, "sortable") {
			t.Errorf("the order of %v is described as %q, want it to point to the sortable mark of search_attributes", tl["name"], d)
		}
	}

	text, isErr := m.tool("search", `{"tenant":"lab1","level":"study","order":"study.date DESC, (0020,000D), calling_ae asc"}`)
	if isErr {
		t.Fatalf("search with an order: %s", text)
	}
	reqs := r.fake.SearchRequests()
	if got := orderOf(reqs[len(reqs)-1]); got != "study.date desc, (0020,000D), calling_ae" {
		t.Errorf("the search request carried the order %q, want study.date desc, (0020,000D), calling_ae", got)
	}

	before := len(r.fake.SearchRequests())
	for _, bad := range []string{"study.date sideways up", ", Modality", "study.date,"} {
		text, isErr := m.tool("search", `{"tenant":"lab1","order":"`+bad+`"}`)
		if !isErr || !strings.HasPrefix(text, "INVALID_ARGUMENT: ") || !strings.Contains(text, `"order"`) {
			t.Errorf("order %q: error %v, %q; want INVALID_ARGUMENT naming the order", bad, isErr, text)
		}
	}
	if len(r.fake.SearchRequests()) != before {
		t.Error("a malformed order reached the server")
	}

	text, isErr = m.tool("search", `{"tenant":"lab1","level":"study","order":"Modality"}`)
	if !isErr || !strings.Contains(text, "Modality") || !strings.Contains(text, "level") {
		t.Errorf("a series field at the study level: error %v, %q; want the server's refusal naming Modality", isErr, text)
	}

	text, isErr = m.tool("export_search", `{"tenant":"lab1","level":"study","order":"study.date DESC,calling_ae"}`)
	if isErr {
		t.Fatalf("export_search with an order: %s", text)
	}
	if exportOrder != "study.date desc, calling_ae" {
		t.Errorf("the export asked for the order %q, want study.date desc, calling_ae", exportOrder)
	}
	if text, isErr = m.tool("export_search", `{"tenant":"lab1","order":"a b c"}`); !isErr || !strings.Contains(text, `"order"`) {
		t.Errorf("export_search with a malformed order: error %v, %q", isErr, text)
	}
}
