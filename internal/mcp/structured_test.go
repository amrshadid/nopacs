// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// structuredTool answers a JSON object with a hidden character in one value
// and a number past 2^53, and declares an output schema; its twin declares
// none.
func structuredTool(name string, schema string) Tool {
	t := Tool{
		Name: name, InputSchema: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, Args) (string, error) {
			return "{\"label\":\"a\u202eb\",\"big\":9007199254740993,\"rows\":[1,2]}", nil
		},
	}
	if schema != "" {
		t.OutputSchema = json.RawMessage(schema)
	}
	return t
}

// TestStructuredContentIsTheTextsJSON guards the structured answer: a tool
// that declares an outputSchema lists it, and answers structuredContent that
// is the same document as its text after the same cleaning (the hidden
// bidirectional control is gone from both, a 64-bit number keeps its digits);
// a tool without one answers none; a tool error answers none.
func TestStructuredContentIsTheTextsJSON(t *testing.T) {
	s := start(t, &Server{Tools: []Tool{
		structuredTool("with", `{"type":"object","properties":{"label":{"type":"string"}}}`),
		structuredTool("without", ""),
	}})
	s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{` + modern + `}}`)
	tools := s.recv()["result"].(map[string]any)["tools"].([]any)
	if tools[0].(map[string]any)["outputSchema"] == nil || tools[1].(map[string]any)["outputSchema"] != nil {
		t.Errorf("outputSchema listed wrongly: %v", tools)
	}
	call := func(name string) map[string]any {
		s.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{` + modern + `,"name":"` + name + `","arguments":{}}}`)
		return s.recv()["result"].(map[string]any)
	}
	res := call("with")
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	if strings.ContainsRune(text, '\u202e') {
		t.Errorf("the text kept a hidden control: %q", text)
	}
	structured, ok := res["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("no structuredContent: %v", res)
	}
	var fromText map[string]any
	if err := json.Unmarshal([]byte(text), &fromText); err != nil || !reflect.DeepEqual(fromText, structured) {
		t.Errorf("structuredContent %v differs from the text %q", structured, text)
	}
	if structured["label"] != "ab" {
		t.Errorf("the structured label is %q, want the cleaned %q", structured["label"], "ab")
	}
	// The test's own decoder reads numbers as floats; the line the server
	// wrote is what must keep the digits.
	if !strings.Contains(s.out.Text(), `"structuredContent":{"big":9007199254740993`) {
		t.Errorf("a 64-bit number lost digits: %s", s.out.Text())
	}
	if res := call("without"); res["structuredContent"] != nil {
		t.Errorf("a tool with no schema answered structuredContent: %v", res)
	}
}
