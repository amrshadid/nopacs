// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/pace"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Config is how a Client reaches its node.
type Config struct {
	// Node is the node, as the tenant's database holds it.
	Node tenant.Node
	// Dial opens a DIMSE node's connections, each through the
	// installation's sender.destinations and the node's TLS
	// (send.Supervisor.NodeDial); nil for a DICOMweb node.
	Dial func(ctx context.Context) (net.Conn, error)
	// HTTP is a DICOMweb node's client, every connection through
	// sender.destinations (send.Supervisor.NodeHTTP); nil for a DIMSE node.
	HTTP *http.Client
	// Credential returns a DICOMweb node's credential in the clear, opened
	// from its sealed form only when a request needs it; nil for none.
	Credential func(ctx context.Context) (string, error)
	// Pace returns what paces the bytes read of a WADO-RS retrieve and its
	// rate in bytes a second, 0 for none, asked at each retrieve so a
	// changed rate holds from the next; nil paces nothing.
	Pace func(ctx context.Context) (*pace.Pacer, int64)
	// Phrase returns the fixed phrase of a connection that failed before
	// anything was said on it (send.ConnectPhrase) and the fault it is, and
	// false for another error; nil knows none. Only a connection that was
	// not made (unreachable, refused) is a node that could not be reached: a
	// destination the installation's rules refuse and a failed TLS handshake
	// are refusals.
	Phrase func(error) (string, tenant.SenderFault, bool)
	// Log receives a line for each failure, never a value of a match; nil
	// discards.
	Log *slog.Logger
}

// Client asks one node: a C-ECHO, C-FIND, C-MOVE or C-GET (PS3.4 Annex
// A, C) of a DIMSE node, a QIDO-RS search or a WADO-RS retrieve (PS3.18
// 10.4, 10.6) of a DICOMweb node. Each call opens its own association or
// requests and closes them before it returns. Nothing it is answered is
// logged: a node's answers are original identifiers.
type Client struct {
	cfg Config
	log *slog.Logger
}

// New returns a client of cfg's node.
func New(cfg Config) (*Client, error) {
	switch {
	case cfg.Node.Type == tenant.NodeDIMSE && cfg.Dial == nil:
		return nil, fault.New(fault.Internal, "remote: a dimse node's client needs its dial")
	case cfg.Node.Type == tenant.NodeDICOMweb && cfg.HTTP == nil:
		return nil, fault.New(fault.Internal, "remote: a dicomweb node's client needs its HTTP client")
	case cfg.Node.Type != tenant.NodeDIMSE && cfg.Node.Type != tenant.NodeDICOMweb:
		return nil, fault.New(fault.Internal, "remote: a node is dimse or dicomweb")
	}
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Client{cfg: cfg, log: log}, nil
}

// The phrases a Client's errors say, fixed words that name a fact of the
// node, never its own words.
const (
	PhraseUnreachable   = "the node could not be reached in time"
	PhraseRejected      = "the node refused the association"
	PhraseNoContext     = "the node accepted no presentation context for the request"
	PhraseAborted       = "the node ended the association"
	PhraseEchoFailed    = "the node did not answer C-ECHO with success"
	PhraseNoCredential  = "the node's credential cannot be opened" //nolint:gosec // G101: a phrase for a person, not a credential.
	PhraseNotAuthorized = "the node does not take the credential"
	PhraseNoService     = "the URL does not name a DICOMweb service"
	PhraseServerError   = "the node answered a server error"
	PhraseRedirect      = "the node answered a redirect, which is not followed"
	PhraseWrongAnswer   = "the node answered what the protocol does not allow"
)

// NodeError is a request the node did not answer as asked: unreachable, a
// refusal, or a final status that is not success. Its Phrase is fixed
// words; Status is the node's DIMSE status (PS3.7 Annex C) or HTTP status,
// 0 for none. Its kind is Unavailable for a node that could not be reached
// and Precondition for one that refused.
type NodeError struct {
	Phrase      string
	Status      int
	Unreachable bool
	// Refused is set when the installation's rules (sender.destinations)
	// do not allow the node's address: nothing was sent, and no retry
	// helps until a person changes the node or the setting.
	Refused bool
	err     error
}

// Error says the phrase and the status.
func (e *NodeError) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("remote: %s (status %04X)", e.Phrase, e.Status)
	}
	return "remote: " + e.Phrase
}

// Unwrap returns the cause, for the log only.
func (e *NodeError) Unwrap() error { return e.err }

// Kind returns the error's kind: Unavailable for a node that could not be
// reached, Precondition for one that refused.
func (e *NodeError) Kind() fault.Kind {
	if e.Unreachable {
		return fault.Unavailable
	}
	return fault.Precondition
}

// AsFault returns err as the fault it is: a NodeError as its kind with its
// phrase, a fault as it is, and anything else as Unavailable, the node not
// answering.
func AsFault(err error) error {
	if err == nil {
		return nil
	}
	var ne *NodeError
	if errors.As(err, &ne) {
		return fault.Wrap(ne.Kind(), err, strings.TrimPrefix(ne.Error(), "remote: "))
	}
	var fe *fault.Error
	if errors.As(err, &fe) {
		return err
	}
	return fault.Wrap(fault.Unavailable, err, PhraseUnreachable)
}

// unreachable returns the NodeError of a connection that failed, with the
// fixed phrase the dialer gave when it gave one.
func (c *Client) unreachable(err error) *NodeError {
	phrase, unreachable, refused := PhraseUnreachable, true, false
	if c.cfg.Phrase != nil {
		if p, f, ok := c.cfg.Phrase(err); ok {
			phrase = p
			unreachable = f == tenant.SenderFaultUnreachable || f == tenant.SenderFaultConnectionRefused
			refused = f == tenant.SenderFaultAddressNotAllowed
		}
	}
	return &NodeError{Phrase: phrase, Unreachable: unreachable, Refused: refused, err: err}
}

// Attribute is one attribute of a match, as the node answered it: an
// original value.
type Attribute struct {
	// Tag is the attribute's tag.
	Tag uint32
	// Keyword is the dictionary's keyword, empty for one it does not name.
	Keyword string
	// Value is its text, multiple values joined by "\".
	Value string
}

// Match is one match of a query, its attributes in tag order, those the
// request asked for that the node answered.
type Match struct {
	// Attributes are the attributes answered.
	Attributes []Attribute
	// KeysNotSupported says the node answered it with status FF01: one or
	// more optional keys were not supported (PS3.4 C.4.1.1.4).
	KeysNotSupported bool
}

// Value returns the value of the match's attribute t, empty when it has
// none.
func (m Match) Value(t uint32) string {
	for _, a := range m.Attributes {
		if a.Tag == t {
			return a.Value
		}
	}
	return ""
}

// FindResult is what a query found in all.
type FindResult struct {
	// Total is the matches handed to the caller.
	Total int64
	// Truncated says the query stopped at its limit.
	Truncated bool
	// KeysNotSupported says some match was answered FF01.
	KeysNotSupported bool
}

// Echo tries the node: a C-ECHO on an association of its own (PS3.4 A.4)
// for a DIMSE node, a QIDO-RS search for one study for a DICOMweb node. It
// returns nil when the node answered with success, and a NodeError that
// says why otherwise.
func (c *Client) Echo(ctx context.Context) error {
	if c.cfg.Node.Type == tenant.NodeDICOMweb {
		return c.echoWeb(ctx)
	}
	return c.echoDIMSE(ctx)
}

// errLimit stops a query at its limit.
var errLimit = errors.New("remote: the query reached its limit")

// Find asks the node r and hands each match to onMatch, in the order the
// node sends them, up to limit (at least 1); past it the query is canceled
// and the result says truncated. An error from onMatch stops the query and
// is returned.
func (c *Client) Find(ctx context.Context, r Request, limit int, onMatch func(Match) error) (FindResult, error) {
	if limit < 1 {
		limit = 1
	}
	if c.cfg.Node.Type == tenant.NodeDICOMweb {
		return c.qido(ctx, r, limit, onMatch)
	}
	return c.cfind(ctx, r, limit, onMatch)
}

// matchOf returns the attributes of an answer that the request asked for,
// in tag order.
func matchOf(ds *dataset.Dataset, r Request) Match {
	var m Match
	for _, k := range r.Keys {
		v, ok := textOf(ds, k.Tag)
		if !ok {
			continue
		}
		m.Attributes = append(m.Attributes, Attribute{Tag: k.Tag, Keyword: tag.Tag(k.Tag).GetKeyword(), Value: v})
	}
	return m
}

// textOf returns an attribute's text, without its padding, multiple values
// joined by "\", and whether the data set holds it.
func textOf(ds *dataset.Dataset, t uint32) (string, bool) {
	e, ok := ds.Get(tag.Tag(t))
	if !ok {
		return "", false
	}
	if v, err := ds.GetTextValue(tag.Tag(t)); err == nil && unpad(v) != "" {
		return unpad(v), true
	}
	switch x := e.GetValue().(type) {
	case nil:
		return "", true
	case string:
		return unpad(x), true
	case []string:
		return unpad(strings.Join(x, `\`)), true
	case []byte:
		// A person's name the library does not read as text: decoded by
		// the data set's character set.
		if pn, err := ds.GetPersonName(tag.Tag(t)); err == nil && pn != nil {
			return unpad(pn.String()), true
		}
		return unpad(string(x)), true
	}
	// A number the library decoded (an IS or DS value, such as Number of
	// Study Related Instances): written as text, values joined by "\".
	s := strings.Trim(fmt.Sprint(e.GetValue()), "[]")
	return strings.Join(strings.Fields(s), `\`), true
}

// unpad returns a value without the padding of its VR: a UI value is
// padded with NUL to an even length, other text with spaces (PS3.5 6.2), and
// a value with its padding is not the UID or text a person or a lookup
// compares.
func unpad(s string) string { return strings.Trim(s, " \x00") }

// Outcome is what a node said of a retrieve of one study: its final
// counts, how many UIDs its Failed SOP Instance UID List named, and its
// final status (PS3.4 C.4.2.1.5 to C.4.2.1.9); for a WADO-RS retrieve the
// parts read and those not landed, and the HTTP status of a failed request.
type Outcome struct {
	Completed, Failed, Warning, FailedUIDs int64
	Status                                 int32
}

// Arrival is one file a retrieve hands back: its class, instance and
// syntax as the node said (empty for a WADO-RS part, whose header says
// them), and Body, a whole Part 10 file (PS3.10 7.1).
type Arrival struct {
	SOPClassUID, SOPInstanceUID, TransferSyntaxUID string
	Body                                           io.Reader
}

// Land takes one file a retrieve hands back and reports whether it was
// kept; it reads Body to its end or as far as it keeps.
type Land func(ctx context.Context, a Arrival) bool
