// SPDX-License-Identifier: Apache-2.0

// Package mcpgate serves the Model Context Protocol over HTTPS to an AI
// assistant that connects from its provider's cloud, as a gateway in front
// of the archive's API: the Streamable HTTP transport at /mcp (MCP
// 2026-07-28 and 2025-11-25, "Transports"), and an OAuth 2.1 authorization
// server of its own for the assistants that sign in rather than send a fixed
// header (MCP 2026-07-28, "Authorization").
//
// Every request to /mcp carries "Authorization: Bearer T". T is a key of the
// archive, sent as a fixed header, or an access token this gateway issued.
// Either way the request runs as that key: the gateway asks the archive who
// the key is, and the tools it serves call the API with it, so the archive's
// grants, network rules, masking and audit apply to the assistant as to any
// client. A key that is not masked is refused unless the gateway was told
// otherwise, since an assistant's provider is an outside service.
//
// The authorization server keeps no database. A client registered by
// dynamic registration (RFC 7591) is its own client id: the registration,
// sealed under the gateway's secret, so registering holds no memory. An
// access token (one hour) and a refresh token (30 days) are the key and
// what the token is for (its kind, client, audience, approval and expiry),
// sealed with AES-256-GCM under the same secret, never past the key's own
// expiry. Revoking the key in the archive revokes every token made from it;
// a new secret file revokes every token and registration. Only what is
// short-lived is held in memory, each bounded: the codes waiting to be
// exchanged (single use, 60 seconds), the refresh tokens already used
// (refresh rotates them, and a used one presented again revokes every token
// of its approval, OAuth 2.1 4.3.1), and the approvals so revoked.
//
// The approval page is plain HTML with no script, under a strict Content
// Security Policy, refused to frames, with a CSRF token bound to a cookie.
// It names the client and where the browser will be sent, and asks for a
// key. PKCE with S256 is required (RFC 7636); the authorization response
// carries the issuer (RFC 9207).
package mcpgate
