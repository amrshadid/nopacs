// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/mcpgate"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/mcp"
)

// Bounds of the gateway's cache of callers.
const (
	// mcpRecheck is how long the archive's answer about a key is trusted
	// before it is asked again: short, so a key revoked in the archive is
	// refused at the gateway within seconds even for what the gateway
	// answers alone (the tool list); every tool call reaches the archive,
	// which refuses a revoked key at once.
	mcpRecheck = 15 * time.Second
	// mcpIdle is how long a key's client and tools are kept unused: longer
	// than a confirm token lives, so a two-step change confirmed late still
	// finds the preview's token.
	mcpIdle = 10 * time.Minute
	// mcpMaxCallers bounds the keys held at once; the least recently used
	// is dropped past it.
	mcpMaxCallers = 256
)

// mcpCallers is the gateway's cache of what answers each key: a client of
// the API that sends the key, the protocol server with its tools over that
// client (and so its own confirm tokens), and the archive's last answer
// about the key. Entries are found by a SHA-256 of the key, so the map holds
// no key; the key itself is only inside the client, which must send it.
type mcpCallers struct {
	a    *app
	root *cobra.Command
	cfg  client.Config
	// build serializes the building of tools, which reads the command
	// tree.
	build   sync.Mutex
	mu      sync.Mutex
	entries map[[sha256.Size]byte]*mcpCaller
}

// mcpCaller is one key's entry.
type mcpCaller struct {
	c       *client.Client
	caller  mcpgate.Caller
	checked time.Time
	used    time.Time
}

// newMCPCallers makes an empty cache whose clients reach the archive as cfg
// says, each with its own key, all through the one HTTP client shared: a
// lookup of a key not yet known opens no connection or TLS handshake of its
// own, so a flood of them costs the archive no more than the gateway's
// requests.
func newMCPCallers(a *app, root *cobra.Command, cfg client.Config, shared *http.Client) *mcpCallers {
	cfg.HTTP = shared
	return &mcpCallers{a: a, root: root, cfg: cfg, entries: map[[sha256.Size]byte]*mcpCaller{}}
}

// resolve answers who a key is, asking the archive at most every
// mcpRecheck, and returns the server that answers its requests. A key the
// archive refuses is ErrKeyRefused. The gateway calls it only for a value
// with a key's shape, within its budget of refusals.
func (m *mcpCallers) resolve(ctx context.Context, key string) (mcpgate.Caller, error) {
	h := sha256.Sum256([]byte(key))
	now := m.a.env.Now()
	m.mu.Lock()
	m.sweepLocked(now)
	e := m.entries[h]
	if e != nil && now.Sub(e.checked) < mcpRecheck && !now.Before(e.checked) {
		e.used = now
		c := e.caller
		m.mu.Unlock()
		return c, nil
	}
	m.mu.Unlock()
	c := (*client.Client)(nil)
	if e != nil {
		c = e.c
	} else {
		cfg := m.cfg
		cfg.WithoutKey, cfg.KeyFile = false, ""
		// The key reaches the client as the key variable would; nothing
		// else of the environment is read.
		cfg.Getenv = func(name string) string {
			if name == client.EnvKey {
				return key
			}
			return ""
		}
		var err error
		// A client that cannot be made is this program's failure, not the
		// archive's answer about the key: it is answered as an archive that
		// cannot be reached, and drops nothing.
		if c, err = client.New(cfg); err != nil {
			return mcpgate.Caller{}, err
		}
	}
	res, err := client.Call(ctx, c, "who am i", func(ctx context.Context) (*v1.WhoAmIResponse, error) {
		return c.Access.WhoAmI(ctx, &v1.WhoAmIRequest{})
	})
	if err != nil {
		refused := fault.KindOf(err) == fault.Unauthenticated || fault.KindOf(err) == fault.Denied
		if refused {
			m.drop(h, e)
		}
		if e == nil {
			c.Close()
		}
		if refused {
			return mcpgate.Caller{}, fmt.Errorf("%w: %s", mcpgate.ErrKeyRefused, fault.Message(err))
		}
		return mcpgate.Caller{}, err
	}
	k := res.GetPrincipal().GetKey()
	if k == nil {
		// Only the local socket answers the local operator; a key sent over
		// the network is always a key.
		if e == nil {
			c.Close()
		}
		return mcpgate.Caller{}, fmt.Errorf("%w: the archive answered no key", mcpgate.ErrKeyRefused)
	}
	caller := mcpgate.Caller{KeyID: k.GetId(), Masked: k.GetMasked()}
	if t := k.GetExpireTime(); t != nil {
		caller.Expires = t.AsTime()
	}
	if e == nil {
		e = &mcpCaller{c: c}
		caller.Server = m.server(c, caller.KeyID)
	} else {
		caller.Server = e.caller.Server
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if have := m.entries[h]; have != nil && have != e {
		// Another request made the key's entry meanwhile: keep that one, so
		// one key has one set of confirm tokens.
		c.Close()
		e, caller.Server = have, have.caller.Server
	}
	e.caller, e.checked, e.used = caller, now, now
	m.entries[h] = e
	m.evictLocked()
	return caller, nil
}

// server builds the protocol server of a key: the tools over its client,
// logging under the key's id.
func (m *mcpCallers) server(c *client.Client, keyID string) *mcp.Server {
	m.build.Lock()
	defer m.build.Unlock()
	srv := m.a.mcpServer(c, m.root)
	srv.Log = func(s string) { m.a.line("mcp: key " + keyID + ": " + s) }
	return srv
}

// drop removes a key's entry and closes its client.
func (m *mcpCallers) drop(h [sha256.Size]byte, e *mcpCaller) {
	if e == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries[h] == e {
		delete(m.entries, h)
	}
	e.c.Close()
}

// sweepLocked drops the entries unused for mcpIdle. The caller holds m.mu.
func (m *mcpCallers) sweepLocked(now time.Time) {
	for h, e := range m.entries {
		if now.Sub(e.used) > mcpIdle {
			delete(m.entries, h)
			e.c.Close()
		}
	}
}

// evictLocked drops the least recently used entries past mcpMaxCallers.
// The caller holds m.mu.
func (m *mcpCallers) evictLocked() {
	for len(m.entries) > mcpMaxCallers {
		var oldest [sha256.Size]byte
		var at time.Time
		first := true
		for h, e := range m.entries {
			if first || e.used.Before(at) {
				oldest, at, first = h, e.used, false
			}
		}
		m.entries[oldest].c.Close()
		delete(m.entries, oldest)
	}
}

// closeAll closes every client, when the gateway stops.
func (m *mcpCallers) closeAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for h, e := range m.entries {
		e.c.Close()
		delete(m.entries, h)
	}
}
