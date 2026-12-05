// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// jpegBytes is the start of a JPEG file (SOI and an APP0 marker) and n more
// bytes: what checkImage reads of a picture.
func jpegBytes(n int) []byte {
	return append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte{7}, n)...)
}

// pictureTool answers a text part and n pictures of size bytes each, of
// the media type mime.
func pictureTool(mime string, data []byte, n int) Tool {
	return Tool{
		Name: "picture", InputSchema: json.RawMessage(`{"type":"object"}`),
		Answer: func(context.Context, Args) ([]Content, error) {
			parts := []Content{TextPart("a series")}
			for range n {
				parts = append(parts, ImagePart(mime, data))
			}
			return parts, nil
		},
	}
}

// contentOf returns the content parts of a tool call's result.
func contentOf(t *testing.T, r map[string]any) ([]any, bool) {
	t.Helper()
	res, ok := r["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", r)
	}
	return res["content"].([]any), res["isError"].(bool)
}

// TestImagePartsInBothEras guards image content in a tool result: in the
// stateless revision and after an initialize of an earlier one, a text part
// and then each picture as {"type":"image","mimeType","data"}, the data the
// tool's bytes in standard base64 (MCP 2025-06-18, 2026-07-28 "Tool
// Result", ImageContent).
func TestImagePartsInBothEras(t *testing.T) {
	data := jpegBytes(100)
	for _, era := range []string{"modern", "legacy"} {
		s := start(t, &Server{Tools: []Tool{pictureTool(MediaJPEG, data, 2)}})
		meta := "," + modern
		if era == "legacy" {
			s.send(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
			s.recv()
			meta = ""
		}
		s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"picture"` + meta + `}}`)
		parts, isErr := contentOf(t, s.recv())
		if isErr || len(parts) != 3 {
			t.Fatalf("%s: error %v, %d parts", era, isErr, len(parts))
		}
		if p := parts[0].(map[string]any); p["type"] != "text" || p["text"] != "a series" {
			t.Errorf("%s: the text part: %v", era, p)
		}
		for _, raw := range parts[1:] {
			p := raw.(map[string]any)
			got, err := base64.StdEncoding.DecodeString(fmt.Sprint(p["data"]))
			if p["type"] != "image" || p["mimeType"] != MediaJPEG || err != nil || !bytes.Equal(got, data) {
				t.Errorf("%s: an image part: type %v, mime %v, %d bytes, %v", era, p["type"], p["mimeType"], len(got), err)
			}
		}
	}
}

// TestImageAnswerBoundedWhole guards the bound of an answer's pictures:
// past MaxImageResult (counted as sent, base64) the whole answer is one
// tool error that says how to ask for less, no picture in it; at the bound
// it is sent.
func TestImageAnswerBoundedWhole(t *testing.T) {
	data := jpegBytes(296) // 300 bytes, 400 as base64
	s := start(t, &Server{MaxImageResult: 800, Tools: []Tool{pictureTool(MediaJPEG, data, 3)}})
	s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"picture",` + modern + `}}`)
	parts, isErr := contentOf(t, s.recv())
	text := fmt.Sprint(parts[0].(map[string]any)["text"])
	if !isErr || len(parts) != 1 || !strings.Contains(text, "1200 bytes") || !strings.Contains(text, "fewer images") {
		t.Errorf("past the bound: error %v, %d parts, %q", isErr, len(parts), text)
	}
	s2 := start(t, &Server{MaxImageResult: 800, Tools: []Tool{pictureTool(MediaJPEG, data, 2)}})
	s2.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"picture",` + modern + `}}`)
	if parts, isErr := contentOf(t, s2.recv()); isErr || len(parts) != 3 {
		t.Errorf("at the bound: error %v, %d parts", isErr, len(parts))
	}
}

// TestImageAnswerTextBounded guards the text of an answer with pictures:
// past MaxResult the whole answer is refused, as a text answer is.
func TestImageAnswerTextBounded(t *testing.T) {
	long := Tool{Name: "long", InputSchema: json.RawMessage(`{"type":"object"}`),
		Answer: func(context.Context, Args) ([]Content, error) {
			return []Content{TextPart(strings.Repeat("x", 60)), TextPart(strings.Repeat("y", 60)), ImagePart(MediaJPEG, jpegBytes(1))}, nil
		}}
	s := start(t, &Server{MaxResult: 100, Tools: []Tool{long}})
	s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"long",` + modern + `}}`)
	parts, isErr := contentOf(t, s.recv())
	if !isErr || len(parts) != 1 || !strings.Contains(fmt.Sprint(parts[0]), "120 bytes") {
		t.Errorf("text past the bound: error %v, %v", isErr, parts)
	}
}

// TestImagePartMustBeWhatItSays guards a picture whose bytes are not of its
// media type, or of a type not sent (GIF): refused as the tool's fault and
// nothing of it sent, so a host never hands a model mislabeled bytes; a
// PNG that is one is sent.
func TestImagePartMustBeWhatItSays(t *testing.T) {
	png := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}, 1, 2, 3)
	for _, c := range []struct {
		mime string
		data []byte
		ok   bool
	}{
		{MediaJPEG, png, false}, {MediaPNG, jpegBytes(3), false}, {"image/gif", []byte("GIF89a"), false}, {MediaJPEG, nil, false}, {MediaPNG, png, true},
	} {
		s := start(t, &Server{Tools: []Tool{pictureTool(c.mime, c.data, 1)}})
		s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"picture",` + modern + `}}`)
		parts, isErr := contentOf(t, s.recv())
		if isErr == c.ok || (!c.ok && !strings.Contains(fmt.Sprint(parts[0]), "not a JPEG or PNG")) {
			t.Errorf("%s of %d bytes: error %v, %v", c.mime, len(c.data), isErr, parts)
		}
	}
}

// TestToolWithCallAndAnswerRefused guards a tool that sets both ways to
// answer, and one that sets neither: the server refuses to start rather
// than pick one, or offer a tool every call to which would fail.
func TestToolWithCallAndAnswerRefused(t *testing.T) {
	both := echoTool()
	both.Answer = func(context.Context, Args) ([]Content, error) { return nil, nil }
	s := &Server{Tools: []Tool{both}}
	if err := s.Serve(context.Background(), strings.NewReader(""), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "both Call and Answer") {
		t.Errorf("Serve: %v", err)
	}
	neither := echoTool()
	neither.Call = nil
	s = &Server{Tools: []Tool{neither}}
	if err := s.Serve(context.Background(), strings.NewReader(""), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "neither Call nor Answer") {
		t.Errorf("Serve with a tool of no handler: %v", err)
	}
}

// TestAnswerPanicIsAToolError guards a tool with Answer that panics: the
// call is a tool error that holds nothing of the panic, and the server
// goes on.
func TestAnswerPanicIsAToolError(t *testing.T) {
	bad := Tool{Name: "bad", InputSchema: json.RawMessage(`{"type":"object"}`),
		Answer: func(context.Context, Args) ([]Content, error) { panic("secret value") }}
	s := start(t, &Server{Tools: []Tool{bad, echoTool()}})
	s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"bad",` + modern + `}}`)
	parts, isErr := contentOf(t, s.recv())
	if !isErr || strings.Contains(fmt.Sprint(parts), "secret") || !strings.Contains(fmt.Sprint(parts), "INTERNAL") {
		t.Errorf("a panic: error %v, %v", isErr, parts)
	}
	s.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"text":"on"},` + modern + `}}`)
	if parts, isErr := contentOf(t, s.recv()); isErr || fmt.Sprint(parts[0].(map[string]any)["text"]) != "on" {
		t.Errorf("after the panic: %v %v", isErr, parts)
	}
}

// TestNumberArgument guards Args.Number: a number in range is read, one out
// of range or not a number refused, and one not given reported so.
func TestNumberArgument(t *testing.T) {
	a := Args{fields: map[string]json.RawMessage{"c": json.RawMessage(`-600.5`), "w": json.RawMessage(`"x"`), "big": json.RawMessage(`1e9`)}}
	if v, ok, err := a.Number("c", -1e5, 1e5); err != nil || !ok || v != -600.5 {
		t.Errorf("c: %v %v %v", v, ok, err)
	}
	if _, _, err := a.Number("w", 0, 1); err == nil {
		t.Error("a string read as a number")
	}
	if _, _, err := a.Number("big", 0, 1e5); err == nil {
		t.Error("a number out of range read")
	}
	if _, ok, err := a.Number("none", 0, 1); ok || err != nil {
		t.Errorf("not given: %v %v", ok, err)
	}
}
