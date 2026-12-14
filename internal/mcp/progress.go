// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// methodProgress is the notification that tells a client how far a request
// is (MCP 2025-06-18 and later, "Progress").
const methodProgress = "notifications/progress"

// metaProgressToken is the _meta member by which a request asks for
// progress: a string or an integer the client chose, repeated in each notice.
const metaProgressToken = "progressToken"

// progressEvery is the least time between two notices of one request: a
// person reads one a second, and more would only fill the client's log.
const progressEvery = time.Second

// progressKey is the context key of a request's progress sink.
type progressKey struct{}

// progressSink sends the progress notices of one request: each with a value
// above the one before, at most one per progressEvery, and none once the
// request has answered (MCP 2025-06-18, "Progress": the progress value must
// increase, and notices stop when the request completes).
type progressSink struct {
	out   *writer
	token json.RawMessage
	every time.Duration

	mu     sync.Mutex
	last   time.Time
	value  float64
	sent   bool
	closed bool
}

// progressSink returns the sink of a request that carries a progress token
// in its _meta, or nil: a request that asked for none, a token that is not a
// string or an integer, or a transport with no stream to send a notice on.
func (s *Server) progressSink(m message) *progressSink {
	if s.out == nil {
		return nil
	}
	meta, ok := m.Params["_meta"]
	if !ok {
		return nil
	}
	fields, err := objectFields(meta)
	if err != nil {
		return nil
	}
	token, ok := fields[metaProgressToken]
	if !ok || !validID(compact(token)) {
		return nil
	}
	return &progressSink{out: s.out, token: compact(token), every: progressEvery}
}

// report sends a notice of progress against total (zero when unknown), with
// a message for a person, unless the request has answered, the value does
// not pass the last one sent, or the last notice is too recent.
func (p *progressSink) report(progress, total float64, message string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if p.closed || (p.sent && (progress <= p.value || now.Sub(p.last) < p.every)) {
		return
	}
	params := map[string]any{metaProgressToken: p.token, "progress": progress}
	if total > 0 {
		params["total"] = total
	}
	if message != "" {
		params["message"] = message
	}
	p.out.notice(methodProgress, params)
	p.last, p.value, p.sent = now, progress, true
}

// close ends the sink: no notice is sent after it.
func (p *progressSink) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
}

// ReportProgress tells the client of the request ctx belongs to how far its
// tool is: progress done of total (zero when the total is unknown), and a
// short message for a person, which must hold nothing the assistant may not
// see. It does nothing when the request asked for no progress, and sends at
// most one notice a second, each with a value above the last.
func ReportProgress(ctx context.Context, progress, total float64, message string) {
	p, _ := ctx.Value(progressKey{}).(*progressSink)
	p.report(progress, total, message)
}

// timeoutOf is the time a request may take: its tool's own Timeout for a
// call of a tool that sets one, else Server.Timeout.
func (s *Server) timeoutOf(m message) time.Duration {
	if m.Method != "tools/call" {
		return s.Timeout
	}
	var name string
	if raw, ok := m.Params["name"]; !ok || json.Unmarshal(raw, &name) != nil {
		return s.Timeout
	}
	if t, ok := s.tools[name]; ok && t.Timeout > 0 {
		return t.Timeout
	}
	return s.Timeout
}
