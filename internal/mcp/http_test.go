// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// modernMeta is the _meta of a modern request.
const modernMeta = modern

// post answers one HTTP message and decodes its body.
func post(t *testing.T, s *Server, r HTTPRequest) (int, map[string]any) {
	t.Helper()
	a := s.ServeHTTPMessage(context.Background(), r)
	if len(a.Body) == 0 {
		return a.Status, nil
	}
	var m map[string]any
	if err := json.Unmarshal(a.Body, &m); err != nil {
		t.Fatalf("not JSON: %q", a.Body)
	}
	return a.Status, m
}

// TestHTTPModernRequests guards the modern era over HTTP: a request whose
// headers match its body is answered 200 with its result, and the headers
// are checked against the body, so a proxy that routes on them and the
// server that acts on the body see one request: a missing or different
// Mcp-Method, MCP-Protocol-Version or Mcp-Name is 400 with -32020, a
// version not served is 400 with -32022 and its list, a method not served
// is 404 with -32601, and a Base64 Mcp-Name is decoded before it is compared.
func TestHTTPModernRequests(t *testing.T) {
	s := &Server{Name: "t", Version: "1", Tools: []Tool{echoTool()}}
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"},` + modernMeta + `}}`
	status, m := post(t, s, HTTPRequest{Body: []byte(call), ProtocolVersion: ModernVersion, Method: "tools/call", Name: "echo"})
	if status != StatusOK || !strings.Contains(string(mustJSON(m)), `"text":"hi"`) || m["result"].(map[string]any)["resultType"] != "complete" {
		t.Fatalf("a matching call: %d %v", status, m)
	}
	b64 := "=?base64?" + base64.StdEncoding.EncodeToString([]byte("echo")) + "?="
	if status, m := post(t, s, HTTPRequest{Body: []byte(call), ProtocolVersion: ModernVersion, Method: "tools/call", Name: b64}); status != StatusOK || errCode(m) != 0 {
		t.Errorf("a Base64 Mcp-Name: %d %v", status, m)
	}
	cases := []struct {
		name string
		r    HTTPRequest
		code int
		st   int
	}{
		{"no Mcp-Method", HTTPRequest{Body: []byte(call), ProtocolVersion: ModernVersion, Name: "echo"}, codeHeaderMismatch, StatusBadRequest},
		{"another Mcp-Method", HTTPRequest{Body: []byte(call), ProtocolVersion: ModernVersion, Method: "tools/list", Name: "echo"}, codeHeaderMismatch, StatusBadRequest},
		{"no Mcp-Name", HTTPRequest{Body: []byte(call), ProtocolVersion: ModernVersion, Method: "tools/call"}, codeHeaderMismatch, StatusBadRequest},
		{"another Mcp-Name", HTTPRequest{Body: []byte(call), ProtocolVersion: ModernVersion, Method: "tools/call", Name: "other"}, codeHeaderMismatch, StatusBadRequest},
		{"no version header", HTTPRequest{Body: []byte(call), Method: "tools/call", Name: "echo"}, codeHeaderMismatch, StatusBadRequest},
		{"an older version header", HTTPRequest{Body: []byte(call), ProtocolVersion: "2025-11-25", Method: "tools/call", Name: "echo"}, codeHeaderMismatch, StatusBadRequest},
		{"a version not served", HTTPRequest{Body: []byte(strings.ReplaceAll(call, "2026-07-28", "2099-01-01")), ProtocolVersion: "2099-01-01", Method: "tools/call", Name: "echo"}, codeUnsupportedVersion, StatusBadRequest},
		{"a method not served", HTTPRequest{Body: []byte(`{"jsonrpc":"2.0","id":2,"method":"logging/setLevel","params":{` + modernMeta + `}}`), ProtocolVersion: ModernVersion, Method: "logging/setLevel"}, codeMethodNotFound, StatusNotFound},
		{"a batch", HTTPRequest{Body: []byte(`[` + call + `]`), ProtocolVersion: ModernVersion, Method: "tools/call", Name: "echo"}, codeInvalidRequest, StatusBadRequest},
		{"not JSON", HTTPRequest{Body: []byte(`{`), ProtocolVersion: ModernVersion}, codeParse, StatusBadRequest},
	}
	for _, c := range cases {
		status, m := post(t, s, c.r)
		if status != c.st || errCode(m) != c.code {
			t.Errorf("%s: %d %v; want %d with %d", c.name, status, m, c.st, c.code)
		}
	}
}

// TestHTTPEarlierEra guards the earlier era over HTTP, served without a
// session: an initialize is answered the version asked and fixes nothing,
// so a second client's initialize is answered too; a later request is served
// by the version its MCP-Protocol-Version header names, 2025-03-26 when it
// names none; a version not served is 400; and a notification is accepted
// with 202 and no body.
func TestHTTPEarlierEra(t *testing.T) {
	s := &Server{Name: "t", Version: "1", Tools: []Tool{echoTool()}}
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`
	for range 2 {
		status, m := post(t, s, HTTPRequest{Body: []byte(init)})
		if status != StatusOK || m["result"].(map[string]any)["protocolVersion"] != "2025-11-25" {
			t.Fatalf("initialize: %d %v", status, m)
		}
	}
	if status, m := post(t, s, HTTPRequest{Body: []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), ProtocolVersion: "2025-11-25"}); status != StatusAccepted || m != nil {
		t.Errorf("a notification: %d %v", status, m)
	}
	list := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	for _, v := range []string{"2025-11-25", ""} {
		status, m := post(t, s, HTTPRequest{Body: []byte(list), ProtocolVersion: v})
		if status != StatusOK || len(m["result"].(map[string]any)["tools"].([]any)) != 1 {
			t.Errorf("tools/list with version %q: %d %v", v, status, m)
		}
	}
	call := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"text":"x"}}}`
	if status, m := post(t, s, HTTPRequest{Body: []byte(call), ProtocolVersion: "2025-11-25"}); status != StatusOK || errCode(m) != 0 {
		t.Errorf("a call: %d %v", status, m)
	}
	if status, m := post(t, s, HTTPRequest{Body: []byte(list), ProtocolVersion: "1999-01-01"}); status != StatusBadRequest || errCode(m) != codeUnsupportedVersion {
		t.Errorf("an unknown version: %d %v", status, m)
	}
	if status, m := post(t, s, HTTPRequest{Body: []byte(list), ProtocolVersion: ModernVersion}); status != StatusBadRequest || errCode(m) != codeHeaderMismatch {
		t.Errorf("the modern header on a request without _meta: %d %v", status, m)
	}
	if status, m := post(t, s, HTTPRequest{Body: []byte(list), ProtocolVersion: "2025-11-25", Method: "tools/call"}); status != StatusBadRequest || errCode(m) != codeHeaderMismatch {
		t.Errorf("an Mcp-Method that differs: %d %v", status, m)
	}
	// The process's own stdio state is untouched: no version was fixed.
	if s.legacy != "" {
		t.Errorf("an HTTP initialize fixed %q", s.legacy)
	}
}

// TestHTTPCallBounds guards the bounds a tool runs within over HTTP: its
// call is stopped at Server.Timeout and answered a tool error that says so,
// and a client that closes its connection (ctx) ends the call.
func TestHTTPCallBounds(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	s := &Server{Name: "t", Version: "1", Tools: []Tool{blockTool(release)}, Timeout: 50 * time.Millisecond}
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"block","arguments":{}}}`
	start := time.Now()
	status, m := post(t, s, HTTPRequest{Body: []byte(call), ProtocolVersion: "2025-11-25"})
	if status != StatusOK || !strings.Contains(string(mustJSON(m)), "took longer than") || time.Since(start) > 5*time.Second {
		t.Errorf("a call past its time: %d %v", status, m)
	}
	s2 := &Server{Name: "t", Version: "1", Tools: []Tool{blockTool(release)}, Timeout: time.Minute}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	a := s2.ServeHTTPMessage(ctx, HTTPRequest{Body: []byte(call), ProtocolVersion: "2025-11-25"})
	if !strings.Contains(string(a.Body), `"isError":true`) {
		t.Errorf("a call whose client left: %s", a.Body)
	}
}

// mustJSON writes v as JSON.
func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// TestHTTPPrompts guards prompts over the HTTP transport: the list and a get
// are answered, the Mcp-Name header of a modern get must match the prompt's
// name in the body, and a server without prompts answers 404.
func TestHTTPPrompts(t *testing.T) {
	s := &Server{Name: "t", Version: "1", Tools: []Tool{echoTool()}, Prompts: testPrompts()}
	get := `{"jsonrpc":"2.0","id":1,"method":"prompts/get","params":{"name":"tour",` + modernMeta + `}}`
	status, m := post(t, s, HTTPRequest{Body: []byte(get), ProtocolVersion: ModernVersion, Method: "prompts/get", Name: "tour"})
	if status != StatusOK || !strings.Contains(string(mustJSON(m)), "Show me around.") {
		t.Errorf("a matching get: %d %v", status, m)
	}
	status, m = post(t, s, HTTPRequest{Body: []byte(get), ProtocolVersion: ModernVersion, Method: "prompts/get", Name: "other"})
	if status != StatusBadRequest || errCode(m) != codeHeaderMismatch {
		t.Errorf("another Mcp-Name: %d %v", status, m)
	}
	list := `{"jsonrpc":"2.0","id":2,"method":"prompts/list","params":{` + modernMeta + `}}`
	if status, m = post(t, s, HTTPRequest{Body: []byte(list), ProtocolVersion: ModernVersion, Method: "prompts/list"}); status != StatusOK || !strings.Contains(string(mustJSON(m)), `"name":"tour"`) {
		t.Errorf("list: %d %v", status, m)
	}
	none := &Server{Name: "t", Version: "1", Tools: []Tool{echoTool()}}
	if status, _ = post(t, none, HTTPRequest{Body: []byte(list), ProtocolVersion: ModernVersion, Method: "prompts/list"}); status != StatusNotFound {
		t.Errorf("a server without prompts: %d", status)
	}
}
