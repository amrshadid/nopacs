// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Defaults of Confirmations, used when a field is zero.
const (
	// DefaultConfirmTTL is how long a preview's token may be used: long
	// enough for a person to read a preview and answer the host's approval
	// prompt for the second call, short enough that what was shown is still
	// what is there.
	DefaultConfirmTTL = 5 * time.Minute
	// DefaultMaxPending bounds the tokens issued and not yet used or
	// expired, so a client that previews without end holds no more memory.
	DefaultMaxPending = 256
)

// The refusals of Redeem, worded for the assistant, which may preview again.
var (
	// ErrTokenMalformed is a token this program could not have issued.
	ErrTokenMalformed = errors.New("the confirm token is not one this server issued; preview the change again")
	// ErrTokenMismatch is a token issued for another change: another tool,
	// other arguments, or by another run of this program.
	ErrTokenMismatch = errors.New("the confirm token was issued for another change (another tool or other arguments); a change is made only exactly as its preview showed it, so preview it again")
	// ErrTokenExpired is a token past its time.
	ErrTokenExpired = errors.New("the confirm token has expired; preview the change again and confirm it within its time")
	// ErrTokenUsed is a token already redeemed: each confirms one change.
	ErrTokenUsed = errors.New("the confirm token was already used; each token confirms one change: preview it again")
	// ErrTooManyPending is an Issue refused while too many tokens wait.
	ErrTooManyPending = errors.New("too many previews wait for confirmation; confirm one or let them expire")
)

// The parts of a token: a random nonce, its expiry in Unix seconds, and an
// HMAC-SHA256 over both and the change.
const (
	nonceLen = 16
	macLen   = sha256.Size
	tokenLen = nonceLen + 8 + macLen
)

// Confirmations issues and redeems the confirm tokens of two-step changes:
// a changing tool's first call answers a preview and a token bound to the
// change it shows; the second call carries the token and acts. A token is an
// HMAC, under a key drawn at random for this process, of a nonce, an expiry
// and the change (the tool and its arguments, as the caller writes them in
// one string): it is refused for any other change, after its expiry, a second
// time, and by any other process, which never had the key. The key is never
// written anywhere, so a restart forgets every token. Its fields are set
// before first use; the zero value works.
//
// A token binds a change to its preview: what is made is what was shown. It
// is no proof that a person saw the preview, since the token is answered to
// the assistant inside it and the assistant can make the second call alone;
// a person approves a change only through the host's own prompt before a
// tool call, which the tools' hints ask for (ToolAnnotations).
type Confirmations struct {
	// TTL is how long a token may be used (DefaultConfirmTTL when zero).
	TTL time.Duration
	// Max bounds the tokens waiting (DefaultMaxPending when zero).
	Max int
	// Now is the clock; time.Now when nil.
	Now func() time.Time

	mu      sync.Mutex
	key     []byte
	pending map[[nonceLen]byte]pendingToken
}

// pendingToken is a token issued and not yet redeemed: its expiry, and what
// the caller kept with it.
type pendingToken struct {
	exp  time.Time
	kept string
}

// Issue returns a token for the change patient and when it expires.
func (c *Confirmations) Issue(patient string) (string, time.Time, error) {
	return c.IssueKeeping(patient, "")
}

// IssueKeeping is Issue that keeps a value with the token, which Redeem
// gives back: a server's own confirm token that a preview showed, so the
// confirmed change carries exactly it. The value stays in this process and
// is never part of the token.
func (c *Confirmations) IssueKeeping(patient, kept string) (string, time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ready(); err != nil {
		return "", time.Time{}, err
	}
	now := c.now()
	for n, p := range c.pending {
		if !now.Before(p.exp) {
			delete(c.pending, n)
		}
	}
	limit := c.Max
	if limit <= 0 {
		limit = DefaultMaxPending
	}
	if len(c.pending) >= limit {
		return "", time.Time{}, ErrTooManyPending
	}
	ttl := c.TTL
	if ttl <= 0 {
		ttl = DefaultConfirmTTL
	}
	// Whole seconds, so the expiry the token carries is the one answered.
	exp := now.Add(ttl).Truncate(time.Second)
	var nonce [nonceLen]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", time.Time{}, fmt.Errorf("drawing a token: %w", err)
	}
	raw := make([]byte, 0, tokenLen)
	raw = append(raw, nonce[:]...)
	raw = binary.BigEndian.AppendUint64(raw, uint64(exp.Unix())) // #nosec G115 -- a time after 1970, from the clock
	raw = append(raw, c.mac(raw, patient)...)
	c.pending[nonce] = pendingToken{exp: exp, kept: kept}
	return base64.RawURLEncoding.EncodeToString(raw), exp, nil
}

// Redeem accepts token for the change patient once, or returns why not: a
// token not of this form, one issued for another change or by another
// process, one already used, or one past its expiry. A token refused for
// another change stays usable for its own, so a call with arguments that
// differ by mistake does not cost the person the preview they read. It
// returns what IssueKeeping kept with the token.
func (c *Confirmations) Redeem(token, patient string) (string, error) {
	return c.check(token, patient, true)
}

// Peek is Redeem that leaves the token usable: a tool checks the token, and
// reads what was kept with it, before it asks the person to approve the
// change (Approver), and redeems it only once they have, so a question that
// is declined or never answered does not spend a token that was never
// good.
func (c *Confirmations) Peek(token, patient string) (string, error) {
	return c.check(token, patient, false)
}

// check is Redeem, which spends the token when spend is set, and Peek.
func (c *Confirmations) check(token, patient string, spend bool) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != tokenLen {
		return "", ErrTokenMalformed
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ready(); err != nil {
		return "", err
	}
	body := raw[:nonceLen+8]
	if !hmac.Equal(raw[nonceLen+8:], c.mac(body, patient)) {
		return "", ErrTokenMismatch
	}
	var nonce [nonceLen]byte
	copy(nonce[:], raw[:nonceLen])
	// The expiry is read once the MAC holds, so it is the one issued; it is
	// judged first, since an expired token may already have been pruned.
	exp := time.Unix(int64(binary.BigEndian.Uint64(raw[nonceLen:nonceLen+8])), 0) // #nosec G115 -- a value this process wrote, under its MAC
	if !c.now().Before(exp) {
		delete(c.pending, nonce)
		return "", ErrTokenExpired
	}
	p, ok := c.pending[nonce]
	if !ok {
		return "", ErrTokenUsed
	}
	if spend {
		delete(c.pending, nonce)
	}
	return p.kept, nil
}

// ready draws the key on first use. The caller holds c.mu.
func (c *Confirmations) ready() error {
	if c.key != nil {
		return nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return fmt.Errorf("drawing the key of confirm tokens: %w", err)
	}
	c.key = key
	c.pending = map[[nonceLen]byte]pendingToken{}
	return nil
}

// mac is the HMAC of a token's nonce and expiry and the change. The patient
// is written after its length, so no two pairs of body and patient are read
// as one.
func (c *Confirmations) mac(body []byte, patient string) []byte {
	h := hmac.New(sha256.New, c.key)
	_, _ = h.Write(body)
	_, _ = h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(patient))))
	_, _ = h.Write([]byte(patient))
	return h.Sum(nil)
}

// now reads the clock.
func (c *Confirmations) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}
