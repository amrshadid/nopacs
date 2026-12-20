// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"unicode/utf8"
)

// The error codes this server answers. The first five are JSON-RPC 2.0's
// (section 5.1); MCP 2026-07-28 reserves -32020 to -32099 for its own codes
// and defines -32022; -32002 is the resource-not-found code of the revisions
// before it, which an earlier client still expects.
const (
	codeParse              = -32700
	codeInvalidRequest     = -32600
	codeMethodNotFound     = -32601
	codeInvalidParams      = -32602
	codeInternal           = -32603
	codeUnsupportedVersion = -32022
	codeLegacyNotFound     = -32002
)

// rpcError is the error member of a JSON-RPC response.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// response is one JSON-RPC 2.0 response. ID is the request's id, or null
// when the request could not be read far enough to know it (JSON-RPC 2.0
// section 5).
type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// message is one line read: a request when Method and ID are set, a
// notification when Method is set without an ID, and a response of the
// client when Method is empty: the answer to a request of the server, which
// only a client of the earlier revisions over stdio is sent (request.go;
// MCP 2026-07-28 stdio: the server must not write requests).
type message struct {
	ID     json.RawMessage
	Method string
	Params map[string]json.RawMessage
	// Result and Error are a response's members, as sent.
	Result, Error json.RawMessage
}

// nullID is the id of a response to a request whose id is unknown.
var nullID = json.RawMessage("null")

// parseMessage reads one line as a JSON-RPC 2.0 request or notification. Its
// error is the rpcError to answer, with the id when the id could be read.
func parseMessage(line []byte) (message, json.RawMessage, *rpcError) {
	fields, err := objectFields(line)
	if err != nil {
		switch {
		case errors.Is(err, errNotObject) && json.Valid(line):
			// An array is a JSON-RPC batch, which MCP dropped in 2025-06-18;
			// anything else is not a request at all.
			return message{}, nullID, &rpcError{Code: codeInvalidRequest, Message: "a message is one JSON object; a batch is not served"}
		case errors.Is(err, errDuplicate):
			// Valid JSON, but not one request a reader can be sure of.
			return message{}, nullID, &rpcError{Code: codeInvalidRequest, Message: clip(err.Error())}
		}
		return message{}, nullID, &rpcError{Code: codeParse, Message: "not JSON: " + clip(err.Error())}
	}
	var m message
	id, hasID := fields["id"]
	if hasID {
		id = compact(id)
		if !validID(id) {
			return message{}, nullID, &rpcError{Code: codeInvalidRequest, Message: "the id must be a string or an integer"}
		}
		m.ID = id
	}
	answerID := nullID
	if hasID {
		answerID = m.ID
	}
	if v, ok := fields["jsonrpc"]; !ok || string(compact(v)) != `"2.0"` {
		return message{}, answerID, &rpcError{Code: codeInvalidRequest, Message: `"jsonrpc" must be "2.0"`}
	}
	raw, ok := fields["method"]
	if !ok {
		// A response of the client: handed to the request of the server
		// that waits for it, if one does.
		if res, isResult := fields["result"]; isResult {
			return message{ID: m.ID, Result: res}, nil, nil
		}
		if e, isErr := fields["error"]; isErr {
			return message{ID: m.ID, Error: e}, nil, nil
		}
		return message{}, answerID, &rpcError{Code: codeInvalidRequest, Message: `"method" is missing`}
	}
	if err := json.Unmarshal(raw, &m.Method); err != nil || m.Method == "" {
		return message{}, answerID, &rpcError{Code: codeInvalidRequest, Message: `"method" must be a non-empty string`}
	}
	if p, ok := fields["params"]; ok && string(compact(p)) != "null" {
		params, err := objectFields(p)
		if err != nil {
			code := codeInvalidParams
			if errors.Is(err, errDuplicate) {
				code = codeInvalidRequest
			}
			return message{}, answerID, &rpcError{Code: code, Message: `"params" must be an object: ` + clip(err.Error())}
		}
		m.Params = params
	}
	return m, nil, nil
}

// validID says whether a compact JSON value is an id MCP allows: a string or
// an integer, never null (MCP 2026-07-28, "Requests").
func validID(id json.RawMessage) bool {
	if len(id) == 0 {
		return false
	}
	if id[0] == '"' {
		var s string
		return json.Unmarshal(id, &s) == nil
	}
	var n json.Number
	if json.Unmarshal(id, &n) != nil {
		return false
	}
	_, err := n.Int64()
	return err == nil
}

// errNotObject says a JSON value is valid but not an object.
var errNotObject = errors.New("not a JSON object")

// errDuplicate says a member name appears twice in one object.
var errDuplicate = errors.New("a member appears twice")

// maxEcho bounds any text of the client's that an answer or a log line
// repeats (a method, a member name, a decoder's message), so a client cannot
// make the server write back, or log, what it sent at length.
const maxEcho = 64

// clip cuts text of the client's to maxEcho bytes, on a rune boundary.
func clip(s string) string {
	if len(s) <= maxEcho {
		return s
	}
	cut := maxEcho
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

// idKey is the identity of a request id for matching a cancellation: the
// decoded value, so "1" and "1" are one string id, and a string id is
// never the number of the same digits.
func idKey(raw json.RawMessage) (string, bool) {
	raw = compact(raw)
	if len(raw) > 0 && raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return "", false
		}
		return "s:" + s, true
	}
	var n json.Number
	if json.Unmarshal(raw, &n) != nil {
		return "", false
	}
	i, err := n.Int64()
	if err != nil {
		return "", false
	}
	return "n:" + strconv.FormatInt(i, 10), true
}

// objectFields reads a JSON object into its members by exact name, refusing
// a name that repeats and anything after the object. encoding/json alone
// would match a struct's fields without regard to case and keep the last of
// a repeated name, so two readers of the same bytes (the host that showed a
// person the call, and this server) could act on different values.
func objectFields(raw []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errNotObject
	}
	out := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name, ok := tok.(string)
		if !ok {
			return nil, errors.New("a member name is not a string")
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("%w: %s", errDuplicate, quoteName(name))
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		out[name] = v
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one JSON value")
	}
	return out, nil
}

// compact returns raw without insignificant white space, so two spellings of
// the same id are one key.
func compact(raw json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return raw
	}
	return b.Bytes()
}

// lineReader reads newline-delimited messages, each bounded.
type lineReader struct {
	r   *bufio.Reader
	max int
}

// next returns the next line without its end. A line longer than max is
// read to its end and dropped, and next reports tooLong, so one oversized
// message neither fills memory nor ends the stream. err is io.EOF when the
// stream ended; a last line without a newline is still returned first.
func (l *lineReader) next() (line []byte, tooLong bool, err error) {
	var buf []byte
	for {
		chunk, rerr := l.r.ReadSlice('\n')
		if !tooLong {
			if len(buf)+len(chunk) > l.max+2 { // room for "\r\n"
				tooLong, buf = true, nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		if errors.Is(rerr, bufio.ErrBufferFull) {
			continue
		}
		if rerr != nil && len(buf) == 0 && !tooLong {
			return nil, false, rerr
		}
		return bytes.TrimRight(buf, "\r\n"), tooLong, nil
	}
}

// encode writes one response as JSON, on one line.
func encode(r response) []byte {
	r.JSONRPC = "2.0"
	b, err := json.Marshal(r)
	if err != nil {
		b, _ = json.Marshal(response{JSONRPC: "2.0", ID: r.ID, Error: &rpcError{Code: codeInternal, Message: "the answer could not be written as JSON"}})
	}
	return b
}

// writer sends whole messages, one per line, from any goroutine.
type writer struct {
	mu  sync.Mutex
	w   io.Writer
	err error
}

// send writes one response. json.Marshal never writes a raw newline (one in
// a string is escaped), so a message is always one line, as the stdio
// transport requires. After a failed write nothing more is written: the
// client is gone.
func (w *writer) send(r response) {
	b := append(encode(r), '\n')
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return
	}
	_, w.err = w.w.Write(b)
}

// notification is one JSON-RPC 2.0 notification: a method and its params,
// with no id, as nothing answers it.
type notification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

// notice writes one notification, on one line as send writes a response;
// one that cannot be written as JSON is dropped, as nothing awaits it.
func (w *writer) notice(method string, params any) {
	b, err := json.Marshal(notification{JSONRPC: "2.0", Method: method, Params: params})
	if err != nil {
		return
	}
	b = append(b, '\n')
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return
	}
	_, w.err = w.w.Write(b)
}
