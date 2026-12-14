// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"
)

// A change's confirm token binds it to its preview, but the token is
// answered to the assistant, which may make the confirming call alone: it
// is no proof that a person saw the preview. Where the client can ask the
// person itself (elicitation, MCP 2025-06-18 and later), a change that writes
// a file or sends data also asks, through the client's own window, outside
// the model's text, with the preview as the message and a yes or no. The
// token stays required either way; a client that cannot ask keeps the token
// flow alone.
//
// Two forms carry the question, by the revision the client speaks:
//
//   - 2026-07-28: the call is answered an InputRequiredResult holding an
//     elicitation/create input request and a requestState; the client asks
//     the person and calls again with the same arguments, the person's
//     answer in inputResponses and the requestState echoed (MCP 2026-07-28,
//     "Multi Round-Trip Requests"). The state is an HMAC under a key of this
//     server, over the tool, the call's arguments, the message and an
//     expiry, so it is refused for any other call, message or server, and
//     after its time.
//   - the earlier revisions, over stdio, when the client declared the
//     elicitation capability at initialize: the server sends an
//     elicitation/create request and waits for its response (MCP 2025-06-18,
//     "Elicitation").

// Approval is a person's answer to a change, asked through the client.
type Approval int

// The answers Approve gives.
const (
	// NotAsked says the client offers no way to ask the person: the change
	// goes on by its confirm token alone, as before.
	NotAsked Approval = iota
	// Accepted says the person approved the change.
	Accepted
	// Declined says the person refused it.
	Declined
	// Canceled says the person dismissed the question without an answer.
	Canceled
)

// String names an answer for a log or a tool's message.
func (a Approval) String() string {
	switch a {
	case Accepted:
		return "accepted"
	case Declined:
		return "declined"
	case Canceled:
		return "canceled"
	}
	return "not asked"
}

// Approver asks the person behind the client to approve a change. A tool
// gets the one for its call with ApproverFrom and calls Approve with the
// preview's text after the confirm token is known to be good, and before it
// redeems the token and makes the change.
type Approver interface {
	// Approve asks the person to approve the change message describes. It
	// answers NotAsked when the client cannot ask; Accepted, Declined or
	// Canceled with the person's answer; or an error, which the tool returns
	// as it is: for a client of 2026-07-28 the first Approve of a call is
	// such an error, which the server answers as the question, and the
	// client's next call holds the answer. message is shown to the person
	// and must hold no secret and nothing the assistant may not see.
	Approve(ctx context.Context, message string) (Approval, error)
}

// approverKey is the context key of a tool call's Approver.
type approverKey struct{}

// ApproverFrom returns the Approver of the tool call ctx belongs to, or one
// that answers NotAsked when there is none (a tool run outside a server).
func ApproverFrom(ctx context.Context) Approver {
	if a, ok := ctx.Value(approverKey{}).(Approver); ok {
		return a
	}
	return noApprover{}
}

// WithApprover returns ctx carrying a, for a program that runs a tool's
// function outside a server, as a test of the function does.
func WithApprover(ctx context.Context, a Approver) context.Context {
	return context.WithValue(ctx, approverKey{}, a)
}

// noApprover is a client that cannot ask.
type noApprover struct{}

// Approve answers NotAsked.
func (noApprover) Approve(context.Context, string) (Approval, error) { return NotAsked, nil }

// The names of the question's parts.
const (
	// approveInput is the key of the question in inputRequests and of its
	// answer in inputResponses.
	approveInput = "approve"
	// approveField is the one field of the form: a yes or no.
	approveField = "approve"
	// methodElicit is the request that asks the person.
	methodElicit = "elicitation/create"
	// approvalTTL is how long a question's state may be answered: the
	// confirm token's own time.
	approvalTTL = DefaultConfirmTTL
	// maxApprovalMessage bounds the message shown to the person.
	maxApprovalMessage = 4000
)

// ErrNotApproved is wrapped by a tool's error when the person declined or
// canceled the change: nothing was changed.
var ErrNotApproved = errors.New("the person did not approve the change")

// approvalForm is the requested schema of the question: one boolean,
// false unless the person ticks it (MCP 2026-07-28, "Elicitation", form
// mode: a flat object of primitive fields).
func approvalForm() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{approveField: map[string]any{
			"type": "boolean", "title": "Approve this change",
			"description": "Tick to let the assistant make the change described above; leave it, decline or cancel and nothing is changed.",
			"default":     false,
		}},
		"required": []string{approveField},
	}
}

// approvalParams are the params of the elicitation/create that asks the
// person about message.
func approvalParams(message string) map[string]any {
	return map[string]any{"message": message, "requestedSchema": approvalForm()}
}

// approvalMessage is message as shown to the person: cleaned of control and
// invisible characters and bounded.
func approvalMessage(message string) string {
	return cleanLines(message, maxApprovalMessage)
}

// inputRequired is the error a modern call's Approver returns to ask the
// person: the server answers it as an InputRequiredResult.
type inputRequired struct {
	message string
}

// Error says what happened, for a caller that does not answer it as the
// question (a tool run outside a server).
func (e *inputRequired) Error() string {
	return "FAILED_PRECONDITION: the person is asked to approve the change through the client; call again with their answer"
}

// answerOf reads the person's answer to the question from an
// elicitation/create result, ok false when it holds none.
func answerOf(raw json.RawMessage) (Approval, bool) {
	fields, err := objectFields(raw)
	if err != nil {
		return NotAsked, false
	}
	var action string
	if json.Unmarshal(fields["action"], &action) != nil {
		return NotAsked, false
	}
	switch action {
	case "decline":
		return Declined, true
	case "cancel":
		return Canceled, true
	case "accept":
		content, err := objectFields(fields["content"])
		if err != nil {
			return Declined, true
		}
		var yes bool
		if json.Unmarshal(content[approveField], &yes) != nil || !yes {
			// An accepted form that does not tick the box approves
			// nothing.
			return Declined, true
		}
		return Accepted, true
	}
	return NotAsked, false
}

// formDeclared reads an elicitation capability: a client that declared it
// with no mode, or with form among its modes, can be asked by a form (MCP
// 2026-07-28: an empty object is form mode alone).
func formDeclared(raw json.RawMessage) bool {
	f, err := objectFields(raw)
	if err != nil {
		return false
	}
	_, form := f["form"]
	return len(f) == 0 || form
}

// capabilityOf reads, from a capabilities object, whether the client can be
// asked by a form.
func capabilityOf(caps json.RawMessage) bool {
	f, err := objectFields(caps)
	if err != nil {
		return false
	}
	e, ok := f["elicitation"]
	return ok && formDeclared(e)
}

// modernApprover asks through a 2026-07-28 client: it answers the person's
// answer when the call carries one for the same message, and otherwise
// asks.
type modernApprover struct {
	declared bool
	// answered is the answer the call carried, for the message whose
	// digest is message; both zero when it carried none.
	answered Approval
	message  [sha256.Size]byte
}

// Approve answers the carried answer, or asks.
func (m *modernApprover) Approve(_ context.Context, message string) (Approval, error) {
	if !m.declared {
		return NotAsked, nil
	}
	message = approvalMessage(message)
	if m.answered != NotAsked && m.message == sha256.Sum256([]byte(message)) {
		return m.answered, nil
	}
	return NotAsked, &inputRequired{message: message}
}

// approvalState is what a question's requestState binds, under the
// server's MAC: the tool, the digest of the call's arguments and of the
// message, and when it ends.
type approvalState struct {
	Tool    string `json:"t"`
	Args    string `json:"a"`
	Message string `json:"m"`
	Expires int64  `json:"e"`
}

// approvals holds the key of a server's request states, drawn at random on
// first use and never written down, so a state from another server or
// another run is refused.
type approvals struct {
	once sync.Once
	key  []byte
	err  error
}

// mac is the HMAC-SHA256 of body under the key.
func (a *approvals) mac(body []byte) ([]byte, error) {
	a.once.Do(func() {
		k := make([]byte, 32)
		if _, err := rand.Read(k); err != nil {
			a.err = fmt.Errorf("drawing the key of request states: %w", err)
			return
		}
		a.key = k
	})
	if a.err != nil {
		return nil, a.err
	}
	h := hmac.New(sha256.New, a.key)
	_, _ = h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(body))))
	_, _ = h.Write(body)
	return h.Sum(nil), nil
}

// seal writes a state as an opaque string: its JSON and its MAC, base64url.
func (a *approvals) seal(st approvalState) (string, error) {
	body, err := json.Marshal(st)
	if err != nil {
		return "", err
	}
	sum, err := a.mac(body)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(append(body, sum...)), nil
}

// open reads a state sealed by this server, refusing one whose MAC does not
// hold (MCP 2026-07-28: requestState is attacker-controlled input whose
// integrity must be checked).
func (a *approvals) open(s string) (approvalState, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(raw) <= sha256.Size {
		return approvalState{}, errors.New("requestState is not one this server issued")
	}
	body, sum := raw[:len(raw)-sha256.Size], raw[len(raw)-sha256.Size:]
	want, err := a.mac(body)
	if err != nil {
		return approvalState{}, err
	}
	if !hmac.Equal(sum, want) {
		return approvalState{}, errors.New("requestState is not one this server issued")
	}
	var st approvalState
	if err := json.Unmarshal(body, &st); err != nil {
		return approvalState{}, errors.New("requestState is not one this server issued")
	}
	return st, nil
}

// digestArgs is the hex SHA-256 of a call's arguments: each name and its
// value without insignificant space, in the order of the names, so the same
// arguments written in another order or spacing are one call.
func digestArgs(a Args) string {
	names := make([]string, 0, len(a.fields))
	for n := range a.fields {
		names = append(names, n)
	}
	slices.Sort(names)
	h := sha256.New()
	for _, n := range names {
		v := compact(a.fields[n])
		_, _ = h.Write([]byte(strconv.Itoa(len(n)) + ":" + n + strconv.Itoa(len(v)) + ":"))
		_, _ = h.Write(v)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// modernApproverFor reads what a 2026-07-28 tool call carries of the
// question: whether its client declared a form, and the person's answer
// when it echoes a request state this server issued for the same tool and
// arguments, within its time. A state that does not verify, or that was
// issued for another call or has expired, is a protocol error, since the
// client must echo the state unchanged on the retry of the same call
// (MCP 2026-07-28, "Multi Round-Trip Requests", Server Requirements 4 and
// 5).
func (s *Server) modernApproverFor(m message, tool string, args Args) (*modernApprover, *rpcError) {
	ap := &modernApprover{}
	if meta, ok := m.Params["_meta"]; ok {
		if f, err := objectFields(meta); err == nil {
			ap.declared = capabilityOf(f[metaCapabilities])
		}
	}
	raw, ok := m.Params["requestState"]
	if !ok {
		return ap, nil
	}
	var state string
	if json.Unmarshal(raw, &state) != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: "requestState must be the string this server answered"}
	}
	st, err := s.approvals.open(state)
	if err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: err.Error()}
	}
	switch {
	case st.Tool != tool || st.Args != digestArgs(args):
		return nil, &rpcError{Code: codeInvalidParams, Message: "requestState was issued for another call: retry the call it was answered to, with the same arguments"}
	case !time.Now().Before(time.Unix(st.Expires, 0)):
		return nil, &rpcError{Code: codeInvalidParams, Message: "requestState has expired: call the tool again"}
	}
	responses, ok := m.Params["inputResponses"]
	if !ok {
		return ap, nil
	}
	f, err := objectFields(responses)
	if err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: "inputResponses must be an object: " + clip(err.Error())}
	}
	// A response the state did not ask for is ignored (MCP 2026-07-28,
	// "Multi Round-Trip Requests", Error Handling); one missing asks again.
	if a, ok := answerOf(f[approveInput]); ok {
		sum, err := hex.DecodeString(st.Message)
		if err != nil || len(sum) != sha256.Size {
			return nil, &rpcError{Code: codeInvalidParams, Message: "requestState is not one this server issued"}
		}
		ap.answered = a
		copy(ap.message[:], sum)
	}
	return ap, nil
}

// inputRequiredResult is the answer of a call whose tool asked the person:
// the question as an elicitation/create input request, and the state the
// client echoes with the person's answer.
func (s *Server) inputRequiredResult(tool string, args Args, q *inputRequired) (map[string]any, *rpcError) {
	sum := sha256.Sum256([]byte(q.message))
	state, err := s.approvals.seal(approvalState{Tool: tool, Args: digestArgs(args), Message: hex.EncodeToString(sum[:]),
		Expires: time.Now().Add(approvalTTL).Unix()})
	if err != nil {
		return nil, &rpcError{Code: codeInternal, Message: "the question to the person could not be sealed"}
	}
	return map[string]any{
		"resultType":    "input_required",
		"inputRequests": map[string]any{approveInput: map[string]any{"method": methodElicit, "params": approvalParams(q.message)}},
		"requestState":  state,
	}, nil
}

// legacyApprover asks through a client of an earlier revision over stdio,
// which declared elicitation at initialize, by a request of the server's
// own.
type legacyApprover struct {
	s *Server
}

// Approve sends elicitation/create and waits for the client's response,
// the call's end, or the end of the client's stream. A response that is an
// error, or holds no answer, refuses the change: the person was not asked.
func (l legacyApprover) Approve(ctx context.Context, message string) (Approval, error) {
	raw, err := l.s.request(ctx, methodElicit, approvalParams(approvalMessage(message)))
	if err != nil {
		return NotAsked, err
	}
	a, ok := answerOf(raw)
	if !ok {
		return NotAsked, errors.New("FAILED_PRECONDITION: the client answered the question to the person without an answer; nothing was changed")
	}
	return a, nil
}

// approverFor returns the Approver of one tool call: the 2026-07-28 form
// for a modern request, the request of the earlier revisions on a stream
// whose client declared elicitation, and none otherwise (an earlier client
// over HTTP, which has no stream for the server's request).
func (s *Server) approverFor(m message, era, tool string, args Args) (Approver, *rpcError) {
	if era == ModernVersion {
		ap, rerr := s.modernApproverFor(m, tool, args)
		if rerr != nil {
			return nil, rerr
		}
		return ap, nil
	}
	s.mu.Lock()
	asks := s.legacyElicit && s.out != nil && s.ended != nil
	s.mu.Unlock()
	if asks {
		return legacyApprover{s: s}, nil
	}
	return noApprover{}, nil
}
