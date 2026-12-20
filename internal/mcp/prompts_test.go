// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"strings"
	"testing"
)

// testPrompts is a server's prompts for the tests.
func testPrompts() []Prompt {
	return []Prompt{{Name: "tour", Title: "Tour", Description: "A tour.", Text: "Show me around."}}
}

// TestPrompts guards prompts/list and prompts/get in both eras: the
// capability is announced only when there are prompts, a prompt answers one
// user message, an unknown name and any argument are refused (nothing a
// client sends reaches the text), and the log names a known prompt only.
func TestPrompts(t *testing.T) {
	s := start(t, &Server{Tools: []Tool{echoTool()}, Prompts: testPrompts()})
	logs := s.logs
	s.send(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	init := s.recv()["result"].(map[string]any)
	if _, ok := init["capabilities"].(map[string]any)["prompts"]; !ok {
		t.Errorf("initialize does not announce prompts: %v", init)
	}
	for _, meta := range []string{"", "," + modern} {
		s.send(`{"jsonrpc":"2.0","id":1,"method":"prompts/list","params":{` + strings.TrimPrefix(meta, ",") + `}}`)
		list := s.recv()["result"].(map[string]any)["prompts"].([]any)
		if len(list) != 1 || list[0].(map[string]any)["name"] != "tour" {
			t.Errorf("prompts/list: %v", list)
		}
		args := ""
		if meta != "" {
			args = ","
		}
		s.send(`{"jsonrpc":"2.0","id":2,"method":"prompts/get","params":{"name":"tour"` + args + strings.TrimPrefix(meta, ",") + `}}`)
		msgs := s.recv()["result"].(map[string]any)["messages"].([]any)
		m := msgs[0].(map[string]any)
		if len(msgs) != 1 || m["role"] != "user" || m["content"].(map[string]any)["text"] != "Show me around." {
			t.Errorf("prompts/get: %v", msgs)
		}
	}
	for name, params := range map[string]string{
		"an unknown prompt":       `"name":"nope"`,
		"no name":                 `"x":1`,
		"an argument":             `"name":"tour","arguments":{"tenant":"lab1' or 1=1"}`,
		"a name that is a number": `"name":7`,
	} {
		s.send(`{"jsonrpc":"2.0","id":3,"method":"prompts/get","params":{` + params + `,` + modern + `}}`)
		r := s.recv()
		if r["error"] == nil || r["error"].(map[string]any)["code"] != float64(codeInvalidParams) {
			t.Errorf("%s: %v", name, r)
		}
	}
	s.send(`{"jsonrpc":"2.0","id":4,"method":"prompts/get","params":{"name":"tour","arguments":{},` + modern + `}}`)
	if r := s.recv(); r["error"] != nil {
		t.Errorf("empty arguments are none: %v", r)
	}
	all := logs.all()
	if !strings.Contains(all, "prompts/get tour: done") || strings.Contains(all, "nope") {
		t.Errorf("log lines:\n%s", all)
	}
}

// TestNoPromptsNoCapability guards a server without prompts: it does not
// claim the capability and answers the methods as not served.
func TestNoPromptsNoCapability(t *testing.T) {
	s := start(t, &Server{Tools: []Tool{echoTool()}})
	s.send(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if _, ok := s.recv()["result"].(map[string]any)["capabilities"].(map[string]any)["prompts"]; ok {
		t.Error("prompts announced with none")
	}
	s.send(`{"jsonrpc":"2.0","id":1,"method":"prompts/list","params":{}}`)
	if r := s.recv(); r["error"] == nil || r["error"].(map[string]any)["code"] != float64(codeMethodNotFound) {
		t.Errorf("prompts/list: %v", r)
	}
}
