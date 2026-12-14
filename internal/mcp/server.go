// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// ModernVersion is the protocol revision served statelessly, with its version
// in each request's _meta (MCP 2026-07-28).
const ModernVersion = "2026-07-28"

// LegacyVersions are the earlier revisions served after an initialize
// handshake, newest first. What this server uses of them (tools, text
// resources, cancellation, ping) is the same in each; the newest is answered
// to a client that asks for one not listed, as their handshake says.
var LegacyVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// methodCancel is the notification that stops a request, spelled as the
// protocol spells it (MCP 2026-07-28, "Cancellation").
const methodCancel = "notifications/cancelled" //nolint:misspell // the protocol's method name, not prose

// The _meta keys of a modern request and result (MCP 2026-07-28, "_meta").
const (
	metaVersion      = "io.modelcontextprotocol/protocolVersion"
	metaCapabilities = "io.modelcontextprotocol/clientCapabilities"
	metaServerInfo   = "io.modelcontextprotocol/serverInfo"
)

// Defaults of the server's bounds, used when a field is zero.
const (
	DefaultMaxLine     = 1 << 20
	DefaultMaxInFlight = 4
	DefaultMaxQueued   = 32
	DefaultMaxResult   = 256 << 10
	DefaultTimeout     = 60 * time.Second
	// cacheTTL is how long a client may keep a list or a resource it read
	// before asking again (MCP 2026-07-28, CacheableResult): a minute, since
	// tenants and attributes change rarely and a stale list costs only a
	// refused call.
	cacheTTL = 60_000
)

// Tool is one tool the server offers.
type Tool struct {
	// Name is the tool's unique name: letters, digits, _ - and . only.
	Name string
	// Title is a short name for a person.
	Title string
	// Description tells the assistant what the tool does and when to use it.
	Description string
	// InputSchema is the JSON Schema of the arguments, an object schema.
	InputSchema json.RawMessage
	// Changes marks a tool that may change what the archive holds or how it
	// is configured; a tool without it only reads. Its hints tell a host to
	// ask a person before a call (MCP 2025-03-26, ToolAnnotations), which
	// the host must still treat as untrusted.
	Changes bool
	// Destructive marks a changing tool that may replace or remove what is
	// there, rather than only add to it.
	Destructive bool
	// Idempotent marks a changing tool whose call made twice with the same
	// arguments has no effect beyond the first.
	Idempotent bool
	// Static marks a tool whose answer is the program's own text and holds
	// nothing read from the archive (the agent guide, a command's help): its text
	// is sent as written, with no label and no cut. Every other tool's text
	// is cleaned and labeled as text from the archive (see cleanText).
	Static bool
	// OwnMembers names members of the top-level JSON object of the tool's
	// answer whose string values are the program's own words, not text read
	// from the archive (a change's preview): they are cleaned of invisible
	// and control characters but never cut.
	OwnMembers []string
	// OutputSchema, when set, is the JSON Schema of the object the tool's text
	// answer holds (MCP 2026-07-28, "Tool", outputSchema). A tool that sets it
	// answers its JSON also as structuredContent beside the text, the same
	// document after the same cleaning, so a client may read either. It is
	// set only for a tool whose answer is a JSON object.
	OutputSchema json.RawMessage
	// Call answers a call with the text the assistant reads. An error is
	// answered as a tool error (isError) with its text, so the assistant can
	// correct the call; its text must hold nothing the assistant may not see.
	Call func(ctx context.Context, args Args) (string, error)
	// Timeout, when set, bounds a call of this tool instead of
	// Server.Timeout: for a tool whose work is long by nature and bounded by
	// its own limits (a download of a capped set), which a timeout set for
	// one call to the archive would cut short. A cancellation still ends it.
	Timeout time.Duration
	// Answer, instead of Call, answers with parts of text and pictures (MCP
	// 2025-06-18 and 2026-07-28, "Tool Result": TextContent and
	// ImageContent; image content exists in every revision this server
	// speaks). A tool sets Call or Answer, never both. Its text is bounded by
	// MaxResult and its pictures by MaxImageResult, the answer refused whole
	// past either; an error is answered as Call's is.
	Answer func(ctx context.Context, args Args) ([]Content, error)
}

// Resource is one resource the server lists.
type Resource struct {
	URI, Name, Title, Description, MIMEType string
}

// ResourceTemplate is a family of resources named by an RFC 6570 template.
type ResourceTemplate struct {
	URITemplate, Name, Title, Description, MIMEType string
}

// Contents is what a resource holds: text of a media type.
type Contents struct {
	MIMEType, Text string
}

// ErrUnknownResource is returned by Server.Read for a URI it does not serve;
// the client is answered the protocol's resource-not-found error.
var ErrUnknownResource = errors.New("no such resource")

// ErrRefused is wrapped by an error of Server.Read that refuses what was
// asked (a name the archive refuses, a grant the key lacks), as opposed to a
// failure to answer: the client is answered invalid params with its text.
var ErrRefused = errors.New("refused")

// Server is an MCP server over one stream. Its fields are set before Serve.
type Server struct {
	// Name and Version identify the program to the client.
	Name, Version string
	// Instructions tell the assistant how to use the server as a whole.
	Instructions string
	// Tools are the tools offered, in the order they are listed.
	Tools []Tool
	// Resources lists the resources; nil lists none.
	Resources func(ctx context.Context) ([]Resource, error)
	// Templates are the resource templates listed.
	Templates []ResourceTemplate
	// Read returns a resource's contents, or ErrUnknownResource.
	Read func(ctx context.Context, uri string) (Contents, error)
	// Log receives one line per request (its method, the tool's name, the
	// outcome and the time it took) and never an argument or an answer.
	// Nil logs nothing.
	Log func(line string)
	// MaxLine bounds a message read, in bytes (DefaultMaxLine when zero).
	MaxLine int
	// MaxInFlight bounds the requests that run at once (DefaultMaxInFlight).
	MaxInFlight int
	// MaxQueued bounds the requests waiting or running; one more is refused
	// at once (DefaultMaxQueued, and never fewer than MaxInFlight).
	MaxQueued int
	// MaxResult bounds the text of a tool's answer, in bytes
	// (DefaultMaxResult).
	MaxResult int
	// MaxImageResult bounds the pictures of a tool's answer, in bytes as
	// sent, base64 encoded (DefaultMaxImageResult).
	MaxImageResult int
	// MaxValue bounds each string value of a tool's text answer, in
	// characters (DefaultMaxValue); a longer one is cut and says so.
	MaxValue int
	// Prompts are the prompts offered, in the order they are listed; none
	// lists none and the server does not claim the capability.
	Prompts []Prompt
	// Timeout bounds one request (DefaultTimeout).
	Timeout time.Duration

	once    sync.Once
	prepErr error
	tools   map[string]*toolEntry
	out     *writer
	slots   chan struct{}
	queue   chan struct{}
	mu      sync.Mutex
	legacy  string // the version an initialize fixed; empty before one
	active  map[string]*running
	// legacyElicit says the client that initialized declared it can be
	// asked a form (elicitation), so a change asks the person over the
	// stream.
	legacyElicit bool
	// ended is closed when the stream's input ends, which releases the
	// requests of the server still waiting for a response; nil before
	// Serve, and for the HTTP transport, which has no stream.
	ended chan struct{}
	// requests counts the requests of the server sent, for their ids;
	// waiting holds each one waiting for its response, by id.
	requests int64
	waiting  map[string]chan reply
	// approvals seals the state of a question to the person that a
	// 2026-07-28 client echoes.
	approvals approvals
}

// toolEntry is a tool with what was read of its schema.
type toolEntry struct {
	Tool
	shape schemaShape
}

// running is a request in progress, which a cancellation may end.
type running struct {
	cancel   context.CancelFunc
	canceled bool
}

// Serve reads requests from in and writes answers to out until in ends or
// ctx is done, then cancels what is still running, waits for it and returns.
// Its error is a tool whose schema cannot be read, or a stream that failed
// other than by ending.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	if err := s.ready(); err != nil {
		return err
	}
	s.out = &writer{w: out}
	lines := &lineReader{r: bufio.NewReaderSize(in, 64<<10), max: s.MaxLine}
	// The end of input ends reading only: what is running still answers,
	// each within Timeout, since a client may write its last request and
	// close its end at once. Only ctx (a signal) stops the requests.
	var wg sync.WaitGroup
	defer wg.Wait()
	// Once the input ends no response can arrive: a request of the server
	// still waiting is released first, before the wait for what runs.
	ended := make(chan struct{})
	s.mu.Lock()
	s.ended = ended
	s.mu.Unlock()
	defer close(ended)
	readCtx, stopReading := context.WithCancel(ctx)
	defer stopReading()
	type read struct {
		line    []byte
		tooLong bool
		err     error
	}
	next := make(chan read)
	go func() {
		for {
			l, long, err := lines.next()
			select {
			case next <- read{l, long, err}:
			case <-readCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		var r read
		select {
		case <-readCtx.Done():
			return nil
		case r = <-next:
		}
		if r.err != nil {
			if errors.Is(r.err, io.EOF) {
				return nil
			}
			return fmt.Errorf("reading the client's messages: %w", r.err)
		}
		if r.tooLong {
			s.out.send(response{ID: nullID, Error: &rpcError{Code: codeInvalidRequest, Message: fmt.Sprintf("a message is longer than %d bytes", s.MaxLine)}})
			continue
		}
		if len(r.line) == 0 {
			continue
		}
		s.handle(ctx, r.line, &wg)
	}
}

// ready prepares the server once, whichever transport asks first: the
// stdio loop, or the first message of the HTTP transport, where many
// requests may arrive at once.
func (s *Server) ready() error {
	s.once.Do(func() { s.prepErr = s.prepare() })
	return s.prepErr
}

// prepare fills the bounds left at zero and reads every tool's schema.
func (s *Server) prepare() error {
	if s.MaxLine <= 0 {
		s.MaxLine = DefaultMaxLine
	}
	if s.MaxInFlight <= 0 {
		s.MaxInFlight = DefaultMaxInFlight
	}
	if s.MaxQueued <= 0 {
		s.MaxQueued = DefaultMaxQueued
	}
	s.MaxQueued = max(s.MaxQueued, s.MaxInFlight)
	if s.MaxResult <= 0 {
		s.MaxResult = DefaultMaxResult
	}
	if s.MaxImageResult <= 0 {
		s.MaxImageResult = DefaultMaxImageResult
	}
	if s.MaxValue <= 0 {
		s.MaxValue = DefaultMaxValue
	}
	if s.Timeout <= 0 {
		s.Timeout = DefaultTimeout
	}
	if err := s.checkPrompts(); err != nil {
		return err
	}
	s.slots = make(chan struct{}, s.MaxInFlight)
	s.queue = make(chan struct{}, s.MaxQueued)
	s.active = map[string]*running{}
	s.tools = map[string]*toolEntry{}
	for _, t := range s.Tools {
		shape, err := readSchema(t.InputSchema)
		if err != nil {
			return fmt.Errorf("tool %s: %w", t.Name, err)
		}
		if t.Call != nil && t.Answer != nil {
			return fmt.Errorf("tool %s sets both Call and Answer", t.Name)
		}
		if t.Call == nil && t.Answer == nil {
			// A listed tool with no handler would fail every call it is
			// offered for; it is refused when the server starts instead.
			return fmt.Errorf("tool %s sets neither Call nor Answer", t.Name)
		}
		if _, dup := s.tools[t.Name]; dup {
			return fmt.Errorf("tool %s is listed twice", t.Name)
		}
		s.tools[t.Name] = &toolEntry{Tool: t, shape: shape}
	}
	return nil
}

// handle answers one line. Notifications and the requests that need no
// call to the archive are answered here, in order; the others run on their
// own goroutine within the bound on requests in flight.
func (s *Server) handle(ctx context.Context, line []byte, wg *sync.WaitGroup) {
	m, errID, perr := parseMessage(line)
	if perr != nil {
		s.out.send(response{ID: errID, Error: perr})
		s.log("refused a message: %s", perr.Message)
		return
	}
	if m.Method == "" {
		s.deliver(m) // a response from the client
		return
	}
	if m.ID == nil {
		s.notify(m)
		return
	}
	// Nothing past here repeats the method at more than maxEcho bytes.
	method := clip(m.Method)
	era, rerr := s.era(m)
	if rerr != nil {
		s.out.send(response{ID: m.ID, Error: rerr})
		s.log("%s: refused: %s", method, rerr.Message)
		return
	}
	switch m.Method {
	case "initialize", "ping", "server/discover", "tools/list", "resources/templates/list", "prompts/list", "prompts/get":
		start := time.Now()
		res, rerr := s.answerNow(m, era)
		s.reply(m, era, res, rerr, start, s.knownPrompt(m))
		return
	case "tools/call", "resources/read", "resources/list":
	default:
		s.out.send(response{ID: m.ID, Error: &rpcError{Code: codeMethodNotFound, Message: "method not served: " + method}})
		s.log("%s: not served", method)
		return
	}
	// A host may send several calls at once; they wait their turn for one
	// of MaxInFlight slots, and only past MaxQueued is one refused, at once,
	// so the reader never blocks and a cancellation is always read.
	select {
	case s.queue <- struct{}{}:
	default:
		s.out.send(response{ID: m.ID, Error: &rpcError{Code: codeInternal, Message: fmt.Sprintf("busy: %d requests are already waiting or running; send this again when one has answered", s.MaxQueued)}})
		s.log("%s: refused: busy", m.Method)
		return
	}
	key, _ := idKey(m.ID) // parseMessage admitted only ids idKey reads
	s.mu.Lock()
	if _, dup := s.active[key]; dup {
		s.mu.Unlock()
		<-s.queue
		s.out.send(response{ID: m.ID, Error: &rpcError{Code: codeInvalidRequest, Message: "a request with this id is still running"}})
		return
	}
	limit := s.timeoutOf(m)
	rctx, cancel := context.WithTimeout(ctx, limit)
	run := &running{cancel: cancel}
	s.active[key] = run
	s.mu.Unlock()
	// A request that asked for progress gets a sink its tool may report to;
	// it is closed before the answer is sent, so no notice follows it.
	sink := s.progressSink(m)
	if sink != nil {
		rctx = context.WithValue(rctx, progressKey{}, sink)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() { <-s.queue }()
		defer cancel()
		start := time.Now()
		var (
			res  map[string]any
			rerr *rpcError
			tool string
		)
		select {
		case s.slots <- struct{}{}:
			res, rerr, tool = s.answerLater(rctx, m, era)
			<-s.slots
		case <-rctx.Done():
			rerr = &rpcError{Code: codeInternal, Message: fmt.Sprintf("waited %s for one of the %d running requests to answer; send this again", limit, s.MaxInFlight)}
		}
		sink.close()
		s.mu.Lock()
		delete(s.active, key)
		canceled := run.canceled
		s.mu.Unlock()
		if canceled {
			// The client asked to stop it: no answer is sent (MCP
			// 2026-07-28, "Cancellation").
			s.log("%s%s: canceled after %s", m.Method, toolSuffix(tool), time.Since(start).Round(time.Millisecond))
			return
		}
		s.reply(m, era, res, rerr, start, tool)
	}()
}

// toolSuffix names a tool in a log line.
func toolSuffix(tool string) string {
	if tool == "" {
		return ""
	}
	return " " + tool
}

// notify acts on a notification. Only a cancellation does anything; an
// unknown or malformed one is ignored, as notifications are never answered.
func (s *Server) notify(m message) {
	if m.Method != methodCancel {
		return
	}
	id, ok := m.Params["requestId"]
	if !ok {
		return
	}
	key, ok := idKey(id)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.active[key]; ok {
		r.canceled = true
		r.cancel()
	}
}

// era decides which rules serve a request: the modern ones when its _meta
// names a version, the earlier ones once an initialize fixed one. Its error
// is the answer to a request neither allows.
func (s *Server) era(m message) (string, *rpcError) {
	if m.Method == "initialize" {
		return "", nil
	}
	if _, isModern, rerr := modernEra(m); rerr != nil || isModern {
		if rerr != nil {
			return "", rerr
		}
		return ModernVersion, nil
	}
	s.mu.Lock()
	legacy := s.legacy
	s.mu.Unlock()
	if legacy != "" || m.Method == "ping" {
		return legacy, nil
	}
	return "", &rpcError{Code: codeInvalidParams, Message: "the request names no protocol version: send " + metaVersion +
		" (" + ModernVersion + ") and " + metaCapabilities + " in _meta, or open with initialize (" + LegacyVersions[0] + " or earlier)",
		Data: map[string]any{"supported": supported()}}
}

// modernEra reads the version a request's _meta names. isModern says the
// request names one; asked is that version as written, for the HTTP
// transport's header check; the error answers a _meta that is not an
// object, a version not served, or a request without the client's
// capabilities.
func modernEra(m message) (asked string, isModern bool, rerr *rpcError) {
	meta, ok := m.Params["_meta"]
	if !ok {
		return "", false, nil
	}
	fields, err := objectFields(meta)
	if err != nil {
		return "", false, &rpcError{Code: codeInvalidParams, Message: "_meta must be an object: " + clip(err.Error())}
	}
	raw, ok := fields[metaVersion]
	if !ok {
		return "", false, nil
	}
	var v string
	if json.Unmarshal(raw, &v) != nil || v != ModernVersion {
		return v, true, &rpcError{Code: codeUnsupportedVersion, Message: "Unsupported protocol version",
			Data: map[string]any{"supported": supported(), "requested": compact(raw)}}
	}
	if _, ok := fields[metaCapabilities]; !ok {
		return v, true, &rpcError{Code: codeInvalidParams, Message: "_meta lacks " + metaCapabilities}
	}
	return v, true, nil
}

// supported lists every version served, the modern first.
func supported() []string {
	return append([]string{ModernVersion}, LegacyVersions...)
}

// reply sends a request's answer and logs it.
func (s *Server) reply(m message, era string, res map[string]any, rerr *rpcError, start time.Time, tool string) {
	s.out.send(s.finish(m, era, res, rerr, start, tool))
}

// finish makes a request's answer, the same on every transport, and logs
// it.
func (s *Server) finish(m message, era string, res map[string]any, rerr *rpcError, start time.Time, tool string) response {
	took := time.Since(start).Round(time.Millisecond)
	if rerr != nil {
		if rerr.Code == codeLegacyNotFound && era == ModernVersion {
			rerr.Code = codeInvalidParams
		}
		s.log("%s%s: error %d after %s", clip(m.Method), toolSuffix(tool), rerr.Code, took)
		return response{ID: m.ID, Error: rerr}
	}
	if era == ModernVersion {
		// A call that asks the person is answered input_required, which
		// its result already says; every other result is complete.
		if _, set := res["resultType"]; !set {
			res["resultType"] = "complete"
		}
		res["_meta"] = map[string]any{metaServerInfo: s.info()}
	}
	b, err := json.Marshal(res)
	if err != nil {
		return response{ID: m.ID, Error: &rpcError{Code: codeInternal, Message: "the answer could not be written as JSON"}}
	}
	outcome := "done"
	if isErr, _ := res["isError"].(bool); isErr {
		outcome = "tool error"
	}
	s.log("%s%s: %s in %s", m.Method, toolSuffix(tool), outcome, took)
	return response{ID: m.ID, Result: b}
}

// info is the server's Implementation object.
func (s *Server) info() map[string]string {
	return map[string]string{"name": s.Name, "version": s.Version}
}

// capabilities are the server's: tools and resources, and prompts when it has
// any, without change notifications or subscriptions, which it never sends.
func (s *Server) capabilities() map[string]any {
	c := map[string]any{"tools": map[string]any{}, "resources": map[string]any{}}
	if len(s.Prompts) > 0 {
		c["prompts"] = map[string]any{}
	}
	return c
}

// log writes one line to Log.
func (s *Server) log(format string, args ...any) {
	if s.Log != nil {
		s.Log(fmt.Sprintf(format, args...))
	}
}
