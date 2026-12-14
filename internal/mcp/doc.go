// SPDX-License-Identifier: Apache-2.0

// Package mcp serves the Model Context Protocol (modelcontextprotocol.io) over
// one byte stream: the stdio transport, one JSON-RPC 2.0 message per line, by
// which an AI assistant's host runs a program and asks it for tools and
// resources.
//
// It also answers the messages of the Streamable HTTP transport, one POST at
// a time (Server.ServeHTTPMessage), for a program that serves the endpoint
// and owns the connection: that program checks the Origin, the method, the
// caller and the body's size, and this package the message and the headers
// that mirror it. Over HTTP nothing is kept between requests: an initialize
// fixes no version, and each request of the earlier era is served by the
// version its MCP-Protocol-Version header names.
//
// It speaks both eras of the protocol, so a host of either kind can use it.
// Revision 2026-07-28 is stateless: every request carries its protocol
// version and the client's capabilities in params._meta, and server/discover
// answers what the server supports. Revisions 2025-11-25 and earlier open
// with an initialize handshake whose answer fixes the version for the life of
// the process. A request with the modern metadata is served by the modern
// rules whatever came before it; an initialize selects the earlier rules for
// the requests without it (MCP 2026-07-28, "Versioning and Compatibility",
// dual-era server).
//
// What the package serves is only what its caller gives it: tools, each with
// a JSON Schema for its arguments and a function that answers, with text or
// with text and pictures (JPEG or PNG image content, base64 in the result),
// and text resources. It knows nothing of the archive, opens no file and no
// connection, and holds no secret of anyone's: the keys it has, which sign
// the confirm tokens of two-step changes (Confirmations) and the state of a
// question to the person, are drawn at random for each process and never
// written down.
//
// A tool that makes a change may also ask the person, through the client's
// own window, to approve it (ApproverFrom), where the client declared it can
// be asked (elicitation): for a 2026-07-28 client the call is answered an
// InputRequiredResult and the client calls again with the answer; for an
// earlier one over stdio the server sends an elicitation/create request of
// its own and waits for its response. A client that cannot be asked is not.
//
// Input is hostile. A line is bounded (Server.MaxLine) and a longer one is
// refused without being kept; the envelope and a tool's arguments are read
// with exact names and refused when a name repeats, so the field a host
// showed a person is the field acted on (encoding/json alone matches names
// without regard to case and keeps the last of a repeated name); a tool's
// argument the schema does not name is refused. Work is bounded too: at most
// Server.MaxInFlight requests run at once, others wait up to Server.MaxQueued
// in all and one past that is refused at once, so reading never stops and a
// cancellation is always read; each request has Server.Timeout, a client's
// cancellation notification stops the one it names, and an answer whose text
// is longer than Server.MaxResult, or whose pictures are larger than
// Server.MaxImageResult, is replaced whole by a tool error that says so.
package mcp
