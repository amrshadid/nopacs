// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
)

// approveTool asks the person to approve "send 3 series to research" and
// answers what it was told: "changed" when accepted or not asked, an error
// naming the answer when declined or canceled. changes counts the changes
// it made.
func approveTool(changes *atomic.Int32) Tool {
	return Tool{
		Name: "send", Description: "Sends.", Changes: true,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"what":{"type":"string"}}}`),
		Call: func(ctx context.Context, _ Args) (string, error) {
			a, err := ApproverFrom(ctx).Approve(ctx, "send 3 series to research")
			if err != nil {
				return "", err
			}
			if a == Declined || a == Canceled {
				return "", fmt.Errorf("FAILED_PRECONDITION: %w: %s", ErrNotApproved, a)
			}
			changes.Add(1)
			return "changed, " + a.String(), nil
		},
	}
}

// modernWith is the _meta of a modern request whose client declares caps.
func modernWith(caps string) string {
	return `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":` + caps + `}`
}

// answerText returns the text of a tool answer and whether it is an error.
func answerText(t *testing.T, r map[string]any) (string, bool) {
	t.Helper()
	res, ok := r["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", r)
	}
	c, ok := res["content"].([]any)
	if !ok || len(c) == 0 {
		t.Fatalf("no content: %v", r)
	}
	return c[0].(map[string]any)["text"].(string), res["isError"] == true
}

// TestApprovalModern guards the question to the person for a 2026-07-28
// client that declares elicitation: the confirmed call is answered
// input_required with one elicitation/create input request (the message
// and a boolean form) and a requestState, and changes nothing; the same
// call again with the person's acceptance and the state makes the change,
// with a decline, a cancel or an unticked box it changes nothing and says
// so; with no answer it asks again; a state altered, issued for other
// arguments or by another server is a protocol error; a client that
// declares no form, or only URL mode, is not asked and the change goes on
// by its token alone.
func TestApprovalModern(t *testing.T) {
	var changes atomic.Int32
	srv := &Server{Tools: []Tool{approveTool(&changes)}}
	s := start(t, srv)
	caps := `{"elicitation":{}}`
	call := func(id int, args, extra string) map[string]any {
		s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{%s,"name":"send","arguments":%s%s}}`, id, modernWith(caps), args, extra))
		return s.recv()
	}
	r := call(1, `{"what":"x"}`, "")
	res := r["result"].(map[string]any)
	if res["resultType"] != "input_required" || res["requestState"] == nil {
		t.Fatalf("the first call: %v", r)
	}
	q := res["inputRequests"].(map[string]any)["approve"].(map[string]any)
	params := q["params"].(map[string]any)
	if q["method"] != "elicitation/create" || params["message"] != "send 3 series to research" ||
		params["requestedSchema"].(map[string]any)["properties"].(map[string]any)["approve"].(map[string]any)["type"] != "boolean" {
		t.Errorf("the question: %v", q)
	}
	if changes.Load() != 0 {
		t.Fatal("the question changed something")
	}
	state, _ := json.Marshal(res["requestState"])
	retry := func(id int, args, answer string) map[string]any {
		return call(id, args, `,"requestState":`+string(state)+`,"inputResponses":{"approve":`+answer+`}`)
	}
	for _, c := range []struct {
		name, answer, want string
		changed            bool
	}{
		{"declined", `{"action":"decline"}`, "declined", false},
		{"canceled", `{"action":"cancel"}`, "canceled", false},
		{"accepted unticked", `{"action":"accept","content":{"approve":false}}`, "declined", false},
		{"accepted", `{"action":"accept","content":{"approve":true}}`, "changed, accepted", true},
	} {
		before := changes.Load()
		text, isErr := answerText(t, retry(2, `{"what":"x"}`, c.answer))
		if !strings.Contains(text, c.want) || isErr == c.changed || (changes.Load() > before) != c.changed {
			t.Errorf("%s: %q (error %v), changes %d to %d", c.name, text, isErr, before, changes.Load())
		}
	}
	if r := call(3, `{"what":"x"}`, `,"requestState":`+string(state)); r["result"].(map[string]any)["resultType"] != "input_required" {
		t.Errorf("a retry with no answer: %v", r)
	}
	if r := retry(4, `{"what":"y"}`, `{"action":"accept","content":{"approve":true}}`); errCode(r) != codeInvalidParams {
		t.Errorf("a state for other arguments: %v", r)
	}
	bad := strings.Replace(string(state), "A", "B", 1)
	if bad == string(state) {
		bad = strings.Replace(string(state), "a", "b", 1)
	}
	if r := call(5, `{"what":"x"}`, `,"requestState":`+bad+`,"inputResponses":{"approve":{"action":"accept","content":{"approve":true}}}`); errCode(r) != codeInvalidParams {
		t.Errorf("an altered state: %v", r)
	}
	other := start(t, &Server{Tools: []Tool{approveTool(&changes)}})
	other.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{%s,"name":"send","arguments":{"what":"x"},"requestState":%s,"inputResponses":{"approve":{"action":"accept","content":{"approve":true}}}}}`,
		modernWith(caps), state))
	if r := other.recv(); errCode(r) != codeInvalidParams {
		t.Errorf("a state of another server: %v", r)
	}
	for _, c := range []string{`{}`, `{"elicitation":{"url":{}}}`} {
		caps = c
		before := changes.Load()
		if text, isErr := answerText(t, call(7, `{"what":"x"}`, "")); isErr || text != "changed, not asked" || changes.Load() != before+1 {
			t.Errorf("capabilities %s: %q (error %v)", c, text, isErr)
		}
	}
}

// TestApprovalLegacy guards the question for a client of an earlier
// revision over stdio: one that declared elicitation at initialize is sent
// an elicitation/create request of the server, and the call waits for its
// response: accepted makes the change, declined or canceled changes nothing
// and says so, an error response refuses the change; one that declared
// nothing is not asked; and the end of the client's stream releases a call
// still waiting, changing nothing.
func TestApprovalLegacy(t *testing.T) {
	var changes atomic.Int32
	s := start(t, &Server{Tools: []Tool{approveTool(&changes)}})
	s.send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{"elicitation":{}},"clientInfo":{"name":"c","version":"1"}}}`)
	s.recv()
	for i, c := range []struct {
		name, response, want string
		changed              bool
	}{
		{"accepted", `"result":{"action":"accept","content":{"approve":true}}`, "changed, accepted", true},
		{"declined", `"result":{"action":"decline"}`, "declined", false},
		{"canceled", `"result":{"action":"cancel"}`, "canceled", false},
		{"an error", `"error":{"code":-32601,"message":"no"}`, "refused the question", false},
	} {
		before := changes.Load()
		s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"send","arguments":{}}}`, 10+i))
		q := s.recv()
		params, _ := q["params"].(map[string]any)
		if q["method"] != "elicitation/create" || q["id"] == nil || params["message"] != "send 3 series to research" {
			t.Fatalf("%s: the server's request: %v", c.name, q)
		}
		if _, hasMode := params["mode"]; hasMode {
			t.Errorf("%s: the earlier revisions' request names a mode: %v", c.name, params)
		}
		id, _ := json.Marshal(q["id"])
		s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,%s}`, id, c.response))
		text, isErr := answerText(t, s.recv())
		if !strings.Contains(text, c.want) || isErr == c.changed || (changes.Load() > before) != c.changed {
			t.Errorf("%s: %q (error %v)", c.name, text, isErr)
		}
	}

	plain := start(t, &Server{Tools: []Tool{approveTool(&changes)}})
	plain.send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`)
	plain.recv()
	plain.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"send","arguments":{}}}`)
	if text, isErr := answerText(t, plain.recv()); isErr || text != "changed, not asked" {
		t.Errorf("a client without elicitation: %q (error %v)", text, isErr)
	}

	gone := start(t, &Server{Tools: []Tool{approveTool(&changes)}})
	gone.send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{"elicitation":{"form":{}}},"clientInfo":{"name":"c","version":"1"}}}`)
	gone.recv()
	gone.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"send","arguments":{}}}`)
	if q := gone.recv(); q["method"] != "elicitation/create" {
		t.Fatalf("no question: %v", q)
	}
	before := changes.Load()
	_ = gone.in.Close()
	text, isErr := answerText(t, gone.recv())
	if !isErr || !strings.Contains(text, "closed its stream") || changes.Load() != before {
		t.Errorf("the stream ended while asking: %q (error %v)", text, isErr)
	}
}

// TestApprovalOverHTTP guards the question over the HTTP transport, where
// each request stands alone: a 2026-07-28 call is asked and its retry with
// the state and the acceptance makes the change; a call of an earlier
// revision, which has no stream for a request of the server, is not asked
// even when it declares elicitation.
func TestApprovalOverHTTP(t *testing.T) {
	var changes atomic.Int32
	s := &Server{Tools: []Tool{approveTool(&changes)}}
	body := func(extra string) []byte {
		return []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send","arguments":{},` + modernWith(`{"elicitation":{"form":{}}}`) + extra + `}}`)
	}
	req := func(extra string) HTTPRequest {
		return HTTPRequest{Body: body(extra), ProtocolVersion: ModernVersion, Method: "tools/call", Name: "send"}
	}
	_, m := post(t, s, req(""))
	res := m["result"].(map[string]any)
	if res["resultType"] != "input_required" || changes.Load() != 0 {
		t.Fatalf("the first call: %v", m)
	}
	state, _ := json.Marshal(res["requestState"])
	_, m = post(t, s, req(`,"requestState":`+string(state)+`,"inputResponses":{"approve":{"action":"accept","content":{"approve":true}}}`))
	if text, isErr := answerText(t, m); isErr || text != "changed, accepted" || changes.Load() != 1 {
		t.Errorf("the retry: %q (error %v)", text, isErr)
	}
	_, m = post(t, s, HTTPRequest{Body: []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"send","arguments":{}}}`), ProtocolVersion: "2025-06-18", Method: "tools/call"})
	if text, isErr := answerText(t, m); isErr || text != "changed, not asked" {
		t.Errorf("an earlier revision over HTTP: %q (error %v)", text, isErr)
	}
}

// TestApproverOutsideAServer guards a tool run outside a server: it is
// never asked, and WithApprover gives it the approver a test chooses.
func TestApproverOutsideAServer(t *testing.T) {
	if a, err := ApproverFrom(context.Background()).Approve(context.Background(), "m"); a != NotAsked || err != nil {
		t.Errorf("no approver: %v, %v", a, err)
	}
	ctx := WithApprover(context.Background(), fixedApprover(Declined))
	if a, _ := ApproverFrom(ctx).Approve(ctx, "m"); a != Declined {
		t.Errorf("the approver given: %v", a)
	}
	if !errors.Is(fmt.Errorf("x: %w", ErrNotApproved), ErrNotApproved) {
		t.Error("ErrNotApproved does not unwrap")
	}
}

// fixedApprover answers one answer.
type fixedApprover Approval

// Approve answers the answer.
func (f fixedApprover) Approve(context.Context, string) (Approval, error) { return Approval(f), nil }
