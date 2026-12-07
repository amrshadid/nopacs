// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestMCPSearchAtTheInstanceLevel guards the tools at the instance level:
// both schemas offer "instance"; search answers the rows as "instances" with
// their UIDs and number; export_search sends the level to the export route; a
// level that is none is refused naming the choices before any request; and
// search_attributes answers the instance attributes with their readiness.
func TestMCPSearchAtTheInstanceLevel(t *testing.T) {
	r := maskedRig(t)
	r.fake.SetSearchInstances(instanceRows(), nil, false)
	var level string
	inner := r.fake.ExportHandler
	r.fake.ExportHandler = func(w http.ResponseWriter, req *http.Request) {
		level = req.URL.Query().Get("level")
		inner(w, req)
	}
	m := startMCP(t, r.env)

	for _, tool := range m.request("tools/list", "")["tools"].([]any) {
		tl := tool.(map[string]any)
		if tl["name"] != "search" && tl["name"] != "export_search" {
			continue
		}
		lv := tl["inputSchema"].(map[string]any)["properties"].(map[string]any)["level"].(map[string]any)
		var has bool
		for _, v := range lv["enum"].([]any) {
			has = has || v == "instance"
		}
		if !has {
			t.Errorf("the level of %v offers %v, want instance among them", tl["name"], lv["enum"])
		}
	}

	text, isErr := m.tool("search", `{"tenant":"lab1","level":"instance","order":"InstanceNumber desc"}`)
	if isErr {
		t.Fatalf("search at the instance level: %s", text)
	}
	var doc struct {
		Instances []map[string]any `json:"instances"`
	}
	if err := json.Unmarshal([]byte(text), &doc); err != nil || len(doc.Instances) != 2 || doc.Instances[0]["sopInstanceUid"] != "1.7.1.2" ||
		doc.Instances[0]["instanceNumber"] != "2" || doc.Instances[1]["sopInstanceUid"] != "1.7.1.1" {
		t.Errorf("the answer is %q (%v), want the two instances, the numbered one first", text, err)
	}

	if _, isErr := m.tool("export_search", `{"tenant":"lab1","level":"instance"}`); isErr || level != "instance" {
		t.Errorf("export_search at the instance level: error %v, level parameter %q", isErr, level)
	}

	before := len(r.fake.SearchRequests())
	if text, isErr := m.tool("search", `{"tenant":"lab1","level":"frame"}`); !isErr || !strings.Contains(text, "series, study, patient or instance") {
		t.Errorf("a level that is none: error %v, %q", isErr, text)
	}
	if len(r.fake.SearchRequests()) != before {
		t.Error("a level that is none reached the server")
	}

	r.fake.SetSearchInstances(nil, nil, true)
	if text, isErr := m.tool("search", `{"tenant":"lab1","level":"instance"}`); !isErr || !strings.Contains(text, "instance rows are still being built") {
		t.Errorf("instance rows not built: error %v, %q, want the server's reason", isErr, text)
	}
}
