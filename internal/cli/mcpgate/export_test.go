// SPDX-License-Identifier: Apache-2.0

package mcpgate

import (
	"context"
	"errors"
	"net/http"
)

// FamilyCount is how many approvals the gateway holds.
func (g *Gateway) FamilyCount() int {
	g.st.mu.Lock()
	defer g.st.mu.Unlock()
	return len(g.st.families)
}

// FillFamilies records n approvals, each of its own key, as n people
// signing in would.
func (g *Gateway) FillFamilies(n int) error {
	for range n {
		if err := g.st.startFamily(randomID(), keyDigest(randomID()), g.now().Add(RefreshTTL), g.now()); err != nil {
			return err
		}
	}
	return nil
}

// Lookup asks about a key as a request from addr would; it answers the
// seconds to wait when throttled, and the error otherwise.
func (g *Gateway) Lookup(key, addr string) (int, error) {
	_, err := g.lookup(context.Background(), key, addr, false)
	var t *errThrottled
	if errors.As(err, &t) {
		return t.seconds(), err
	}
	return 0, err
}

// EnterShare counts a request of a key in its share, as /mcp does, and
// says whether the share took it.
func (g *Gateway) EnterShare(keyID string) bool {
	_, ok := g.enterShare(keyID)
	return ok
}

// RunSlots is a key's running slots.
func (g *Gateway) RunSlots(keyID string) int {
	g.sharesMu.Lock()
	defer g.sharesMu.Unlock()
	if s := g.shares[keyID]; s != nil {
		return cap(s.run)
	}
	return 0
}

// The bounds, for tests that fill them.
const (
	MaxFamilies       = maxFamilies
	MaxFamiliesPerKey = maxFamiliesPerKey
	MaxCodesPerKey    = maxCodesPerKey
	KnownTTL          = knownTTL
)

// ClientAddress is what a request from remote (host:port) counts as in
// the budget's shares.
func ClientAddress(remote string) string { return clientAddress(&http.Request{RemoteAddr: remote}) }
