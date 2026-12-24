// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestMCPTopics guards the topic tools for a masked key: read_topics reads at
// once, in its two views, and answers the server's rows; add_topics and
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
	for _, name := range []string{"add_topics", "remove_topics", "read_topics"} {
		if descs[name] == "" {
			t.Fatalf("nopacs mcp lists no tool %s", name)
		}
	}
	for _, name := range []string{"get_topics", "list_topic_names"} {
		if descs[name] != "" {
			t.Errorf("nopacs mcp still lists %s, which read_topics answers", name)
		}
	}
	for _, name := range []string{"add_topics", "remove_topics", "read_topics"} {
		if d := descs[name]; !strings.Contains(d, "grants nothing") || !strings.Contains(d, "patient") {
			t.Errorf("the description of %s is %q, want it to say what a topic is and how a row is named", name, d)
		}
	}
	if h := hints["read_topics"]; h["readOnlyHint"] != true {
		t.Errorf("read_topics hints %v, want read only", h)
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

	got := m.toolDoc("read_topics", `{"view":"row","tenant":"lab1","patient":"pat-01","study":"stu-01"}`)
	topics, _ := got["row"].(map[string]any)["topics"].([]any)
	if len(topics) != 2 || topics[0].(map[string]any)["topic"] != "batch-3" || topics[1].(map[string]any)["topic"] != "to-check" {
		t.Errorf("read_topics (row) answered %v, want the two topics in order of name", got)
	}
	names := m.toolDoc("read_topics", `{"view":"names","tenant":"lab1","level":"study"}`)
	rows, _ := names["names"].([]any)
	if len(rows) != 2 || rows[0].(map[string]any)["topic"] != "batch-3" || rows[0].(map[string]any)["rows"] != "1" {
		t.Errorf("read_topics (names) answered %v, want the two names with one row each", names)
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
	text, isErr = m.tool("read_topics", `{"view":"row","tenant":"lab1","patient":"pat-01","series":"ser-01"}`)
	if !isErr || !strings.Contains(text, `"series" needs "study"`) {
		t.Errorf("a series without its study: error %v, %q; want INVALID_ARGUMENT naming it", isErr, text)
	}

	// A row the masked key may not see is not found, and so is every change.
	r.fake.HideTopicRow("lab1", "pat-hidden")
	text, isErr = m.tool("read_topics", `{"view":"row","tenant":"lab1","patient":"pat-hidden"}`)
	if !isErr || !strings.Contains(text, "NOT_FOUND") {
		t.Errorf("read_topics on a hidden row: error %v, %q; want NOT_FOUND", isErr, text)
	}
	hidden := `{"action":"topic add","args":["lab1","pat-hidden","a"]}`
	p = m.toolDoc("add_topics", hidden)
	token, _ = p["confirmToken"].(string)
	text, isErr = m.tool("add_topics", withToken(hidden, token))
	if !isErr || !strings.Contains(text, "NOT_FOUND") {
		t.Errorf("add_topics on a hidden row: error %v, %q; want NOT_FOUND", isErr, text)
	}
}

// TestMCPTopicsTakeAWholeChange guards the bound of add_topics and
// remove_topics: a call with 20 names is answered and puts all 20 on the row,
// as the command line and the API take them in one change; the schema says
// how many arguments a call takes; and a call with more names than a row may
// hold is refused before anything runs.
func TestMCPTopicsTakeAWholeChange(t *testing.T) {
	r := maskedRig(t)
	m := startMCP(t, r.env)
	for _, tool := range m.request("tools/list", "")["tools"].([]any) {
		tl := tool.(map[string]any)
		if name := tl["name"]; name == "add_topics" || name == "remove_topics" {
			args := tl["inputSchema"].(map[string]any)["properties"].(map[string]any)["args"].(map[string]any)
			if args["maxItems"] != float64(34) {
				t.Errorf("%s takes at most %v arguments, want the tenant, the row and 32 names", name, args["maxItems"])
			}
		}
	}
	call := func(n int) string {
		args := []string{"lab1", "pat-01/stu-01"}
		for i := range n {
			args = append(args, fmt.Sprintf("name-%02d", i))
		}
		b, err := json.Marshal(map[string]any{"action": "topic add", "args": args})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	add := call(20)
	p := m.toolDoc("add_topics", add)
	token, _ := p["confirmToken"].(string)
	if p["preview"] != true || token == "" {
		t.Fatalf("a call with 20 names answered %v, want a preview with a token", p)
	}
	if done := m.toolDoc("add_topics", withToken(add, token)); done["done"] != true {
		t.Fatalf("the confirmed call with 20 names is %v", done)
	}
	if got := r.fake.TopicsOf("lab1", "pat-01/stu-01"); len(got) != 20 || got[0] != "name-00" || got[19] != "name-19" {
		t.Fatalf("the server holds %v, want the 20 names", got)
	}
	text, isErr := m.tool("add_topics", call(33))
	if !isErr || !strings.Contains(text, "INVALID_ARGUMENT") || !strings.Contains(text, "args") {
		t.Errorf("a call with 33 names: error %v, %q; want INVALID_ARGUMENT naming args", isErr, text)
	}
}

// TestMCPChangeTopicsBySearch guards change_topics_by_search for a masked
// key: its description says what it does and that a topic grants nothing;
// the first call answers the server's preview (how many rows, the first of
// them) and a token and changes nothing; the call with the token makes the
// job and puts the names on the rows the search finds; a token does not do
// another change; a name that cannot be a topic and a level that is not one
// are refused at the preview; and its hints say it changes data.
func TestMCPChangeTopicsBySearch(t *testing.T) {
	r := maskedRig(t)
	m := startMCP(t, r.env)

	var desc string
	var hints map[string]any
	for _, tool := range m.request("tools/list", "")["tools"].([]any) {
		tl := tool.(map[string]any)
		if tl["name"] == "change_topics_by_search" {
			desc, _ = tl["description"].(string)
			hints, _ = tl["annotations"].(map[string]any)
		}
	}
	if !strings.Contains(desc, "grants nothing") || !strings.Contains(desc, "preview") || !strings.Contains(desc, "100000") {
		t.Fatalf("the description is %q, want what it does, its bound and that a topic grants nothing", desc)
	}
	if hints["readOnlyHint"] != false || hints["destructiveHint"] != true {
		t.Errorf("the hints are %v, want a change that may remove data", hints)
	}

	call := `{"action":"topic change","args":["lab1"],"flags":{"level":"series","query":"Modality == \"MR\"","add":["to-check"],"remove":["old"]}}`
	p := m.toolDoc("change_topics_by_search", call)
	token, _ := p["confirmToken"].(string)
	cl, _ := p["commandLine"].(string)
	if p["preview"] != true || token == "" || !strings.Contains(cl, "nopacs topic change") || !strings.Contains(cl, "--add=to-check") {
		t.Fatalf("the preview is %v, want a token and the command line", p)
	}
	if got := r.fake.TopicsOf("lab1", "pat-01/stu-01/3"); len(got) != 0 {
		t.Fatalf("the preview put %v on the row", got)
	}
	if job := r.fake.Job("lab1", "job_1"); job != nil {
		t.Fatalf("the preview made the job %v", job)
	}
	done := m.toolDoc("change_topics_by_search", withToken(call, token))
	if done["done"] != true {
		t.Fatalf("the confirmed change is %v", done)
	}
	if got := r.fake.TopicsOf("lab1", "pat-01/stu-01/3"); !slices.Equal(got, []string{"to-check"}) {
		t.Errorf("the row holds %v, want to-check", got)
	}
	if job := r.fake.Job("lab1", "job_1"); job.GetTopicsBatch() == nil || job.GetTopicsBatch().GetLevel() != "series" {
		t.Errorf("the job is %v, want a topics_batch of the series level", job)
	}

	// A token confirms the change it was given for, not another.
	other := strings.Replace(call, "to-check", "other", 1)
	if text, isErr := m.tool("change_topics_by_search", withToken(other, token)); !isErr || !strings.Contains(text, "INVALID_ARGUMENT") {
		t.Errorf("a token for another change: error %v, %q; want it refused", isErr, text)
	}

	// A name that is not a topic, and a level that is not one, are refused
	// by the command already at the preview, so no token is given for them.
	upper := `{"action":"topic change","args":["lab1"],"flags":{"level":"series","add":["Upper"]}}`
	if text, isErr := m.tool("change_topics_by_search", upper); !isErr || !strings.Contains(text, "is not a topic") {
		t.Errorf("a name that is not a topic: error %v, %q; want it refused", isErr, text)
	}
	badLevel := `{"action":"topic change","args":["lab1"],"flags":{"level":"instance","add":["a"]}}`
	if text, isErr := m.tool("change_topics_by_search", badLevel); !isErr || !strings.Contains(text, "--level is patient, study or series") {
		t.Errorf("a level that is not one: error %v, %q; want it refused", isErr, text)
	}
	if text, isErr := m.tool("add_topics", call); !isErr || !strings.Contains(text, "not an action of add_topics") {
		t.Errorf("another tool's action: error %v, %q; want it refused naming the tool", isErr, text)
	}
}
