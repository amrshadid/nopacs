// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

// jsonKinds maps a JSON Schema type to what a decoded value of it is.
var jsonKinds = map[string]string{"string": "string", "boolean": "bool", "array": "[]interface {}", "object": "map[string]interface {}", "integer": "float64"}

// TestMCPAnswersStructuredContentBesideTheText guards the structured answers:
// every tool that declares an outputSchema answers, in a real session,
// structuredContent that is the same JSON as its text, and each member the
// schema names has the type it declares; a tool error carries none. It runs
// the read tools, a tool that runs commands (a read and a preview), the disc
// tools and the download.
func TestMCPAnswersStructuredContentBesideTheText(t *testing.T) {
	m, r, _ := discRig(t)
	archiveSeries(r, 1, 1)
	schemas := map[string]map[string]any{}
	for _, tool := range m.request("tools/list", "")["tools"].([]any) {
		def := tool.(map[string]any)
		if s, ok := def["outputSchema"].(map[string]any); ok {
			schemas[def["name"].(string)] = s["properties"].(map[string]any)
		}
	}
	if len(schemas) < 20 {
		t.Fatalf("only %d tools declare an outputSchema", len(schemas))
	}
	for _, name := range []string{"agent_guide", "command_help", "contact_sheet", "view_series", "view_instance"} {
		if _, ok := schemas[name]; ok {
			t.Errorf("%s answers text or pictures and declares an outputSchema", name)
		}
	}
	calls := []struct{ tool, args string }{
		{"list_tenants", `{}`},
		{"list_patients", `{"tenant":"lab1"}`},
		{"list_studies", `{"tenant":"lab1","patient":"pat-01"}`},
		{"list_series", `{"tenant":"lab1","patient":"pat-01","study":"stu-01"}`},
		{"search", `{"tenant":"lab1","condition":"Modality == \"MR\"","count":true}`},
		{"search_attributes", `{"tenant":"lab1"}`},
		{"series_metadata", `{"tenant":"lab1","patient":"pat-01","study":"stu-01","series":"3"}`},
		{"export_search", `{"tenant":"lab1"}`},
		{"list_jobs", `{"tenant":"lab1"}`},
		{"manage_settings", `{"action":"setting list"}`},
		{"manage_receivers", `{"action":"receiver delete","args":["lab1","upload"]}`},
		{"dicomdir_tree", `{"path":"cd-01"}`},
		{"upload_selection", `{"tenant":"lab1","path":"cd-01"}`},
		{"download_data", `{"tenant":"lab1","refs":["pat-p"],"name":"s"}`},
	}
	for _, c := range calls {
		props, declared := schemas[c.tool]
		if !declared {
			t.Errorf("%s declares no outputSchema", c.tool)
			continue
		}
		res := m.request("tools/call", fmt.Sprintf(`"name":%q,"arguments":%s`, c.tool, c.args))
		text := res["content"].([]any)[0].(map[string]any)["text"].(string)
		if res["isError"] == true {
			t.Errorf("%s %s: %s", c.tool, c.args, text)
			continue
		}
		structured, ok := res["structuredContent"].(map[string]any)
		var fromText map[string]any
		if err := json.Unmarshal([]byte(text), &fromText); err != nil {
			t.Errorf("%s: the text is not a JSON object: %q", c.tool, text)
			continue
		}
		if !ok || !reflect.DeepEqual(structured, fromText) {
			t.Errorf("%s: structuredContent differs from the text:\n%v\n%s", c.tool, res["structuredContent"], text)
			continue
		}
		for member, v := range structured {
			decl, ok := props[member].(map[string]any)
			if !ok {
				continue
			}
			if want := jsonKinds[decl["type"].(string)]; fmt.Sprintf("%T", v) != want {
				t.Errorf("%s: member %s is a %T, its schema says %s", c.tool, member, v, decl["type"])
			}
		}
	}
	// A refusal is a tool error with its text and no structured part.
	res := m.request("tools/call", `"name":"list_patients","arguments":{"tenant":"nope"}`)
	if res["isError"] != true || res["structuredContent"] != nil {
		t.Errorf("a refusal: %v", res)
	}
	if code := m.close(); code != 0 {
		t.Errorf("exit %d", code)
	}
}
