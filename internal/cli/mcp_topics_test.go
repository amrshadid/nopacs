// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"slices"
	"strings"
	"testing"
)

// TestMCPTopics guards the topic tools for a masked key: get_topics and
// list_topic_names read at once and answer the server's rows; add_topics and
// remove_topics each answer a preview with what the row holds now and change
// nothing until the token comes back; each tool's description says a topic
// grants nothing, and the hints say a removal changes data; a name that
// cannot be a topic is refused before any request; and a row the masked key
// may not see is answered not found, never an empty list.
func TestMCPTopics(t *testing.T) {
	r := maskedRig(t)
	m := startMCP(t, r.env)

	hints := map[string]map[string]any{}
	descs := map[string]string{}
	for _, tool := range m.request("tools/list", "")["tools"].([]any) {
		tl := tool.(map[string]any)
		name, _ := tl["name"].(string)
		hints[name], _ = tl["annotations"].(map[string]any)
		descs[name], _ = tl["description"].(string)
	}
	for _, name := range []string{"add_topics", "remove_topics", "get_topics", "list_topic_names"} {
		if descs[name] == "" {
			t.Fatalf("nopacs mcp lists no tool %s", name)
		}
	}
	for _, name := range []string{"add_topics", "remove_topics", "get_topics"} {
		if d := descs[name]; !strings.Contains(d, "grants nothing") && name != "get_topics" || !strings.Contains(d, "patient") {
			t.Errorf("the description of %s is %q, want it to say what a topic is and how a row is named", name, d)
		}
	}
	if h := hints["get_topics"]; h["readOnlyHint"] != true {
		t.Errorf("get_topics hints %v, want read only", h)
	}
	if h := hints["add_topics"]; h["readOnlyHint"] != false || h["destructiveHint"] != false || h["idempotentHint"] != true {
		t.Errorf("add_topics hints %v, want a change that is not destructive and is idempotent", h)
	}
	if h := hints["remove_topics"]; h["readOnlyHint"] != false || h["destructiveHint"] != true {
		t.Errorf("remove_topics hints %v, want a destructive change", h)
	}

	add := `{"action":"topic add","args":["lab1","pat-01/stu-01","to-check","batch-3"]}`
	p := m.toolDoc("add_topics", add)
	token, _ := p["confirmToken"].(string)
	if p["preview"] != true || token == "" || !strings.Contains(p["commandLine"].(string), "nopacs topic add") || !strings.Contains(p["commandLine"].(string), "to-check") {
		t.Fatalf("the add's preview is %v, want a token and the command line", p)
	}
	if got := r.fake.TopicsOf("lab1", "pat-01/stu-01"); len(got) != 0 {
		t.Fatalf("the preview put %v on the row, want nothing", got)
	}
	if done := m.toolDoc("add_topics", withToken(add, token)); done["done"] != true {
		t.Fatalf("the confirmed add is %v", done)
	}
	if got := r.fake.TopicsOf("lab1", "pat-01/stu-01"); !slices.Equal(got, []string{"batch-3", "to-check"}) {
		t.Fatalf("the server holds %v, want batch-3 and to-check", got)
	}

	got := m.toolDoc("get_topics", `{"tenant":"lab1","patient":"pat-01","study":"stu-01"}`)
	topics, _ := got["row"].(map[string]any)["topics"].([]any)
	if len(topics) != 2 || topics[0].(map[string]any)["topic"] != "batch-3" || topics[1].(map[string]any)["topic"] != "to-check" {
		t.Errorf("get_topics answered %v, want the two topics in order of name", got)
	}
	names := m.toolDoc("list_topic_names", `{"tenant":"lab1","level":"study"}`)
	rows, _ := names["names"].([]any)
	if len(rows) != 2 || rows[0].(map[string]any)["topic"] != "batch-3" || rows[0].(map[string]any)["rows"] != "1" {
		t.Errorf("list_topic_names answered %v, want the two names with one row each", names)
	}

	remove := `{"action":"topic remove","args":["lab1","pat-01/stu-01","batch-3"]}`
	p = m.toolDoc("remove_topics", remove)
	token, _ = p["confirmToken"].(string)
	if p["preview"] != true || token == "" || p["current"] == nil || len(r.fake.TopicsOf("lab1", "pat-01/stu-01")) != 2 {
		t.Fatalf("the removal's preview is %v, want what the row holds, a token and nothing removed", p)
	}
	if done := m.toolDoc("remove_topics", withToken(remove, token)); done["done"] != true {
		t.Fatalf("the confirmed removal is %v", done)
	}
	if got := r.fake.TopicsOf("lab1", "pat-01/stu-01"); !slices.Equal(got, []string{"to-check"}) {
		t.Errorf("the server holds %v after the removal, want to-check", got)
	}

	// A name that cannot be a topic is refused by the command before any call
	// to the server, even with a token the preview gave.
	upper := `{"action":"topic add","args":["lab1","pat-01","Upper"]}`
	p = m.toolDoc("add_topics", upper)
	token, _ = p["confirmToken"].(string)
	text, isErr := m.tool("add_topics", withToken(upper, token))
	if !isErr || !strings.Contains(text, "INVALID_ARGUMENT") || !strings.Contains(text, "is not a topic") {
		t.Errorf("a name that is not a topic: error %v, %q; want INVALID_ARGUMENT saying so", isErr, text)
	}
	if got := r.fake.TopicsOf("lab1", "pat-01"); len(got) != 0 {
		t.Errorf("a refused name left %v on the patient", got)
	}
	text, isErr = m.tool("remove_topics", `{"action":"topic add","args":["lab1","pat-01","a"]}`)
	if !isErr || !strings.Contains(text, "not an action of remove_topics") {
		t.Errorf("another tool's action: error %v, %q; want it refused naming the tool", isErr, text)
	}
	text, isErr = m.tool("get_topics", `{"tenant":"lab1","patient":"pat-01","series":"ser-01"}`)
	if !isErr || !strings.Contains(text, `"series" needs "study"`) {
		t.Errorf("a series without its study: error %v, %q; want INVALID_ARGUMENT naming it", isErr, text)
	}

	// A row the masked key may not see is not found, and so is every change.
	r.fake.HideTopicRow("lab1", "pat-hidden")
	text, isErr = m.tool("get_topics", `{"tenant":"lab1","patient":"pat-hidden"}`)
	if !isErr || !strings.Contains(text, "NOT_FOUND") {
		t.Errorf("get_topics on a hidden row: error %v, %q; want NOT_FOUND", isErr, text)
	}
	hidden := `{"action":"topic add","args":["lab1","pat-hidden","a"]}`
	p = m.toolDoc("add_topics", hidden)
	token, _ = p["confirmToken"].(string)
	text, isErr = m.tool("add_topics", withToken(hidden, token))
	if !isErr || !strings.Contains(text, "NOT_FOUND") {
		t.Errorf("add_topics on a hidden row: error %v, %q; want NOT_FOUND", isErr, text)
	}
}
