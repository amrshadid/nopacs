// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// answerNow answers the requests that need no call to the archive.
func (s *Server) answerNow(m message, era string) (map[string]any, *rpcError) {
	if err := noCursor(m); err != nil {
		return nil, err
	}
	switch m.Method {
	case "initialize":
		return s.initialize(m)
	case "ping":
		if era == ModernVersion {
			// 2026-07-28 removed ping; a modern client is answered as for
			// any method it does not have.
			return nil, &rpcError{Code: codeMethodNotFound, Message: "ping is not part of " + ModernVersion}
		}
		return map[string]any{}, nil
	case "server/discover":
		if era != ModernVersion {
			return nil, &rpcError{Code: codeMethodNotFound, Message: "server/discover belongs to " + ModernVersion + "; this client opened with initialize"}
		}
		return cacheable(map[string]any{"supportedVersions": supported(), "capabilities": s.capabilities(), "instructions": s.Instructions}, era), nil
	case "tools/list":
		tools := make([]map[string]any, 0, len(s.Tools))
		for _, t := range s.Tools {
			def := map[string]any{
				"name": t.Name, "title": t.Title, "description": t.Description, "inputSchema": t.InputSchema,
				"annotations": annotations(t),
			}
			if len(t.OutputSchema) > 0 {
				def["outputSchema"] = t.OutputSchema
			}
			tools = append(tools, def)
		}
		return cacheable(map[string]any{"tools": tools}, era), nil
	case "prompts/list":
		return s.listPrompts(era)
	case "prompts/get":
		return s.getPrompt(m)
	case "resources/templates/list":
		ts := make([]map[string]any, 0, len(s.Templates))
		for _, t := range s.Templates {
			ts = append(ts, map[string]any{"uriTemplate": t.URITemplate, "name": t.Name, "title": t.Title, "description": t.Description, "mimeType": t.MIMEType})
		}
		return cacheable(map[string]any{"resourceTemplates": ts}, era), nil
	}
	return nil, &rpcError{Code: codeMethodNotFound, Message: "method not served: " + clip(m.Method)}
}

// initialize answers the handshake of the earlier revisions: the version
// the client asked for when it is served, else the newest earlier one, which
// the client may refuse by closing the stream (MCP 2025-11-25, "Version
// Negotiation"). The version is then fixed for this process: a second
// initialize is refused, so no request already answered under one version
// is followed by others under another.
func (s *Server) initialize(m message) (map[string]any, *rpcError) {
	version := negotiate(m)
	s.mu.Lock()
	fixed := s.legacy
	if fixed == "" {
		s.legacy = version
		// What the client can be asked is fixed with the version: a form,
		// when it declared elicitation (MCP 2025-06-18, "Elicitation",
		// Capabilities).
		s.legacyElicit = capabilityOf(m.Params["capabilities"])
	}
	s.mu.Unlock()
	if fixed != "" {
		return nil, &rpcError{Code: codeInvalidRequest, Message: "already initialized with " + fixed + "; start the program again to change the version"}
	}
	return s.initialized(version), nil
}

// negotiate picks the version an initialize is answered: the one the
// client asked for when it is served, else the newest earlier one.
func negotiate(m message) string {
	var asked string
	if raw, ok := m.Params["protocolVersion"]; ok {
		_ = json.Unmarshal(raw, &asked)
	}
	if slices.Contains(LegacyVersions, asked) {
		return asked
	}
	return LegacyVersions[0]
}

// initialized is the result of an initialize answered with version.
func (s *Server) initialized(version string) map[string]any {
	return map[string]any{"protocolVersion": version, "capabilities": s.capabilities(), "serverInfo": s.info(), "instructions": s.Instructions}
}

// annotations are a tool's hints (MCP 2025-03-26, ToolAnnotations). A tool
// that only reads says so, which lets a host skip asking a person before
// each call; a changing tool says whether it may replace or remove and
// whether repeating a call is harmless. No tool reaches past the archive it
// was started for, so none is open-world.
func annotations(t Tool) map[string]any {
	if !t.Changes {
		return map[string]any{"title": t.Title, "readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false}
	}
	return map[string]any{"title": t.Title, "readOnlyHint": false, "destructiveHint": t.Destructive, "idempotentHint": t.Idempotent, "openWorldHint": false}
}

// cacheable adds the freshness a modern client may cache a list or a
// resource for; private, since what is listed depends on the key the server
// was started with (MCP 2026-07-28, CacheableResult).
func cacheable(res map[string]any, era string) map[string]any {
	if era == ModernVersion {
		res["ttlMs"] = cacheTTL
		res["cacheScope"] = "private"
	}
	return res
}

// noCursor refuses a page cursor: every list is answered whole, so a cursor
// can only be one this server never gave.
func noCursor(m message) *rpcError {
	if c, ok := m.Params["cursor"]; ok && string(compact(c)) != "null" {
		return &rpcError{Code: codeInvalidParams, Message: "unknown cursor: every list is answered on one page"}
	}
	return nil
}

// answerLater answers the requests that may call the archive. It returns the
// tool's name for the log when the request is a tool call.
func (s *Server) answerLater(ctx context.Context, m message, era string) (map[string]any, *rpcError, string) {
	switch m.Method {
	case "tools/call":
		res, err, tool := s.callTool(ctx, m, era)
		return res, err, tool
	case "resources/list":
		if err := noCursor(m); err != nil {
			return nil, err, ""
		}
		var list []Resource
		if s.Resources != nil {
			var err error
			if list, err = s.Resources(ctx); err != nil {
				return nil, &rpcError{Code: codeInternal, Message: err.Error()}, ""
			}
		}
		out := make([]map[string]any, 0, len(list))
		for _, r := range list {
			out = append(out, map[string]any{"uri": r.URI, "name": r.Name, "title": r.Title, "description": r.Description, "mimeType": r.MIMEType})
		}
		return cacheable(map[string]any{"resources": out}, era), nil, ""
	case "resources/read":
		var uri string
		if raw, ok := m.Params["uri"]; !ok || json.Unmarshal(raw, &uri) != nil || uri == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: `"uri" must be a non-empty string`}, ""
		}
		if s.Read == nil {
			return nil, notFound(uri), ""
		}
		c, err := s.Read(ctx, uri)
		switch {
		case errors.Is(err, ErrUnknownResource):
			return nil, notFound(uri), ""
		case errors.Is(err, ErrRefused):
			return nil, &rpcError{Code: codeInvalidParams, Message: err.Error()}, ""
		case err != nil:
			return nil, &rpcError{Code: codeInternal, Message: err.Error()}, ""
		case len(c.Text) > s.MaxResult:
			return nil, &rpcError{Code: codeInternal, Message: fmt.Sprintf("the resource is %d bytes, more than the %d this server sends at once", len(c.Text), s.MaxResult)}, ""
		}
		return cacheable(map[string]any{"contents": []map[string]any{{"uri": uri, "mimeType": c.MIMEType, "text": c.Text}}}, era), nil, ""
	}
	return nil, &rpcError{Code: codeMethodNotFound, Message: "method not served: " + m.Method}, ""
}

// notFound is the resource-not-found error: -32002 by the earlier revisions,
// changed to -32602 by reply for a modern request (MCP 2026-07-28,
// "Resources", Error Handling).
func notFound(uri string) *rpcError {
	return &rpcError{Code: codeLegacyNotFound, Message: "Resource not found", Data: map[string]string{"uri": uri}}
}

// callTool runs one tool. An unknown tool or a call that is not shaped as
// one is a protocol error; arguments the tool refuses, and every failure of
// the tool itself, are a tool error the assistant reads and can act on (MCP
// 2026-07-28, "Tools", Error Handling). A tool that asks the person to
// approve its change (ApproverFrom) of a 2026-07-28 client is answered the
// question as an InputRequiredResult.
func (s *Server) callTool(ctx context.Context, m message, era string) (map[string]any, *rpcError, string) {
	var name string
	if raw, ok := m.Params["name"]; !ok || json.Unmarshal(raw, &name) != nil || name == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: `"name" must be the name of a tool`}, ""
	}
	t, ok := s.tools[name]
	if !ok {
		return nil, &rpcError{Code: codeInvalidParams, Message: "Unknown tool: " + quoteName(name)}, ""
	}
	args, err := parseArgs(m.Params["arguments"], t.shape)
	if err != nil {
		return toolText(err.Error(), true), nil, name
	}
	ap, rerr := s.approverFor(m, era, name, args)
	if rerr != nil {
		return nil, rerr, name
	}
	parts, err := s.safeAnswer(context.WithValue(ctx, approverKey{}, ap), t, args)
	var ask *inputRequired
	if errors.As(err, &ask) && era == ModernVersion {
		res, rerr := s.inputRequiredResult(name, args, ask)
		return res, rerr, name
	}
	if err != nil {
		if ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return toolText(fmt.Sprintf("the call took longer than %s and was stopped; ask for less (a smaller limit or a narrower condition)", cmp.Or(t.Timeout, s.Timeout)), true), nil, name
		}
		return toolText(err.Error(), true), nil, name
	}
	return s.contentResult(t, parts), nil, name
}

// safeCall runs a tool's function, turning a panic into an error: a fault
// of one tool must not end the process, and with it every other request
// and the host's session. The panic's value is not answered or logged, as
// it may hold what the tool read.
func (s *Server) safeCall(ctx context.Context, t *toolEntry, args Args) (text string, err error) {
	defer func() {
		if r := recover(); r != nil {
			s.log("tools/call %s: the tool failed", t.Name)
			text, err = "", errors.New("INTERNAL: the tool failed before it answered; read what it was to change before calling it again")
		}
	}()
	return t.Call(ctx, args)
}

// quoteName quotes a name the client sent for an error, cut to a length an
// error needs.
func quoteName(name string) string {
	return fmt.Sprintf("%q", clip(name))
}

// toolText is a tool's answer of one text block.
func toolText(text string, isError bool) map[string]any {
	if isError {
		// A refusal may name a label or a value the archive holds.
		text = cleanLines(text, DefaultMaxValue*4)
	}
	return map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isError}
}
