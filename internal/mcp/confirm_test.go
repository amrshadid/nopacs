// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// redeem is Confirmations.Redeem's error alone.
func redeem(c *Confirmations, token, patient string) error {
	_, err := c.Redeem(token, patient)
	return err
}

// TestConfirmationsKeepAValue guards the value kept with a token: given
// back by the redeem that accepts it, and by no other; a look (Peek) gives
// it back without spending the token, and refuses one already spent.
func TestConfirmationsKeepAValue(t *testing.T) {
	c := &Confirmations{}
	tok, _, err := c.IssueKeeping("a", "server-token-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Redeem(tok, "b"); !errors.Is(err, ErrTokenMismatch) {
		t.Errorf("another change: %v", err)
	}
	if _, err := c.Peek(tok, "b"); !errors.Is(err, ErrTokenMismatch) {
		t.Errorf("a look for another change: %v", err)
	}
	for range 2 {
		if kept, err := c.Peek(tok, "a"); err != nil || kept != "server-token-1" {
			t.Errorf("a look: kept %q, %v", kept, err)
		}
	}
	if kept, err := c.Redeem(tok, "a"); err != nil || kept != "server-token-1" {
		t.Errorf("kept %q, %v", kept, err)
	}
	if _, err := c.Peek(tok, "a"); !errors.Is(err, ErrTokenUsed) {
		t.Errorf("a look after the token was used: %v", err)
	}
}

// TestConfirmationsBindTheChange guards the confirm tokens of two-step
// changes: a token is accepted once for the change it was issued for, and
// refused for another change, a second time, past its expiry, when altered,
// and when issued by another process (which has another key).
func TestConfirmationsBindTheChange(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	c := &Confirmations{Now: func() time.Time { return now }}
	tok, exp, err := c.Issue("manage_settings\nsetting set a 1")
	if err != nil {
		t.Fatal(err)
	}
	if !exp.Equal(now.Add(DefaultConfirmTTL)) {
		t.Errorf("expires %v, want %v", exp, now.Add(DefaultConfirmTTL))
	}
	if err := redeem(c, tok, "manage_settings\nsetting set a 2"); !errors.Is(err, ErrTokenMismatch) {
		t.Errorf("another change: %v", err)
	}
	// Refused for another change, it still confirms its own.
	if err := redeem(c, tok, "manage_settings\nsetting set a 1"); err != nil {
		t.Errorf("its own change: %v", err)
	}
	if err := redeem(c, tok, "manage_settings\nsetting set a 1"); !errors.Is(err, ErrTokenUsed) {
		t.Errorf("used twice: %v", err)
	}

	tok, _, _ = c.Issue("x")
	now = now.Add(DefaultConfirmTTL)
	if err := redeem(c, tok, "x"); !errors.Is(err, ErrTokenExpired) {
		t.Errorf("at its expiry: %v", err)
	}

	tok, _, _ = c.Issue("y")
	raw, _ := base64.RawURLEncoding.DecodeString(tok)
	raw[nonceLen] ^= 0xff // a later expiry, written by hand
	if err := redeem(c, base64.RawURLEncoding.EncodeToString(raw), "y"); !errors.Is(err, ErrTokenMismatch) {
		t.Errorf("an altered token: %v", err)
	}
	for _, bad := range []string{"", "not-base64!", base64.RawURLEncoding.EncodeToString([]byte("short"))} {
		if err := redeem(c, bad, "y"); !errors.Is(err, ErrTokenMalformed) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	other := &Confirmations{Now: func() time.Time { return now }}
	if err := redeem(other, tok, "y"); !errors.Is(err, ErrTokenMismatch) {
		t.Errorf("another process's token: %v", err)
	}
}

// TestAnnotationsSayWhatAToolChanges guards the hints a host reads: a tool
// that only reads says so, and a changing tool says it is not read-only and
// whether it may replace or remove and whether a repeat is harmless.
func TestAnnotationsSayWhatAToolChanges(t *testing.T) {
	read := annotations(Tool{Title: "r"})
	if read["readOnlyHint"] != true || read["destructiveHint"] != false {
		t.Errorf("a read tool: %v", read)
	}
	change := annotations(Tool{Title: "c", Changes: true, Destructive: true})
	if change["readOnlyHint"] != false || change["destructiveHint"] != true || change["idempotentHint"] != false || change["openWorldHint"] != false {
		t.Errorf("a changing tool: %v", change)
	}
}

// TestAToolThatPanicsIsAToolError guards the server against a fault of one
// tool: its call is answered as an INTERNAL tool error, without the
// panic's value, and the next request is still served.
func TestAToolThatPanicsIsAToolError(t *testing.T) {
	boom := Tool{Name: "boom", InputSchema: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, Args) (string, error) { panic("a value the tool read") }}
	s := start(t, &Server{Tools: []Tool{boom, echoTool()}})
	meta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`
	s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{` + meta + `,"name":"boom"}}`)
	r := s.recv()
	res, _ := r["result"].(map[string]any)
	text := fmt.Sprint(res["content"])
	if res["isError"] != true || !strings.Contains(text, "INTERNAL: the tool failed") || strings.Contains(text, "a value the tool read") {
		t.Errorf("a panic: %v", r)
	}
	s.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{` + meta + `,"name":"echo","arguments":{"text":"still"}}}`)
	if r = s.recv(); !strings.Contains(fmt.Sprint(r["result"]), "still") {
		t.Errorf("after a panic: %v", r)
	}
}

// TestArgsObjectReadsExactNames guards an object argument: its members by
// exact name, a repeated name refused, and a bound on its members.
func TestArgsObjectReadsExactNames(t *testing.T) {
	a, err := parseArgs([]byte(`{"flags":{"Tenant":"x","tenant":"y"}}`), schemaShape{properties: map[string]bool{"flags": true}})
	if err != nil {
		t.Fatal(err)
	}
	f, err := a.Object("flags", 4)
	if err != nil || string(f["tenant"]) != `"y"` || string(f["Tenant"]) != `"x"` {
		t.Errorf("members: %v %v", f, err)
	}
	if _, err := a.Object("flags", 1); err == nil {
		t.Error("an object past its bound was read")
	}
	a, _ = parseArgs([]byte(`{"flags":{"tenant":"x","tenant":"y"}}`), schemaShape{properties: map[string]bool{"flags": true}})
	if _, err := a.Object("flags", 4); err == nil {
		t.Error("a repeated member was read")
	}
}

// TestConfirmationsBoundTheWaiting guards the bound on tokens waiting: past
// Max an Issue is refused, and expired tokens are pruned to make room.
func TestConfirmationsBoundTheWaiting(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	c := &Confirmations{Max: 2, TTL: time.Minute, Now: func() time.Time { return now }}
	for i := range 2 {
		if _, _, err := c.Issue("a"); err != nil {
			t.Fatalf("issue %d: %v", i, err)
		}
	}
	if _, _, err := c.Issue("a"); !errors.Is(err, ErrTooManyPending) {
		t.Errorf("past the bound: %v", err)
	}
	now = now.Add(time.Minute)
	if _, _, err := c.Issue("a"); err != nil {
		t.Errorf("after the others expired: %v", err)
	}
}
