// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// session is a server served over pipes, and the client's end of them.
type session struct {
	t    *testing.T
	in   *io.PipeWriter
	out  *bufio.Scanner
	done chan error
	logs *logLines
}

// logLines collects what the server logs.
type logLines struct {
	mu    sync.Mutex
	lines []string
}

// add keeps one line.
func (l *logLines) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, s)
}

// all returns every line kept.
func (l *logLines) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

// echoTool answers its "text" argument, or fails with it when "fail" is set.
func echoTool() Tool {
	return Tool{
		Name: "echo", Title: "Echo", Description: "Answers its text.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"},"fail":{"type":"boolean"},"n":{"type":"integer"}},"required":["text"]}`),
		Call: func(_ context.Context, a Args) (string, error) {
			s, err := a.String("text", 100)
			if err != nil {
				return "", err
			}
			if f, _ := a.Bool("fail"); f {
				return "", errors.New("NOT_FOUND: " + s)
			}
			return s, nil
		},
	}
}

// blockTool waits until its call is canceled or released.
func blockTool(release <-chan struct{}) Tool {
	return Tool{
		Name: "block", Description: "Waits.", InputSchema: json.RawMessage(`{"type":"object"}`),
		Call: func(ctx context.Context, _ Args) (string, error) {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-release:
				return "released", nil
			}
		},
	}
}

// start serves s on pipes.
func start(t *testing.T, s *Server) *session {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	logs := &logLines{}
	s.Log = logs.add
	done := make(chan error, 1)
	go func() {
		done <- s.Serve(context.Background(), inR, outW)
		_ = outW.Close()
	}()
	sc := bufio.NewScanner(outR)
	sc.Buffer(make([]byte, 0, 1<<20), 4<<20)
	ss := &session{t: t, in: inW, out: sc, done: done, logs: logs}
	t.Cleanup(func() {
		_ = inW.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Serve: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("the server did not end after its input closed")
		}
	})
	return ss
}

// send writes one line.
func (s *session) send(line string) {
	s.t.Helper()
	if _, err := io.WriteString(s.in, line+"\n"); err != nil {
		s.t.Fatalf("writing %q: %v", line, err)
	}
}

// recv reads one message.
func (s *session) recv() map[string]any {
	s.t.Helper()
	if !s.out.Scan() {
		s.t.Fatalf("no message: %v", s.out.Err())
	}
	var m map[string]any
	if err := json.Unmarshal(s.out.Bytes(), &m); err != nil {
		s.t.Fatalf("not JSON: %q", s.out.Text())
	}
	return m
}

// modern is the _meta of a modern request.
const modern = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`

// errCode returns a response's error code, 0 for none.
func errCode(m map[string]any) int {
	e, ok := m["error"].(map[string]any)
	if !ok {
		return 0
	}
	return int(e["code"].(float64))
}

// TestLegacyHandshakeAndTools guards the earlier revisions' session:
// initialize answers the version asked for when served (and the newest
// earlier one when not), and tools/list and tools/call then work without
// _meta, with no resultType.
func TestLegacyHandshakeAndTools(t *testing.T) {
	s := start(t, &Server{Name: "n", Version: "v", Instructions: "use it", Tools: []Tool{echoTool()}})
	s.send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`)
	r := s.recv()
	res := r["result"].(map[string]any)
	if res["protocolVersion"] != "2025-06-18" || res["instructions"] != "use it" || res["serverInfo"].(map[string]any)["name"] != "n" {
		t.Errorf("initialize: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	s.send(`{"jsonrpc":"2.0","id":"a","method":"tools/list"}`)
	r = s.recv()
	tools := r["result"].(map[string]any)["tools"].([]any)
	if r["id"] != "a" || len(tools) != 1 || tools[0].(map[string]any)["name"] != "echo" {
		t.Errorf("tools/list: %v", r)
	}
	if _, ok := r["result"].(map[string]any)["resultType"]; ok {
		t.Errorf("a legacy answer carries resultType: %v", r)
	}
	if ann := tools[0].(map[string]any)["annotations"].(map[string]any); ann["readOnlyHint"] != true {
		t.Errorf("annotations: %v", ann)
	}
	s.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"}}}`)
	r = s.recv()
	res = r["result"].(map[string]any)
	if res["isError"] != false || res["content"].([]any)[0].(map[string]any)["text"] != "hi" {
		t.Errorf("tools/call: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	if r = s.recv(); r["id"].(float64) != 3 || fmt.Sprint(r["result"]) != "map[]" {
		t.Errorf("ping: %v", r)
	}

	s2 := start(t, &Server{Tools: []Tool{echoTool()}})
	s2.send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	if v := s2.recv()["result"].(map[string]any)["protocolVersion"]; v != LegacyVersions[0] {
		t.Errorf("an unknown version was answered %v, want %s", v, LegacyVersions[0])
	}
}

// TestModernRequests guards the stateless revision: a request with its
// version and capabilities in _meta is served without initialize, with
// resultType, serverInfo and the caching fields; server/discover lists the
// versions; an unknown version is -32022 with the supported list; missing
// capabilities is -32602; and a request with neither _meta nor initialize is
// -32602 naming both ways in.
func TestModernRequests(t *testing.T) {
	s := start(t, &Server{Name: "n", Version: "v", Tools: []Tool{echoTool()}})
	s.send(`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{` + modern + `}}`)
	r := s.recv()
	res := r["result"].(map[string]any)
	if res["resultType"] != "complete" || res["supportedVersions"].([]any)[0] != ModernVersion || res["cacheScope"] != "private" || res["ttlMs"] == nil {
		t.Errorf("discover: %v", r)
	}
	if res["_meta"].(map[string]any)[metaServerInfo].(map[string]any)["name"] != "n" {
		t.Errorf("serverInfo: %v", res["_meta"])
	}
	s.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"text":"x"},` + modern + `}}`)
	if res := s.recv()["result"].(map[string]any); res["resultType"] != "complete" || res["isError"] != false {
		t.Errorf("modern tools/call: %v", res)
	}
	s.send(`{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2030-01-01","io.modelcontextprotocol/clientCapabilities":{}}}}`)
	r = s.recv()
	if errCode(r) != -32022 || !strings.Contains(fmt.Sprint(r["error"]), "2026-07-28") || !strings.Contains(fmt.Sprint(r["error"]), "2030-01-01") {
		t.Errorf("unsupported version: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`)
	if r = s.recv(); errCode(r) != -32602 || !strings.Contains(fmt.Sprint(r["error"]), "clientCapabilities") {
		t.Errorf("missing capabilities: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":5,"method":"tools/list"}`)
	if r = s.recv(); errCode(r) != -32602 || !strings.Contains(fmt.Sprint(r["error"]), "initialize") {
		t.Errorf("no version at all: %v", r)
	}
}

// TestToolErrors guards the line between the two kinds of failure: an
// unknown tool is a protocol error; an unknown argument, a missing required
// one, and the tool's own failure are tool errors the assistant reads.
func TestToolErrors(t *testing.T) {
	s := start(t, &Server{Tools: []Tool{echoTool()}})
	call := func(id int, args string) map[string]any {
		s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"echo","arguments":%s,%s}}`, id, args, modern))
		return s.recv()
	}
	text := func(r map[string]any) (string, bool) {
		res := r["result"].(map[string]any)
		return res["content"].([]any)[0].(map[string]any)["text"].(string), res["isError"].(bool)
	}
	if txt, isErr := text(call(1, `{"text":"a","Text":"b"}`)); !isErr || !strings.Contains(txt, `unknown argument "Text"`) {
		t.Errorf("an argument differing in case: %q %v", txt, isErr)
	}
	if txt, isErr := text(call(2, `{}`)); !isErr || !strings.Contains(txt, `"text" is required`) {
		t.Errorf("a missing argument: %q %v", txt, isErr)
	}
	if txt, isErr := text(call(3, `{"text":"gone","fail":true}`)); !isErr || txt != "NOT_FOUND: gone" {
		t.Errorf("a failing tool: %q %v", txt, isErr)
	}
	if txt, isErr := text(call(4, `{"text":"a","text":"b"}`)); !isErr || !strings.Contains(txt, "twice") {
		t.Errorf("a repeated argument: %q %v", txt, isErr)
	}
	s.send(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"nope",` + modern + `}}`)
	if r := s.recv(); errCode(r) != -32602 || !strings.Contains(fmt.Sprint(r["error"]), "Unknown tool") {
		t.Errorf("an unknown tool: %v", r)
	}
	if strings.Contains(s.logs.all(), "gone") {
		t.Errorf("the log holds an argument:\n%s", s.logs.all())
	}
}

// TestMalformedInput guards the hostile-input rules: a line that is not JSON
// is -32700 with a null id, a batch and a null id are -32600, a line over
// MaxLine is refused without ending the stream, a repeated "method" is
// refused, and the server keeps serving after each.
func TestMalformedInput(t *testing.T) {
	s := start(t, &Server{MaxLine: 200, Tools: []Tool{echoTool()}})
	s.send(`{not json`)
	if r := s.recv(); errCode(r) != -32700 || r["id"] != nil {
		t.Errorf("not JSON: %v", r)
	}
	s.send(`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`)
	if r := s.recv(); errCode(r) != -32600 {
		t.Errorf("a batch: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":null,"method":"ping"}`)
	if r := s.recv(); errCode(r) != -32600 {
		t.Errorf("a null id: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":1,"method":"ping","x":"` + strings.Repeat("a", 500) + `"}`)
	if r := s.recv(); errCode(r) != -32600 || !strings.Contains(fmt.Sprint(r["error"]), "longer than 200") {
		t.Errorf("a long line: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":2,"method":"ping","method":"tools/list"}`)
	if r := s.recv(); errCode(r) != -32600 || !strings.Contains(fmt.Sprint(r["error"]), "twice") {
		t.Errorf("a repeated method: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	if r := s.recv(); r["id"].(float64) != 3 || errCode(r) != 0 {
		t.Errorf("after the refusals: %v", r)
	}
}

// TestCancelAndBusy guards the bounds on work: a request past MaxInFlight
// waits for a slot, one past MaxQueued is refused at once, and
// a cancellation notification stops the request it names, no answer is sent for
// it, and the waiting request then runs.
func TestCancelAndBusy(t *testing.T) {
	release := make(chan struct{})
	s := start(t, &Server{MaxInFlight: 1, MaxQueued: 2, Tools: []Tool{blockTool(release), echoTool()}})
	s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"block",` + modern + `}}`)
	time.Sleep(50 * time.Millisecond)
	s.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"text":"waited"},` + modern + `}}`)
	s.send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"text":"x"},` + modern + `}}`)
	if r := s.recv(); r["id"].(float64) != 3 || errCode(r) != -32603 || !strings.Contains(fmt.Sprint(r["error"]), "busy") {
		t.Errorf("past the bound: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","method":"` + methodCancel + `","params":{"requestId":1,"reason":"user"}}`)
	// The canceled call frees its slot; the waiting call runs, and its
	// answer is the next message, so none was sent for request 1.
	r := s.recv()
	if r["id"].(float64) != 2 || errCode(r) != 0 || !strings.Contains(fmt.Sprint(r["result"]), "waited") {
		t.Fatalf("after the cancellation: %v", r)
	}
	if !strings.Contains(s.logs.all(), "canceled after") {
		t.Errorf("the log does not say the call was canceled:\n%s", s.logs.all())
	}
	close(release)
}

// TestResultBoundAndTimeout guards the bounds on an answer: a tool's text
// over MaxResult is replaced by a tool error that says so, and a call past
// Timeout is stopped with a tool error.
func TestResultBoundAndTimeout(t *testing.T) {
	big := Tool{Name: "big", InputSchema: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, Args) (string, error) { return strings.Repeat("x", 1000), nil }}
	s := start(t, &Server{MaxResult: 100, Timeout: 50 * time.Millisecond, Tools: []Tool{big, blockTool(make(chan struct{}))}})
	s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"big",` + modern + `}}`)
	res := s.recv()["result"].(map[string]any)
	if txt := res["content"].([]any)[0].(map[string]any)["text"].(string); res["isError"] != true || !strings.Contains(txt, "more than the 100") {
		t.Errorf("an answer too long: %v", res)
	}
	s.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"block",` + modern + `}}`)
	res = s.recv()["result"].(map[string]any)
	if txt := res["content"].([]any)[0].(map[string]any)["text"].(string); res["isError"] != true || !strings.Contains(txt, "longer than 50ms") {
		t.Errorf("a call past its time: %v", res)
	}
}

// TestResources guards resources: the list, the templates, a read, and a
// URI not served, which is -32002 for an earlier client and -32602 for a
// modern one.
func TestResources(t *testing.T) {
	read := func(_ context.Context, uri string) (Contents, error) {
		if uri == "x://guide" {
			return Contents{MIMEType: "text/plain", Text: "some text"}, nil
		}
		return Contents{}, ErrUnknownResource
	}
	list := func(context.Context) ([]Resource, error) {
		return []Resource{{URI: "x://guide", Name: "guide", MIMEType: "text/plain"}}, nil
	}
	s := start(t, &Server{Resources: list, Read: read, Templates: []ResourceTemplate{{URITemplate: "x://t/{a}", Name: "t"}}})
	s.send(`{"jsonrpc":"2.0","id":1,"method":"resources/list","params":{` + modern + `}}`)
	if r := s.recv(); r["result"].(map[string]any)["resources"].([]any)[0].(map[string]any)["uri"] != "x://guide" {
		t.Errorf("resources/list: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":2,"method":"resources/templates/list","params":{` + modern + `}}`)
	if r := s.recv(); r["result"].(map[string]any)["resourceTemplates"].([]any)[0].(map[string]any)["uriTemplate"] != "x://t/{a}" {
		t.Errorf("templates: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"x://guide",` + modern + `}}`)
	if r := s.recv(); r["result"].(map[string]any)["contents"].([]any)[0].(map[string]any)["text"] != "some text" {
		t.Errorf("read: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"x://nope",` + modern + `}}`)
	if r := s.recv(); errCode(r) != -32602 {
		t.Errorf("a modern read of nothing: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":5,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)
	s.recv()
	s.send(`{"jsonrpc":"2.0","id":6,"method":"resources/read","params":{"uri":"x://nope"}}`)
	if r := s.recv(); errCode(r) != -32002 {
		t.Errorf("a legacy read of nothing: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":7,"method":"resources/list","params":{"cursor":"zz"}}`)
	if r := s.recv(); errCode(r) != -32602 {
		t.Errorf("a cursor never given: %v", r)
	}
}

// TestSchemaRefused guards Serve's check of the tools: a schema that is not
// an object schema, or a tool named twice, is refused before anything is
// read.
func TestSchemaRefused(t *testing.T) {
	for name, tools := range map[string][]Tool{
		"not an object": {{Name: "a", InputSchema: json.RawMessage(`{"type":"string"}`)}},
		"bad required":  {{Name: "a", InputSchema: json.RawMessage(`{"type":"object","required":["x"]}`)}},
		"twice":         {echoTool(), echoTool()},
	} {
		s := &Server{Tools: tools}
		if err := s.Serve(context.Background(), strings.NewReader(""), io.Discard); err == nil {
			t.Errorf("%s: served", name)
		}
	}
}
