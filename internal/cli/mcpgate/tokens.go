// SPDX-License-Identifier: Apache-2.0

package mcpgate

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// The prefixes of what the gateway issues, so a bearer value is told from a
// key of the archive, and one kind from another, before anything is opened.
const (
	accessPrefix  = "nopacs-mcp-at."
	refreshPrefix = "nopacs-mcp-rt."
	clientPrefix  = "nopacs-mcp-client."
)

// The kinds of sealed value. Each is sealed for its own context, so one
// kind never opens as another (the context is authenticated with the
// value, secret.Keys.Seal).
const (
	kindAccess  = "access"
	kindRefresh = "refresh"
	kindClient  = "client"
)

// sealContext starts the context of every value the gateway seals.
const sealContext = "nopacs mcp gateway/"

// grant is what an access or refresh token holds: its kind, the client it
// was issued to (a digest of its id), its audience (the MCP endpoint, RFC
// 8707 2), the approval it came from (so a reused refresh token revokes
// them all) and the generation of that approval it was issued in (each
// refresh moves the approval to the next, so an earlier refresh token
// presented again is told from the current one), its own id, its expiry
// and the key's, and the key.
type grant struct {
	Kind       string `json:"t"`
	Client     string `json:"c"`
	Audience   string `json:"a"`
	Family     string `json:"f"`
	Gen        int64  `json:"g"`
	ID         string `json:"i"`
	Expires    int64  `json:"e"`
	KeyExpires int64  `json:"x,omitempty"`
	Key        string `json:"k"`
}

// Format prints a fixed text for every verb, so a grant written to a log by
// mistake shows no key.
func (grant) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "mcpgate.grant{...}") }

// registration is what a client id holds: the client's name and its
// redirect URIs, as it registered them (RFC 7591 2).
type registration struct {
	Name      string   `json:"n"`
	Redirects []string `json:"r"`
	Issued    int64    `json:"i"`
}

// The refusals of a token, worded for the 401 challenge: plain text with no
// quote, so they can stand in its error_description.
var (
	errTokenBad     = errors.New("the token is not one this gateway issued, or its secret has changed")
	errTokenKind    = errors.New("the token is of another kind")
	errTokenExpired = errors.New("the token has expired")
	errTokenRevoked = errors.New("the token's approval is revoked or no longer known: sign in again")
	errTokenFor     = errors.New("the token was issued for another server")
)

// seal writes v sealed for kind, behind prefix.
func (g *Gateway) seal(prefix, kind string, v any) (string, error) {
	plain, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	defer clear(plain)
	sealed, err := g.cfg.Keys.Seal(sealContext+kind, plain)
	if err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// open reads a value seal wrote for kind into v. Every failure is the one
// error errTokenBad, which says nothing of what to change.
func (g *Gateway) open(prefix, kind, token string, v any) error {
	enc, ok := strings.CutPrefix(token, prefix)
	if !ok {
		return errTokenBad
	}
	sealed, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		return errTokenBad
	}
	plain, err := g.cfg.Keys.Open(sealContext+kind, sealed)
	if err != nil {
		return errTokenBad
	}
	defer clear(plain)
	dec := json.NewDecoder(bytes.NewReader(plain))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil {
		return errTokenBad
	}
	return nil
}

// openGrant opens a token of kind and checks it is still good: issued for
// this gateway's endpoint, not expired, its key not expired, and its
// approval still in the table of approvals (one revoked, dropped or never
// recorded there, as after the table's file was lost, is refused).
func (g *Gateway) openGrant(kind, token string) (grant, error) {
	prefix := accessPrefix
	if kind == kindRefresh {
		prefix = refreshPrefix
	}
	var gr grant
	if err := g.open(prefix, kind, token, &gr); err != nil {
		return grant{}, err
	}
	now := g.now().Unix()
	switch {
	case gr.Kind != kind:
		return grant{}, errTokenKind
	case gr.Audience != g.resource:
		return grant{}, errTokenFor
	case now >= gr.Expires || (gr.KeyExpires != 0 && now >= gr.KeyExpires):
		return grant{}, errTokenExpired
	case !g.st.live(gr.Family, g.now()):
		return grant{}, errTokenRevoked
	}
	return gr, nil
}

// tokens is the answer of the token endpoint (RFC 6749 5.1).
type tokens struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token,omitempty"`
}

// errKeyExpired refuses to issue for a key already past its expiry.
var errKeyExpired = errors.New("the key has expired")

// lifetimes are when an access token and a refresh token issued now expire:
// at their lifetimes or the key's expiry, whichever is first.
func (g *Gateway) lifetimes(keyExpires time.Time) (access, refresh time.Time, err error) {
	now := g.now()
	access, refresh = now.Add(AccessTTL), now.Add(RefreshTTL)
	if !keyExpires.IsZero() {
		if !now.Before(keyExpires) {
			return access, refresh, errKeyExpired
		}
		access, refresh = minTime(access, keyExpires), minTime(refresh, keyExpires)
	}
	return access, refresh, nil
}

// minTime is the earlier of two times.
func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// issue makes an access token and a refresh token for a key, for a client
// and a generation of an approval, expiring as lifetimes says.
func (g *Gateway) issue(client, family string, gen int64, key string, keyExpires time.Time) (tokens, error) {
	now := g.now()
	access, refresh, err := g.lifetimes(keyExpires)
	if err != nil {
		return tokens{}, err
	}
	var kx int64
	if !keyExpires.IsZero() {
		kx = keyExpires.Unix()
	}
	at := grant{Kind: kindAccess, Client: client, Audience: g.resource, Family: family, Gen: gen, ID: randomID(), Expires: access.Unix(), KeyExpires: kx, Key: key}
	rt := grant{Kind: kindRefresh, Client: client, Audience: g.resource, Family: family, Gen: gen, ID: randomID(), Expires: refresh.Unix(), KeyExpires: kx, Key: key}
	a, err := g.seal(accessPrefix, kindAccess, at)
	if err != nil {
		return tokens{}, err
	}
	r, err := g.seal(refreshPrefix, kindRefresh, rt)
	if err != nil {
		return tokens{}, err
	}
	return tokens{AccessToken: a, TokenType: "Bearer", ExpiresIn: max(1, int64(access.Sub(now)/time.Second)), RefreshToken: r}, nil
}

// clientDigest is what a grant names its client by: a digest of the client
// id, which is long.
func clientDigest(clientID string) string {
	sum := sha256.Sum256([]byte(clientID))
	return hex.EncodeToString(sum[:16])
}

// randomID draws a random identifier, 128 bits in base64url.
func randomID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // crypto/rand.Read never fails (Go 1.24)
	return base64.RawURLEncoding.EncodeToString(b)
}
