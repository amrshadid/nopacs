// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// stepTool reports progress three times, the first two at once and the last
// after a pause past progressEvery, then answers "done".
func stepTool() Tool {
	return Tool{
		Name: "steps", Description: "Reports progress.", InputSchema: json.RawMessage(`{"type":"object"}`),
		Call: func(ctx context.Context, _ Args) (string, error) {
			ReportProgress(ctx, 1, 4, "one of four")
			ReportProgress(ctx, 2, 4, "two of four")
			time.Sleep(progressEvery + 100*time.Millisecond)
			ReportProgress(ctx, 1, 4, "back to one")
			ReportProgress(ctx, 3, 4, "three of four")
			return "done", nil
		},
	}
}

// TestProgressNotices guards progress: a call whose _meta carries a
// progressToken gets notifications/progress with that token before its
// answer, each value above the last and at most one a second (the notice
// sent at once after the first is dropped, as is one that goes back); a call
// without a token gets none; and no notice follows the answer.
func TestProgressNotices(t *testing.T) {
	s := start(t, &Server{Tools: []Tool{stepTool()}})
	s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"steps","arguments":{},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"progressToken":"tok-1"}}}`)
	var notices []map[string]any
	for {
		m := s.recv()
		if m["method"] == methodProgress {
			if _, ok := m["id"]; ok {
				t.Errorf("a notice carries an id: %v", m)
			}
			notices = append(notices, m["params"].(map[string]any))
			continue
		}
		if m["id"].(float64) != 1 || m["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"] != "done" {
			t.Fatalf("the answer: %v", m)
		}
		break
	}
	if len(notices) != 2 {
		t.Fatalf("%d notices, want 2: %v", len(notices), notices)
	}
	for i, want := range []float64{1, 3} {
		n := notices[i]
		if n["progressToken"] != "tok-1" || n["progress"] != want || n["total"] != 4.0 || !strings.Contains(n["message"].(string), "of four") {
			t.Errorf("notice %d: %v", i, n)
		}
	}

	s.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"steps","arguments":{},` + modern + `}}`)
	if m := s.recv(); m["method"] != nil || m["id"].(float64) != 2 {
		t.Errorf("a call without a token got %v", m)
	}
}

// TestToolTimeout guards Tool.Timeout: a tool that sets one runs past
// Server.Timeout, and a tool that does not is stopped at Server.Timeout with
// a tool error that names it.
func TestToolTimeout(t *testing.T) {
	slow := Tool{
		Name: "slow", Description: "Takes a while.", InputSchema: json.RawMessage(`{"type":"object"}`), Timeout: time.Minute,
		Call: func(ctx context.Context, _ Args) (string, error) {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(300 * time.Millisecond):
				return "finished", nil
			}
		},
	}
	s := start(t, &Server{Timeout: 100 * time.Millisecond, Tools: []Tool{slow, blockTool(make(chan struct{}))}})
	s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow","arguments":{},` + modern + `}}`)
	res := s.recv()["result"].(map[string]any)
	if res["isError"] != false || res["content"].([]any)[0].(map[string]any)["text"] != "finished" {
		t.Errorf("a tool with its own timeout: %v", res)
	}
	s.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"block","arguments":{},` + modern + `}}`)
	res = s.recv()["result"].(map[string]any)
	if res["isError"] != true || !strings.Contains(res["content"].([]any)[0].(map[string]any)["text"].(string), "longer than 100ms") {
		t.Errorf("a tool without one: %v", res)
	}

	h := &Server{Timeout: 100 * time.Millisecond, Tools: []Tool{slow}}
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow","arguments":{},` + modern + `}}`
	a := h.ServeHTTPMessage(context.Background(), HTTPRequest{Body: []byte(body), ProtocolVersion: ModernVersion, Method: "tools/call", Name: "slow"})
	if !strings.Contains(string(a.Body), "finished") {
		t.Errorf("over HTTP, a tool with its own timeout: %s", a.Body)
	}
}
