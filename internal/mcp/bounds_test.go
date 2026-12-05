// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestEndOfInputLetsRequestsAnswer guards a client that writes its request
// and closes its end at once (a pipe, a script): the end of input stops
// reading, not the request, which still answers with its real result.
func TestEndOfInputLetsRequestsAnswer(t *testing.T) {
	slow := Tool{Name: "slow", InputSchema: json.RawMessage(`{"type":"object"}`),
		Call: func(ctx context.Context, _ Args) (string, error) {
			select {
			case <-time.After(100 * time.Millisecond):
				return "finished", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}}
	var out bytes.Buffer
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow",` + modern + `}}` + "\n")
	s := &Server{Tools: []Tool{slow}}
	if err := s.Serve(context.Background(), in, &out); err != nil {
		t.Fatal(err)
	}
	var r map[string]any
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatalf("not one answer: %q", out.String())
	}
	res := r["result"].(map[string]any)
	if res["isError"] != false || res["content"].([]any)[0].(map[string]any)["text"] != "finished" {
		t.Errorf("the answer after the end of input: %v", r)
	}
}

// TestSignalStopsRequests guards the other side of the same rule: the
// context Serve was given (a signal) does stop what is running.
func TestSignalStopsRequests(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	release := make(chan struct{})
	defer close(release)
	s := &Server{Tools: []Tool{blockTool(release)}}
	done := make(chan error, 1)
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"block",` + modern + `}}` + "\n")
	go func() { done <- s.Serve(ctx, in, &bytes.Buffer{}) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not end when its context did")
	}
}

// TestEchoIsBounded guards the text of the client's an answer or a log line
// repeats: a long method, a long repeated member name and long unknown
// argument names come back cut to maxEcho bytes, never whole.
func TestEchoIsBounded(t *testing.T) {
	long := strings.Repeat("m", 5000)
	s := start(t, &Server{Tools: []Tool{echoTool()}})
	s.send(`{"jsonrpc":"2.0","id":1,"method":"` + long + `","params":{` + modern + `}}`)
	if r := s.recv(); errCode(r) != -32601 || len(fmt.Sprint(r["error"])) > 300 {
		t.Errorf("a long method: %d bytes: %.200v", len(fmt.Sprint(r["error"])), r)
	}
	s.send(`{"jsonrpc":"2.0","id":2,"method":"ping","` + long + `":1,"` + long + `":2}`)
	if r := s.recv(); errCode(r) != -32600 || len(fmt.Sprint(r["error"])) > 300 {
		t.Errorf("a long repeated member: %.200v", r)
	}
	args := `{"text":"a"`
	for i := range 10 {
		args += fmt.Sprintf(`,"%s%d":1`, long, i)
	}
	s.send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":` + args + `},` + modern + `}}`)
	r := s.recv()
	if text := r["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string); len(text) > 600 || !strings.Contains(text, "and 7 more") {
		t.Errorf("long unknown arguments: %d bytes: %.200s", len(text), text)
	}
	if strings.Contains(s.logs.all(), strings.Repeat("m", maxEcho+1)) {
		t.Errorf("the log repeats the client's text at length")
	}
}

// TestProtocolNits guards the smaller rules of the protocol: a second
// initialize is refused once a version is fixed; ping is not part of the
// stateless revision; a cancellation names its request by the decoded id.
func TestProtocolNits(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	s := start(t, &Server{Tools: []Tool{blockTool(release), echoTool()}})
	s.send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	s.recv()
	s.send(`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)
	if r := s.recv(); errCode(r) != -32600 || !strings.Contains(fmt.Sprint(r["error"]), "2025-06-18") {
		t.Errorf("a second initialize: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":3,"method":"ping","params":{` + modern + `}}`)
	if r := s.recv(); errCode(r) != -32601 {
		t.Errorf("a modern ping: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":"7","method":"tools/call","params":{"name":"block",` + modern + `}}`)
	time.Sleep(50 * time.Millisecond)
	// The same id written another way: an escaped digit.
	s.send(`{"jsonrpc":"2.0","method":"` + methodCancel + `","params":{"requestId":"\u0037"}}`)
	s.send(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"echo","arguments":{"text":"next"},` + modern + `}}`)
	if r := s.recv(); r["id"] != float64(4) {
		t.Errorf("the canceled request was answered, or the next was not: %v", r)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(s.logs.all(), "canceled after") {
		if time.Now().After(deadline) {
			t.Fatalf("the request named by an escaped id was not canceled:\n%s", s.logs.all())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestResourceRefusals guards how a read that is refused is answered: a
// refusal is invalid params, not an internal error, and a resource longer
// than MaxResult is not sent.
func TestResourceRefusals(t *testing.T) {
	read := func(_ context.Context, uri string) (Contents, error) {
		if uri == "x://big" {
			return Contents{Text: strings.Repeat("x", 500)}, nil
		}
		return Contents{}, fmt.Errorf("%w: PERMISSION_DENIED: no grant", ErrRefused)
	}
	s := start(t, &Server{MaxResult: 100, Read: read})
	s.send(`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"x://denied",` + modern + `}}`)
	if r := s.recv(); errCode(r) != -32602 || !strings.Contains(fmt.Sprint(r["error"]), "PERMISSION_DENIED") {
		t.Errorf("a refused read: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"x://big",` + modern + `}}`)
	if r := s.recv(); errCode(r) != -32603 || !strings.Contains(fmt.Sprint(r["error"]), "more than the 100") {
		t.Errorf("a resource too long: %v", r)
	}
}
