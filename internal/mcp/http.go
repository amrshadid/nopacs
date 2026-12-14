// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// The HTTP status codes a message of the Streamable HTTP transport is
// answered with. They are written here rather than taken from net/http,
// which this package does not import: it reads and answers messages, and the
// program that serves it owns the connection (MCP 2026-07-28, "Streamable
// HTTP").
const (
	StatusOK         = 200
	StatusAccepted   = 202
	StatusBadRequest = 400
	StatusNotFound   = 404
	statusInternal   = 500
)

// codeHeaderMismatch is the error of a request whose HTTP headers do not
// match its body, or that lacks one it must carry (MCP 2026-07-28,
// "Streamable HTTP", Server Validation).
const codeHeaderMismatch = -32020

// assumedVersion is the version of a request of the earlier era that names
// none in its headers: the one before the header existed, as the transport
// allows a server to assume (MCP 2025-11-25, "Streamable HTTP", Protocol
// Version Header).
const assumedVersion = "2025-03-26"

// HTTPRequest is one POST to the MCP endpoint, as the program serving the
// transport hands it over: the body, already bounded, and the headers that
// mirror the body's metadata. A header the request did not carry is empty.
type HTTPRequest struct {
	// Body is the request body: one JSON-RPC message.
	Body []byte
	// ProtocolVersion is the MCP-Protocol-Version header.
	ProtocolVersion string
	// Method is the Mcp-Method header.
	Method string
	// Name is the Mcp-Name header, possibly in the Base64 form the
	// transport defines for a value that is not plain ASCII.
	Name string
}

// HTTPAnswer is what a POST is answered: a status and, unless the status is
// StatusAccepted, a JSON body.
type HTTPAnswer struct {
	// Status is the HTTP status code.
	Status int
	// Body is one JSON-RPC response, or nil.
	Body []byte
}

// ServeHTTPMessage answers one POST of the Streamable HTTP transport. Each
// request stands alone: no session is kept, an initialize is answered
// without fixing a version for later requests, and a request of the earlier
// era is served by the version its MCP-Protocol-Version header names. A
// request of the modern era must carry headers that match its body, so a
// proxy that routes on the headers and this server, which acts on the body,
// cannot be shown two different requests (MCP 2026-07-28, "Streamable
// HTTP", Server Validation). A notification and a response are accepted and
// not answered; a cancellation has nothing to name, since the client ends a
// request by closing its connection, which ends ctx. A tool runs within
// Server.Timeout, or its own Tool.Timeout; the caller bounds how many run at
// once. Progress is not sent here: the answer is one JSON body, with no
// stream to carry a notice before it.
func (s *Server) ServeHTTPMessage(ctx context.Context, r HTTPRequest) HTTPAnswer {
	if err := s.ready(); err != nil {
		return answer(statusInternal, response{ID: nullID, Error: &rpcError{Code: codeInternal, Message: "the server's tools could not be read"}})
	}
	m, errID, perr := parseMessage(r.Body)
	if perr != nil {
		s.log("refused a message: %s", perr.Message)
		return answer(StatusBadRequest, response{ID: errID, Error: perr})
	}
	if m.Method == "" || m.ID == nil {
		return HTTPAnswer{Status: StatusAccepted}
	}
	era, rerr := s.httpEra(m, r)
	if rerr != nil {
		s.log("%s: refused: %s", clip(m.Method), rerr.Message)
		return answer(StatusBadRequest, response{ID: m.ID, Error: rerr})
	}
	start := time.Now()
	var (
		res  map[string]any
		tool string
	)
	switch m.Method {
	case "initialize":
		res = s.initialized(negotiate(m))
	case "ping", "server/discover", "tools/list", "resources/templates/list", "prompts/list", "prompts/get":
		res, rerr = s.answerNow(m, era)
		tool = s.knownPrompt(m)
	case "tools/call", "resources/read", "resources/list":
		rctx, cancel := context.WithTimeout(ctx, s.timeoutOf(m))
		res, rerr, tool = s.answerLater(rctx, m, era)
		cancel()
	default:
		rerr = &rpcError{Code: codeMethodNotFound, Message: "method not served: " + clip(m.Method)}
	}
	resp := s.finish(m, era, res, rerr, start, tool)
	status := StatusOK
	if resp.Error != nil && resp.Error.Code == codeMethodNotFound && era == ModernVersion {
		// A modern server answers a method it does not have with 404 and
		// -32601, which tells it from an endpoint that is not there.
		status = StatusNotFound
	}
	return answer(status, resp)
}

// httpEra decides which rules serve a request over HTTP, from its body and
// its headers, and refuses one whose headers and body disagree.
func (s *Server) httpEra(m message, r HTTPRequest) (string, *rpcError) {
	asked, isModern, rerr := modernEra(m)
	if isModern {
		if r.ProtocolVersion != asked {
			return "", mismatch("the MCP-Protocol-Version header does not match the body's " + metaVersion)
		}
		if rerr != nil {
			return "", rerr
		}
		if r.Method != m.Method {
			return "", mismatch("the Mcp-Method header is missing or does not match the body's method")
		}
		if m.Method == "tools/call" || m.Method == "resources/read" || m.Method == "prompts/get" {
			if err := checkName(m, r.Name); err != nil {
				return "", err
			}
		}
		return ModernVersion, nil
	}
	if rerr != nil {
		return "", rerr
	}
	if r.Method != "" && r.Method != m.Method {
		return "", mismatch("the Mcp-Method header does not match the body's method")
	}
	if m.Method == "initialize" {
		return "", nil
	}
	v := r.ProtocolVersion
	switch v {
	case "":
		v = assumedVersion
	case ModernVersion:
		return "", mismatch("the MCP-Protocol-Version header names " + ModernVersion + ", and the body's _meta names no version")
	}
	if !slices.Contains(LegacyVersions, v) {
		return "", &rpcError{Code: codeUnsupportedVersion, Message: "Unsupported protocol version",
			Data: map[string]any{"supported": supported(), "requested": clip(v)}}
	}
	return v, nil
}

// checkName compares the Mcp-Name header, decoded, with the name or URI the
// body names.
func checkName(m message, header string) *rpcError {
	field := "name"
	if m.Method == "resources/read" {
		field = "uri"
	}
	var body string
	if raw, ok := m.Params[field]; ok {
		body = unquote(raw)
	}
	got, ok := decodeHeaderValue(header)
	if header == "" || !ok || got != body {
		return mismatch("the Mcp-Name header is missing or does not match the body's " + field)
	}
	return nil
}

// decodeHeaderValue reads a header value that may be in the Base64 form,
// "=?base64?...?=", the transport defines for a value that is not plain
// ASCII (MCP 2026-07-28, "Streamable HTTP", Value Encoding). A plain value
// must hold only visible ASCII and spaces (RFC 9110 5.5).
func decodeHeaderValue(v string) (string, bool) {
	if inner, ok := strings.CutPrefix(v, "=?base64?"); ok {
		inner, ok = strings.CutSuffix(inner, "?=")
		if !ok {
			return "", false
		}
		b, err := base64.StdEncoding.DecodeString(inner)
		if err != nil {
			return "", false
		}
		return string(b), true
	}
	for i := range len(v) {
		if c := v[i]; (c < 0x20 || c > 0x7e) && c != '\t' {
			return "", false
		}
	}
	return v, true
}

// unquote reads a JSON string, or answers "" for any other value.
func unquote(raw []byte) string {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

// mismatch is the error of headers that do not match the body.
func mismatch(msg string) *rpcError {
	return &rpcError{Code: codeHeaderMismatch, Message: "Header mismatch: " + msg}
}

// answer is an HTTPAnswer holding one response.
func answer(status int, r response) HTTPAnswer {
	return HTTPAnswer{Status: status, Body: encode(r)}
}
