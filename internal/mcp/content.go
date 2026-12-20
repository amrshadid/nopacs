// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// DefaultMaxImageResult is the default bound of the images of one tool
// answer, in bytes as sent (base64): room for a page of a dozen pictures of
// 512 pixels, or a few of 1024, and far below what a host's model takes in
// one message.
const DefaultMaxImageResult = 8 << 20

// The media types an image part may have. A host shows the picture to a
// model, which reads these two (MCP 2025-06-18 and 2026-07-28, "Tool
// Result", ImageContent: base64 data and its mimeType).
const (
	MediaJPEG = "image/jpeg"
	MediaPNG  = "image/png"
)

// Content is one part of a tool's answer: text, or an image.
type Content struct {
	// Text is a text part's text; empty for an image.
	Text string
	// MIMEType is an image part's media type, MediaJPEG or MediaPNG; empty
	// for a text part.
	MIMEType string
	// Data is an image part's bytes, sent base64 encoded.
	Data []byte
}

// TextPart is a part of text.
func TextPart(text string) Content { return Content{Text: text} }

// ImagePart is a picture of the media type given.
func ImagePart(mime string, data []byte) Content { return Content{MIMEType: mime, Data: data} }

// isImage reports whether c is an image part.
func (c Content) isImage() bool { return c.MIMEType != "" }

// errBadImage is a part that claims to be a picture and is not one of the
// two kinds this server sends: a fault of the tool, never sent to a host,
// which would hand the model bytes labeled as something else.
var errBadImage = errors.New("INTERNAL: the tool answered a picture that is not a JPEG or PNG; nothing was sent")

// checkImage refuses an image part whose bytes do not start as its media
// type says: the JPEG SOI marker and the start of a frame segment (ISO/IEC
// 10918-1 B.1.1.3), or the PNG signature (ISO/IEC 15948 5.2).
func checkImage(c Content) error {
	switch c.MIMEType {
	case MediaJPEG:
		if bytes.HasPrefix(c.Data, []byte{0xFF, 0xD8, 0xFF}) {
			return nil
		}
	case MediaPNG:
		if bytes.HasPrefix(c.Data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}) {
			return nil
		}
	}
	return errBadImage
}

// safeAnswer runs a tool's function and returns its parts: Answer's, or
// Call's text as one part. A panic is an error, as safeCall says.
func (s *Server) safeAnswer(ctx context.Context, t *toolEntry, args Args) (parts []Content, err error) {
	if t.Answer == nil {
		text, err := s.safeCall(ctx, t, args)
		return []Content{TextPart(text)}, err
	}
	defer func() {
		if r := recover(); r != nil {
			s.log("tools/call %s: the tool failed", t.Name)
			parts, err = nil, errors.New("INTERNAL: the tool failed before it answered; read what it was to change before calling it again")
		}
	}()
	return t.Answer(ctx, args)
}

// contentResult is the answer of parts, or the tool error that replaces it
// whole when its text passes MaxResult or its images MaxImageResult: an
// answer cut in part would show the model a series it did not see whole
// without saying so.
func (s *Server) contentResult(t *toolEntry, parts []Content) map[string]any {
	if !t.Static {
		// The one place text read from the archive is made safe to hand to a
		// model; see cleanText. Pictures pass as they are.
		clean := make([]Content, len(parts))
		for i, p := range parts {
			if !p.isImage() {
				p.Text = cleanText(p.Text, s.MaxValue, t.OwnMembers)
			}
			clean[i] = p
		}
		parts = clean
	}
	textBytes, imageBytes := 0, 0
	for _, p := range parts {
		if !p.isImage() {
			textBytes += len(p.Text)
			continue
		}
		if err := checkImage(p); err != nil {
			s.log("tools/call %s: %s", t.Name, err.Error())
			return toolText(err.Error(), true)
		}
		imageBytes += base64.StdEncoding.EncodedLen(len(p.Data))
	}
	if textBytes > s.MaxResult {
		if t.Answer == nil {
			return toolText(fmt.Sprintf("the answer is %d bytes, more than the %d this server sends at once; ask for fewer rows (limit) or fewer attributes", textBytes, s.MaxResult), true)
		}
		return toolText(fmt.Sprintf("the answer's text is %d bytes, more than the %d this server sends at once; ask for fewer images or frames", textBytes, s.MaxResult), true)
	}
	if imageBytes > s.MaxImageResult {
		return toolText(fmt.Sprintf("the answer's pictures are %d bytes as sent, more than the %d this server sends at once; ask for fewer images, a smaller size, or JPEG", imageBytes, s.MaxImageResult), true)
	}
	content := make([]map[string]any, 0, len(parts))
	for _, p := range parts {
		if p.isImage() {
			content = append(content, map[string]any{"type": "image", "mimeType": p.MIMEType, "data": base64.StdEncoding.EncodeToString(p.Data)})
		} else {
			part := map[string]any{"type": "text", "text": p.Text}
			if !t.Static {
				part["_meta"] = map[string]any{untrustedKey: untrustedLabel}
			}
			content = append(content, part)
		}
	}
	res := map[string]any{"content": content, "isError": false}
	if len(t.OutputSchema) > 0 && len(parts) == 1 && !parts[0].isImage() {
		// The same document as the text, read back from the cleaned text, so
		// the two never differ and the structured part carries no value the
		// cleaning removed (MCP 2026-07-28: a tool with an outputSchema
		// answers structuredContent and, for older clients, the same JSON as
		// text).
		// Numbers are kept as written: a 64-bit count must not pass through a
		// float.
		dec := json.NewDecoder(strings.NewReader(parts[0].Text))
		dec.UseNumber()
		var doc map[string]any
		if dec.Decode(&doc) == nil && doc != nil && !dec.More() {
			res["structuredContent"] = doc
		}
	}
	return res
}
