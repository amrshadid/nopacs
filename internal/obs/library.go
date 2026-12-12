// SPDX-License-Identifier: Apache-2.0

package obs

import (
	"context"
	"log/slog"
	"strings"
)

// LibraryMessage is the message of every line a library writes through
// LibraryLogger. A library's own message is free text that varies with what
// it met (a character set's name, a tag); the log's schema keeps the message
// a constant an event can be searched by, so the library's words go into
// the field LibraryTextKey instead.
const LibraryMessage = "library: the DICOM library logged a line"

// LibraryTextKey is the field that holds a library line's own message and
// attributes, as one text.
const LibraryTextKey = "library_text"

// LibraryLogger returns a logger for a library's global log that writes
// into base: each line under LibraryMessage, at its own level, with the
// library's message and attributes folded into LibraryTextKey. A library
// line names keys this program never registered, so they cannot stand as
// fields of their own. Lines below Warn are dropped unless base writes
// debug lines: the library's own default writes Warn and above, and its
// Info lines describe each step of a read, which would flood a server's
// log.
func LibraryLogger(base *slog.Logger) *slog.Logger {
	return slog.New(&libraryHandler{inner: base.Handler()})
}

// libraryHandler is the handler LibraryLogger wraps around the server's.
type libraryHandler struct {
	inner slog.Handler
	// pre holds the attributes a library bound with Logger.With, already
	// written as text, with the groups they were bound under.
	pre string
	// group is the prefix of the groups a library opened with WithGroup.
	group string
}

// Enabled reports whether a line at level is written: at Warn and above
// when base writes it, below Warn only when base writes debug lines.
func (h *libraryHandler) Enabled(ctx context.Context, level slog.Level) bool {
	if !h.inner.Enabled(ctx, level) {
		return false
	}
	return level >= slog.LevelWarn || h.inner.Enabled(ctx, slog.LevelDebug)
}

// Handle writes r through the server's handler under LibraryMessage.
func (h *libraryHandler) Handle(ctx context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	b.WriteString(h.pre)
	r.Attrs(func(a slog.Attr) bool {
		writeAttr(&b, h.group, a)
		return true
	})
	out := slog.NewRecord(r.Time, r.Level, LibraryMessage, r.PC)
	out.AddAttrs(slog.String(LibraryTextKey, b.String()))
	return h.inner.Handle(ctx, out)
}

// WithAttrs keeps attrs as text, to be written into each line's
// LibraryTextKey.
func (h *libraryHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	var b strings.Builder
	b.WriteString(h.pre)
	for _, a := range attrs {
		writeAttr(&b, h.group, a)
	}
	return &libraryHandler{inner: h.inner, pre: b.String(), group: h.group}
}

// WithGroup names the attributes that follow with name as their prefix.
func (h *libraryHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return &libraryHandler{inner: h.inner, pre: h.pre, group: h.group + name + "."}
}

// writeAttr appends a as " key=value", groups flattened into dotted keys
// and empty attributes left out, as slog's own handlers do.
func writeAttr(b *strings.Builder, prefix string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	if a.Value.Kind() == slog.KindGroup {
		inner := prefix
		if a.Key != "" {
			inner += a.Key + "."
		}
		for _, g := range a.Value.Group() {
			writeAttr(b, inner, g)
		}
		return
	}
	b.WriteString(" ")
	b.WriteString(prefix)
	b.WriteString(a.Key)
	b.WriteString("=")
	b.WriteString(a.Value.String())
}
