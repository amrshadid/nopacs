// SPDX-License-Identifier: Apache-2.0

package obs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// Names of the destinations a log line can go to.
const (
	// DestStderr is standard error: written at once, never queued, the last
	// record when every other destination fails.
	DestStderr = "stderr"
	// DestFile is the rotated log file.
	DestFile = "file"
	// DestSyslog is the syslog server.
	DestSyslog = "syslog"
)

// OutputConfig says where the log goes. Each destination that is set gets
// every line, in the same format and with the same guard.
type OutputConfig struct {
	// Format and Level are as for NewLogger.
	Format Format
	Level  slog.Leveler
	// Stderr, when not nil, receives each line as it is logged.
	Stderr io.Writer
	// File, when not nil, is a rotated log file.
	File *FileConfig
	// Syslog, when not nil, is a syslog server.
	Syslog *SyslogConfig

	// seams holds what a test replaces.
	seams outputSeams
}

// outputSeams are the values a test sets to see a destination misbehave.
type outputSeams struct {
	lines    int
	bytes    int64
	fileSink sink
	sysSink  sink
}

// Outputs is a logger and the destinations behind it.
type Outputs struct {
	// Logger writes to every destination.
	Logger *slog.Logger

	queues []*queue
}

// NewOutputs opens the destinations of cfg and returns the logger over them.
// It fails when the file cannot be opened or is readable by others; a syslog
// server that cannot be reached is not a failure here, since the server must
// start while the collector is down. With only standard error it is the
// logger NewLogger makes.
func NewOutputs(cfg OutputConfig) (*Outputs, error) {
	lines, maxBytes := cfg.seams.lines, cfg.seams.bytes
	if lines <= 0 {
		lines = QueueLines
	}
	if maxBytes <= 0 {
		maxBytes = QueueBytes
	}
	opts := LogOptions{Format: cfg.Format, Level: cfg.Level}
	o := &Outputs{}
	var handlers []slog.Handler
	if cfg.Stderr != nil {
		handlers = append(handlers, newHandler(cfg.Stderr, opts, true))
	}
	add := func(name string, s sink) {
		q := newQueue(name, s, lines, maxBytes, func(n uint64) item { return droppedNotice(opts, name, n) })
		o.queues = append(o.queues, q)
		handlers = append(handlers, newQueuedHandler(opts, q))
	}
	if cfg.File != nil {
		s := cfg.seams.fileSink
		if s == nil {
			f, err := openRotating(*cfg.File)
			if err != nil {
				return nil, err
			}
			s = f
		}
		add(DestFile, s)
	}
	if cfg.Syslog != nil {
		s := cfg.seams.sysSink
		if s == nil {
			s = newSyslogSink(*cfg.Syslog)
		}
		add(DestSyslog, s)
	}
	switch len(handlers) {
	case 0:
		return nil, errors.New("no log destination")
	case 1:
		o.Logger = slog.New(handlers[0])
	default:
		o.Logger = slog.New(fanout(handlers))
	}
	return o, nil
}

// droppedNotice is the line that tells a reader of a destination that n lines
// are missing from it, written the way the destination writes every line.
func droppedNotice(opts LogOptions, destination string, n uint64) item {
	var buf bytes.Buffer
	now := time.Now()
	r := slog.NewRecord(now, slog.LevelWarn, DroppedMessage, 0)
	r.AddAttrs(slog.String("destination", destination), slog.Uint64("dropped", n))
	_ = newHandler(&buf, opts, true).Handle(context.Background(), r)
	return item{level: slog.LevelWarn, time: now, line: buf.Bytes()}
}

// Counters returns the dropped-lines counter of each queued destination, for
// the metrics page: the file's and syslog's, at zero for one that is not in
// use, so a dashboard built on them never sees a series appear.
func (o *Outputs) Counters() []Counter {
	var out []Counter
	for _, name := range []string{DestFile, DestSyslog} {
		var n uint64
		for _, q := range o.queues {
			if q.name == name {
				n = q.Dropped()
			}
		}
		out = append(out, LinesDroppedCounter(name, n))
	}
	return out
}

// Close stops taking lines and writes what the queues hold, for at most
// FlushTimeout in all, then closes the destinations. The error says which
// lines could not be written; nil when none were lost at the stop.
func (o *Outputs) Close() error { return o.closeWithin(FlushTimeout) }

// closeWithin is Close with its own bound.
func (o *Outputs) closeWithin(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var problems []string
	for _, q := range o.queues {
		unwritten, err := q.close(max(time.Until(deadline), time.Millisecond))
		if unwritten > 0 {
			problems = append(problems, fmt.Sprintf("%s: %d lines were not written", q.name, unwritten))
		}
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", q.name, err))
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return errors.New("the log was not written whole at the stop (" + strings.Join(problems, "; ") + ")")
}

// capture is the buffer a destination's handler writes one line into.
type capture struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends to the buffer; the handler's caller holds mu.
func (c *capture) Write(p []byte) (int, error) { return c.buf.Write(p) }

// queuedHandler formats a record with its own guarded handler and offers the
// line to a queue, so the caller that logged never waits for the destination.
type queuedHandler struct {
	h   slog.Handler
	cap *capture
	q   *queue
}

// newQueuedHandler returns the handler of a destination behind q.
func newQueuedHandler(opts LogOptions, q *queue) *queuedHandler {
	c := &capture{}
	return &queuedHandler{h: newHandler(c, opts, true), cap: c, q: q}
}

// Enabled reports whether the level is logged.
func (h *queuedHandler) Enabled(ctx context.Context, l slog.Level) bool { return h.h.Enabled(ctx, l) }

// Handle formats the record and queues the line.
func (h *queuedHandler) Handle(ctx context.Context, r slog.Record) error {
	h.cap.mu.Lock()
	h.cap.buf.Reset()
	err := h.h.Handle(ctx, r)
	line := bytes.Clone(h.cap.buf.Bytes())
	h.cap.mu.Unlock()
	if err != nil {
		return err
	}
	h.q.put(item{level: r.Level, time: r.Time, line: line})
	return nil
}

// WithAttrs returns a handler whose lines carry the attributes.
func (h *queuedHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return &queuedHandler{h: h.h.WithAttrs(a), cap: h.cap, q: h.q}
}

// WithGroup returns a handler that nests later attributes in the group.
func (h *queuedHandler) WithGroup(name string) slog.Handler {
	return &queuedHandler{h: h.h.WithGroup(name), cap: h.cap, q: h.q}
}

// fanout hands each record to every handler.
type fanout []slog.Handler

// Enabled reports whether any handler logs the level.
func (f fanout) Enabled(ctx context.Context, l slog.Level) bool {
	for _, h := range f {
		if h.Enabled(ctx, l) {
			return true
		}
	}
	return false
}

// Handle gives every handler its own copy of the record.
func (f fanout) Handle(ctx context.Context, r slog.Record) error {
	var errs []error
	for _, h := range f {
		if h.Enabled(ctx, r.Level) {
			errs = append(errs, h.Handle(ctx, r.Clone()))
		}
	}
	return errors.Join(errs...)
}

// WithAttrs returns a fanout of the handlers with the attributes.
func (f fanout) WithAttrs(a []slog.Attr) slog.Handler {
	out := make(fanout, len(f))
	for i, h := range f {
		out[i] = h.WithAttrs(a)
	}
	return out
}

// WithGroup returns a fanout of the handlers with the group.
func (f fanout) WithGroup(name string) slog.Handler {
	out := make(fanout, len(f))
	for i, h := range f {
		out[i] = h.WithGroup(name)
	}
	return out
}
