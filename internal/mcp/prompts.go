// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"fmt"
)

// Prompt is a canned message the host offers a person to start a
// conversation (MCP 2025-06-18 and 2026-07-28, "Prompts"). Its text is fixed
// when the server is built: a prompt takes no argument and reads nothing from
// the archive, so no value of the archive, and nothing a client sends, can
// reach it.
type Prompt struct {
	// Name is the prompt's unique name: letters, digits, _ - and . only.
	Name string
	// Title is a short name for a person.
	Title string
	// Description says what the prompt is for.
	Description string
	// Text is the one user message prompts/get answers.
	Text string
}

// checkPrompts refuses a prompt list that cannot be served: an empty or
// repeated name, or no text.
func (s *Server) checkPrompts() error {
	seen := map[string]bool{}
	for _, p := range s.Prompts {
		if p.Name == "" || p.Text == "" {
			return fmt.Errorf("a prompt needs a name and a text")
		}
		if seen[p.Name] {
			return fmt.Errorf("prompt %s is listed twice", p.Name)
		}
		seen[p.Name] = true
	}
	return nil
}

// listPrompts answers prompts/list: every prompt, whole, none with arguments.
func (s *Server) listPrompts(era string) (map[string]any, *rpcError) {
	if len(s.Prompts) == 0 {
		return nil, &rpcError{Code: codeMethodNotFound, Message: "method not served: prompts/list"}
	}
	out := make([]map[string]any, 0, len(s.Prompts))
	for _, p := range s.Prompts {
		out = append(out, map[string]any{"name": p.Name, "title": p.Title, "description": p.Description, "arguments": []any{}})
	}
	return cacheable(map[string]any{"prompts": out}, era), nil
}

// getPrompt answers prompts/get. A prompt takes no argument, so any given is
// refused rather than ignored: nothing a client sends is carried into the
// text.
func (s *Server) getPrompt(m message) (map[string]any, *rpcError) {
	if len(s.Prompts) == 0 {
		return nil, &rpcError{Code: codeMethodNotFound, Message: "method not served: prompts/get"}
	}
	name := promptName(m)
	if name == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: `"name" must be the name of a prompt`}
	}
	if raw, ok := m.Params["arguments"]; ok {
		if f, err := objectFields(raw); string(compact(raw)) != "null" && (err != nil || len(f) > 0) {
			return nil, &rpcError{Code: codeInvalidParams, Message: "prompts take no arguments"}
		}
	}
	for _, p := range s.Prompts {
		if p.Name == name {
			return map[string]any{
				"description": p.Description,
				"messages":    []map[string]any{{"role": "user", "content": map[string]any{"type": "text", "text": p.Text}}},
			}, nil
		}
	}
	return nil, &rpcError{Code: codeInvalidParams, Message: "Unknown prompt: " + quoteName(name)}
}

// promptName is the name a prompts/get request asks for, cut to the length a
// log line or an error needs; empty for any other method or a name that is
// not a string.
func promptName(m message) string {
	if m.Method != "prompts/get" {
		return ""
	}
	raw, ok := m.Params["name"]
	if !ok {
		return ""
	}
	return clip(unquote(raw))
}

// knownPrompt is the name of the prompt a prompts/get request asks for when
// the server has it, for the log line; a name the client made up is never
// logged.
func (s *Server) knownPrompt(m message) string {
	name := promptName(m)
	for _, p := range s.Prompts {
		if p.Name == name && name != "" {
			return name
		}
	}
	return ""
}
