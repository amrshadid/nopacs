// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
)

// A server of the earlier revisions may send the client a request of its
// own over the stream (MCP 2025-06-18, "Elicitation": elicitation/create),
// which the client answers with a response bearing the request's id. Only
// the stdio transport has such a stream; 2026-07-28 replaced these
// requests with InputRequiredResult, so a modern client is never sent one.

// reply is the client's response to a request of the server.
type reply struct {
	result json.RawMessage
	err    json.RawMessage
}

// requestLine is one JSON-RPC 2.0 request the server sends.
type requestLine struct {
	JSONRPC string `json:"jsonrpc"`
	ID      string `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

// request writes one line, as send writes a response.
func (w *writer) request(id, method string, params any) error {
	b, err := json.Marshal(requestLine{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
		return err
	}
	b = append(b, '\n')
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return w.err
	}
	_, w.err = w.w.Write(b)
	return w.err
}

// request sends the client a request of the server and returns its result:
// the response that bears its id, or an error when the response is an
// error, the call's context ends, or the client's stream ends first.
func (s *Server) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	s.mu.Lock()
	if s.out == nil || s.ended == nil {
		s.mu.Unlock()
		return nil, errors.New("FAILED_PRECONDITION: this transport carries no request of the server's")
	}
	s.requests++
	id := "nopacs-" + strconv.FormatInt(s.requests, 10)
	key, _ := idKey(json.RawMessage(strconv.Quote(id)))
	ch := make(chan reply, 1)
	if s.waiting == nil {
		s.waiting = map[string]chan reply{}
	}
	s.waiting[key] = ch
	ended := s.ended
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.waiting, key)
		s.mu.Unlock()
	}()
	if err := s.out.request(id, method, params); err != nil {
		return nil, errors.New("FAILED_PRECONDITION: the client could not be asked: its stream failed; nothing was changed")
	}
	select {
	case r := <-ch:
		if len(r.err) > 0 {
			return nil, errors.New("FAILED_PRECONDITION: the client refused the question to the person (" + clip(string(compact(r.err))) + "); nothing was changed")
		}
		return r.result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-ended:
		return nil, errors.New("FAILED_PRECONDITION: the client closed its stream before the person answered; nothing was changed")
	}
}

// deliver hands a response of the client to the request of the server that
// waits for it; one nothing waits for is dropped, as JSON-RPC 2.0 allows a
// server to do with a response it did not ask for.
func (s *Server) deliver(m message) {
	key, ok := idKey(m.ID)
	if !ok {
		return
	}
	s.mu.Lock()
	ch, ok := s.waiting[key]
	delete(s.waiting, key)
	s.mu.Unlock()
	if ok {
		ch <- reply{result: m.Result, err: m.Error}
	}
}
