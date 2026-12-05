// SPDX-License-Identifier: Apache-2.0

package mcpgate

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/secret"
)

// The archive counts the requests it refuses for their key per address,
// and past twice its access.failure-limit in access.failure-window (10 in a
// minute by default) it blocks the address for access.block-time. Every
// request of the gateway comes from the gateway's one address, so refusals
// earned by anyone's bad value would block every key and token it serves.
// The gateway therefore asks the archive about a value only when it could be
// a key, remembers a value refused, drops every approval of a key the
// archive refused, and spends at most a budget of refused lookups a minute,
// below the archive's limit. The budget is split in two pools: one for keys
// not yet known, which anyone can send, and one for keys this gateway knows
// (a token it issued, or a key that worked within the hour), which only
// their holders can send; so a flood of unknown keys holds off new
// sign-ins, never the assistants already connected.
const (
	// DefaultLookupBudget is how many lookups the archive may refuse in a
	// minute, across the gateway and both pools: below the archive's
	// default limit of 10 before it slows an address, and of 20 before it
	// blocks it.
	DefaultLookupBudget = 8
	// MinLookupBudget is the least budget: one refusal a minute for each
	// pool.
	MinLookupBudget = 2
	// lookupWindow is the window the budget counts in.
	lookupWindow = time.Minute
	// refusedTTL is how long a value the archive refused is refused at the
	// gateway without asking again.
	refusedTTL = time.Minute
	// revokedAfter is how long a key's refusals must go on, with no
	// success between them, before its approvals are dropped. The archive
	// answers a revoked key, a refused network and a blocked address the
	// same way, on purpose (a caller learns nothing of which keys exist),
	// so one refusal may be a network rule set wrong for a moment, or
	// another client on the gateway's address getting it blocked; dropping
	// then would sign every assistant out for good. A key refused for ten
	// minutes is taken as revoked. Until then its tokens are refused here
	// while the refusal is remembered (refusedTTL), and work again once the
	// archive accepts the key.
	revokedAfter = 10 * time.Minute
	// refusalMemory is how long a first refusal is remembered without a
	// second: past it a refusal starts the count again.
	refusalMemory = 24 * time.Hour
	// knownTTL is how long a key the archive accepted counts as known:
	// its later lookups spend no budget and are never throttled.
	knownTTL = time.Hour
	// maxPending bounds the lookups of each pool running at once.
	maxPending = 4
	// maxRemembered bounds each table of digests and of addresses.
	maxRemembered = 4096
)

// errThrottled refuses a lookup the budget does not allow; after says
// when one may be tried again.
type errThrottled struct{ after time.Duration }

// Error says so.
func (e *errThrottled) Error() string {
	return fmt.Sprintf("too many keys were refused lately; try again in %d seconds", e.seconds())
}

// seconds is after in whole seconds, at least one, for Retry-After.
func (e *errThrottled) seconds() int {
	return max(1, int((e.after+time.Second-1)/time.Second))
}

// lookups is the gateway's guard of the archive's refusals.
type lookups struct {
	mu sync.Mutex
	// unknown and known are the two pools of the budget.
	unknown, known pool
	// perAddress bounds the refusals of unknown keys from one client
	// address in the window.
	perAddress int
	// addresses are the refusals and running lookups by client address.
	addresses map[string]*addressUse
	// bad are the values refused lately, by digest, until when.
	bad map[[sha256.Size]byte]time.Time
	// good are the keys accepted lately, by digest, until when.
	good map[[sha256.Size]byte]time.Time
	// first are the keys refused since their last success, by digest,
	// with the time of the first refusal.
	first map[[sha256.Size]byte]time.Time
}

// pool is one part of the budget: the refusals in the window, and the
// lookups running, each of which holds a place so lookups at once cannot
// overshoot it.
type pool struct {
	budget  int
	refused []time.Time
	pending int
}

// reserve takes a place in the pool, or says when one may be tried.
func (p *pool) reserve(now time.Time) error {
	p.refused = recent(p.refused, now)
	if p.pending >= maxPending {
		return &errThrottled{after: time.Second}
	}
	if len(p.refused)+p.pending >= p.budget {
		return &errThrottled{after: wait(p.refused, now)}
	}
	p.pending++
	return nil
}

// addressUse is one client address's share of the budget.
type addressUse struct {
	refused []time.Time
	pending int
}

// newLookups makes a guard with a budget a minute: half of it for known
// keys, the rest for unknown ones, of which one client address may spend
// half.
func newLookups(budget int) *lookups {
	budget = max(budget, MinLookupBudget)
	known := budget / 2
	return &lookups{
		known: pool{budget: known}, unknown: pool{budget: budget - known},
		perAddress: max(1, (budget-known)/2),
		addresses:  map[string]*addressUse{},
		bad:        map[[sha256.Size]byte]time.Time{},
		good:       map[[sha256.Size]byte]time.Time{},
		first:      map[[sha256.Size]byte]time.Time{},
	}
}

// clientAddress is the address a request comes from, for its share of the
// budget: an IPv6 address by its /64, as the archive counts it, since one
// host is usually given a whole /64 and could otherwise take a share from
// each of its addresses.
func clientAddress(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	ip = ip.Unmap()
	if ip.Is6() {
		if p, err := ip.Prefix(64); err == nil {
			return p.String()
		}
	}
	return ip.String()
}

// lookup asks the archive who a key is, guarded: a value with no key's
// shape is refused here; a value refused lately is refused again without
// asking; a key accepted lately, or one a token of this gateway holds
// (vouched: only a person's approval made it), is asked about within the
// pool of known keys; any other within the pool of unknown keys and the
// address's share. Past its pool a lookup is errThrottled and the archive
// is not asked. Only a refusal spends a pool; a key the archive accepts
// costs nothing. A key the archive has refused for revokedAfter, with no
// success between, has every approval made with it dropped.
func (g *Gateway) lookup(ctx context.Context, key, addr string, vouched bool) (Caller, error) {
	if _, _, err := secret.ParseAPIKey(key); err != nil {
		return Caller{}, fmt.Errorf("%w: the value is not a key of the archive", ErrKeyRefused)
	}
	l, d, now := g.lk, sha256.Sum256([]byte(key)), g.now()
	l.mu.Lock()
	if until, ok := l.bad[d]; ok && now.Before(until) {
		l.mu.Unlock()
		return Caller{}, fmt.Errorf("%w: refused by the archive within the last minute", ErrKeyRefused)
	}
	until, ok := l.good[d]
	known := vouched || (ok && now.Before(until))
	p := &l.unknown
	if known {
		p = &l.known
	}
	if err := l.reserveLocked(p, known, addr, now); err != nil {
		l.mu.Unlock()
		return Caller{}, err
	}
	l.mu.Unlock()

	c, err := g.cfg.Resolve(ctx, key)
	now = g.now()

	l.mu.Lock()
	p.pending--
	a := l.addresses[addr]
	if a != nil && !known {
		a.pending--
	}
	refused := errors.Is(err, ErrKeyRefused)
	switch {
	case refused:
		// Only a lookup the address chose spends its share: a token's key
		// revoked since is no fault of the address that sent it.
		p.refused = append(p.refused, now)
		if a != nil && !known {
			a.refused = append(a.refused, now)
		}
		delete(l.good, d)
		remember(l.bad, d, now.Add(refusedTTL), now)
	case err == nil:
		delete(l.bad, d)
		delete(l.first, d)
		remember(l.good, d, now.Add(knownTTL), now)
	}
	revoked := refused && l.revokedLocked(d, now)
	l.mu.Unlock()
	if revoked {
		if n := g.st.dropKey(keyDigest(key)); n > 0 {
			g.log("dropped %d approval(s) of a key the archive has refused for %s; their tokens are refused here from now on", n, revokedAfter)
		}
	}
	return c, err
}

// revokedLocked records a refusal of a key and says whether its refusals
// now span revokedAfter: the first is recorded (in a bounded table, whose
// entries older than refusalMemory make room; past the bound a refusal is
// not recorded, which only delays a drop), and one at least revokedAfter
// later answers true and forgets it. The caller holds l.mu.
func (l *lookups) revokedLocked(d [sha256.Size]byte, now time.Time) bool {
	first, ok := l.first[d]
	if ok && now.Sub(first) >= refusalMemory {
		ok = false
	}
	if !ok {
		remember(l.first, d, now, now.Add(-refusalMemory))
		return false
	}
	if now.Sub(first) < revokedAfter {
		return false
	}
	delete(l.first, d)
	return true
}

// reserveLocked takes a place in a pool for a lookup, and for a key not
// yet known in its address's share too, or says when one may be tried. The
// caller holds l.mu.
func (l *lookups) reserveLocked(p *pool, known bool, addr string, now time.Time) error {
	var a *addressUse
	if !known {
		if a = l.address(addr, now); a == nil {
			return &errThrottled{after: lookupWindow}
		}
		a.refused = recent(a.refused, now)
		if len(a.refused)+a.pending >= l.perAddress {
			return &errThrottled{after: wait(a.refused, now)}
		}
	}
	if err := p.reserve(now); err != nil {
		return err
	}
	if a != nil {
		a.pending++
	}
	return nil
}

// address returns an address's share, making it; nil when the table is
// full of addresses still counting, which is then refused as busy. The
// caller holds l.mu.
func (l *lookups) address(addr string, now time.Time) *addressUse {
	if a := l.addresses[addr]; a != nil {
		return a
	}
	if len(l.addresses) >= maxRemembered {
		for k, a := range l.addresses {
			if a.refused = recent(a.refused, now); a.pending == 0 && len(a.refused) == 0 {
				delete(l.addresses, k)
			}
		}
		if len(l.addresses) >= maxRemembered {
			return nil
		}
	}
	a := &addressUse{}
	l.addresses[addr] = a
	return a
}

// recent keeps the times within the window.
func recent(times []time.Time, now time.Time) []time.Time {
	i := 0
	for i < len(times) && now.Sub(times[i]) >= lookupWindow {
		i++
	}
	return times[i:]
}

// wait is how long until the oldest time leaves the window.
func wait(times []time.Time, now time.Time) time.Duration {
	if len(times) == 0 {
		return time.Second
	}
	return max(time.Second, lookupWindow-now.Sub(times[0]))
}

// remember keeps a digest until a time, in a bounded table: the expired
// are dropped first, and past the bound nothing more is kept (a value not
// remembered is only asked about again, within the budget).
func remember(m map[[sha256.Size]byte]time.Time, d [sha256.Size]byte, until, now time.Time) {
	if len(m) >= maxRemembered {
		for k, u := range m {
			if !now.Before(u) {
				delete(m, k)
			}
		}
		if len(m) >= maxRemembered {
			return
		}
	}
	m[d] = until
}
