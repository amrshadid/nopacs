// SPDX-License-Identifier: Apache-2.0

package mcpgate

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/mcp"
	"github.com/amrshadid/nopacs/internal/secret"
)

// The lifetimes of what the gateway issues.
const (
	// AccessTTL is how long an access token works: an hour, so a token
	// copied out of a provider's store is of use for little longer than
	// the key it holds stays unrevoked.
	AccessTTL = time.Hour
	// RefreshTTL is how long a refresh token works: 30 days, after which
	// a person approves again.
	RefreshTTL = 30 * 24 * time.Hour
	// CodeTTL is how long an authorization code may be exchanged: long
	// enough for the redirect and the client's token request, short enough
	// that a code read from a log is of no use (OAuth 2.1 4.1.2 asks for at
	// most ten minutes).
	CodeTTL = 60 * time.Second
)

// Defaults of the bounds, used when a field of Config is zero.
const (
	// DefaultMaxBody bounds a message posted to /mcp, the bound a line has
	// on standard input.
	DefaultMaxBody = mcp.DefaultMaxLine
	// DefaultMaxInFlight bounds the requests to /mcp that run at once,
	// across every key.
	DefaultMaxInFlight = 8
	// DefaultMaxQueued bounds the requests waiting or running; one more is
	// answered 503 at once.
	DefaultMaxQueued = 64
	// DefaultWait is how long a request waits for one of the running ones
	// to end before it is answered 503.
	DefaultWait = 60 * time.Second
	// DefaultMaxInFlightPerKey and DefaultMaxQueuedPerKey are one key's
	// share of the running and of the waiting requests, so one key cannot
	// take every slot from the others.
	DefaultMaxInFlightPerKey = 4
	DefaultMaxQueuedPerKey   = 16
)

// ErrKeyRefused is wrapped by an error of Config.Resolve when the archive
// refuses the key: unknown, expired, suspended or revoked. The caller is
// answered 401, as for a bad token.
var ErrKeyRefused = errors.New("the archive refuses the key")

// Caller is what answers the requests of one key.
type Caller struct {
	// Server serves the key's tools and resources.
	Server *mcp.Server
	// KeyID is the key's id, which logs and the approval page may show.
	KeyID string
	// Masked says the key is masked: never answered an original value.
	Masked bool
	// Expires is when the key stops working; zero when it does not expire.
	Expires time.Time
}

// Config is what a gateway needs.
type Config struct {
	// PublicURL is the address the providers reach the gateway at, such as
	// https://mcp.example.org:8443: https, or http for a loopback host.
	// The MCP endpoint is its /mcp and the issuer of its tokens is itself.
	PublicURL string
	// Origins are the values of the Origin header a request to /mcp may
	// carry, besides the gateway's own; a request without the header is not
	// checked, as a provider's servers send none.
	Origins []string
	// RedirectURIs are the redirect URIs a client may register, compared
	// exactly: each the callback an assistant's provider publishes for a
	// remote MCP server. None is built in, so the gateway sends a person's
	// approval only where its operator said; with none, nobody can sign in
	// and only a key sent as the bearer value works.
	RedirectURIs []string
	// AllowUnmasked lets a key that is not masked be used.
	AllowUnmasked bool
	// Keys seals the gateway's tokens and client ids.
	Keys *secret.Keys
	// Resolve checks a key with the archive and returns what answers its
	// requests, an error wrapping ErrKeyRefused when the archive refuses
	// the key, or another error when the archive could not be asked.
	Resolve func(ctx context.Context, key string) (Caller, error)
	// Archive names the archive on the approval page, such as its address.
	Archive string
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Log receives one line per refusal and approval; never a key, a token
	// or a code. Nil logs nothing.
	Log func(string)
	// MaxBody, MaxInFlight, MaxQueued and Wait bound the requests to /mcp
	// (the Default values when zero).
	MaxBody, MaxInFlight, MaxQueued int
	// Wait is how long a request waits for a slot.
	Wait time.Duration
	// MaxInFlightPerKey and MaxQueuedPerKey are one key's share of
	// MaxInFlight and MaxQueued (the Default values when zero).
	MaxInFlightPerKey, MaxQueuedPerKey int
	// LookupBudget is how many lookups of keys not yet known the archive
	// may refuse in a minute before the gateway stops asking it
	// (DefaultLookupBudget when zero); keep it below the archive's
	// access.failure-limit.
	LookupBudget int
	// Store keeps the table of approvals across restarts; nil keeps it in
	// memory only, so a restart signs every assistant out.
	Store Store
}

// Gateway is the HTTP handler of the MCP endpoint and of the authorization
// server.
type Gateway struct {
	cfg       Config
	base      string // the public URL without a trailing slash: the issuer
	resource  string // the MCP endpoint: the tokens' audience
	metadata  string // the protected resource metadata document's URL
	secure    bool
	origins   map[string]bool
	redirects map[string]bool
	csrfKey   []byte
	slots     chan struct{}
	queue     chan struct{}
	st        *state
	lk        *lookups
	sharesMu  sync.Mutex
	shares    map[string]*keyShare
}

// normalOrigin is an Origin value, or one given with --allow-origin, as
// normalBase writes it; a value that is no URL is kept as written, lower
// case, so it matches only itself.
func normalOrigin(o string) string {
	o = strings.TrimRight(o, "/")
	if u, err := url.Parse(o); err == nil && u.Host != "" {
		return normalBase(u)
	}
	return strings.ToLower(o)
}

// normalBase is a URL's scheme and host in lower case, without the
// scheme's default port, as a client writes the address in a resource
// parameter and a browser in an Origin (RFC 3986 6.2.3, RFC 6454 6.1).
func normalBase(u *url.URL) string {
	scheme, host := strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	if p := u.Port(); (scheme == "https" && p == "443") || (scheme == "http" && p == "80") {
		host = strings.TrimSuffix(host, ":"+p)
	}
	return scheme + "://" + host
}

// New checks a configuration and makes its gateway.
func New(cfg Config) (*Gateway, error) {
	u, err := url.Parse(cfg.PublicURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, fault.New(fault.Invalid, "the public URL must be an address such as https://mcp.example.org:8443, with no path, query or fragment")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && loopback(u.Hostname()):
	default:
		return nil, fault.New(fault.Invalid, "the public URL must start with https:// (http:// only for a loopback host), since tokens and keys cross it")
	}
	if cfg.Keys == nil || cfg.Resolve == nil {
		return nil, fault.New(fault.Internal, "mcpgate: a gateway needs its keys and a way to check a key")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.MaxBody <= 0 {
		cfg.MaxBody = DefaultMaxBody
	}
	if cfg.MaxInFlight <= 0 {
		cfg.MaxInFlight = DefaultMaxInFlight
	}
	if cfg.MaxQueued <= 0 {
		cfg.MaxQueued = DefaultMaxQueued
	}
	cfg.MaxQueued = max(cfg.MaxQueued, cfg.MaxInFlight)
	if cfg.Wait <= 0 {
		cfg.Wait = DefaultWait
	}
	if cfg.MaxInFlightPerKey <= 0 {
		cfg.MaxInFlightPerKey = DefaultMaxInFlightPerKey
	}
	if cfg.MaxQueuedPerKey <= 0 {
		cfg.MaxQueuedPerKey = DefaultMaxQueuedPerKey
	}
	cfg.MaxQueuedPerKey = max(cfg.MaxQueuedPerKey, cfg.MaxInFlightPerKey)
	if cfg.LookupBudget <= 0 {
		cfg.LookupBudget = DefaultLookupBudget
	}
	base := normalBase(u)
	g := &Gateway{
		cfg: cfg, base: base, resource: base + "/mcp",
		metadata:  base + "/.well-known/oauth-protected-resource",
		secure:    u.Scheme == "https",
		origins:   map[string]bool{base: true},
		redirects: map[string]bool{},
		csrfKey:   make([]byte, 32),
		slots:     make(chan struct{}, cfg.MaxInFlight),
		queue:     make(chan struct{}, cfg.MaxQueued),
		st:        newState(),
		lk:        newLookups(cfg.LookupBudget),
		shares:    map[string]*keyShare{},
	}
	if cfg.Store != nil {
		g.loadFamilies(cfg.Store)
	}
	for _, o := range cfg.Origins {
		g.origins[normalOrigin(o)] = true
	}
	for _, r := range cfg.RedirectURIs {
		if err := checkRedirect(r); err != nil {
			return nil, err
		}
		g.redirects[r] = true
	}
	// The CSRF key is drawn for this process: a restart costs a person
	// only a page they had open.
	if _, err := rand.Read(g.csrfKey); err != nil {
		return nil, fault.Wrap(fault.Internal, err, "mcpgate: no random key could be drawn")
	}
	return g, nil
}

// checkRedirect refuses a redirect URI a provider could not use safely: it
// must be absolute, https or a loopback http one (RFC 8252 7.3), with no
// fragment (OAuth 2.1 2.3).
func checkRedirect(r string) error {
	u, err := url.Parse(r)
	if err != nil || u.Host == "" || u.Fragment != "" || u.User != nil {
		return fault.New(fault.Invalid, fmt.Sprintf("the redirect URI %q is not an absolute URL without a fragment", clip(r)))
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback(u.Hostname())) {
		return fault.New(fault.Invalid, fmt.Sprintf("the redirect URI %q must use https (http only for a loopback host)", clip(r)))
	}
	return nil
}

// Endpoint is the URL of the MCP endpoint.
func (g *Gateway) Endpoint() string { return g.resource }

// Handler returns the handler of every route.
func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", g.serveMCP)
	// RFC 9728 3.1: the document of a resource with a path is found by
	// putting the well-known name before the path; the plain name is served
	// too, and the 401 challenge names it.
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", g.resourceMetadata)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", g.resourceMetadata)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", g.serverMetadata)
	mux.HandleFunc("POST /oauth/register", g.register)
	mux.HandleFunc("GET /oauth/authorize", g.authorize)
	mux.HandleFunc("POST /oauth/authorize", g.approve)
	mux.HandleFunc("POST /oauth/token", g.token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if err := g.st.retry(g.now()); err != nil {
			g.log("the table of approvals still cannot be saved; the approvals revoked since are refused in memory and the save is tried again")
		}
		mux.ServeHTTP(w, r)
	})
}

// resourceMetadata answers the protected resource metadata (RFC 9728 2):
// the resource is the MCP endpoint, and this gateway is its only
// authorization server.
func (g *Gateway) resourceMetadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 g.resource,
		"authorization_servers":    []string{g.base},
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "NoPACs medical imaging archive",
	})
}

// serverMetadata answers the authorization server metadata (RFC 8414 2):
// the code flow with PKCE S256 only, public clients only (no client
// secret is ever issued), dynamic registration, and the issuer in every
// authorization response (RFC 9207 3). Client ID metadata documents are
// not supported: they would make the gateway fetch addresses its callers
// name.
func (g *Gateway) serverMetadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         g.base,
		"authorization_endpoint":                         g.base + "/oauth/authorize",
		"token_endpoint":                                 g.base + "/oauth/token",
		"registration_endpoint":                          g.base + "/oauth/register",
		"response_types_supported":                       []string{"code"},
		"response_modes_supported":                       []string{"query"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"code_challenge_methods_supported":               []string{"S256"},
		"authorization_response_iss_parameter_supported": true,
		"client_id_metadata_document_supported":          false,
	})
}

// resourceOK says whether a resource parameter (RFC 8707 2) names this
// gateway: its MCP endpoint or its base, with scheme and host in any case
// and without a trailing slash.
func (g *Gateway) resourceOK(v string) bool {
	u, err := url.Parse(v)
	if err != nil || u.Fragment != "" || u.RawQuery != "" {
		return false
	}
	norm := normalBase(u) + strings.TrimRight(u.Path, "/")
	return norm == g.resource || norm == g.base
}

// writeJSON answers v as JSON.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// log writes one line to Config.Log.
func (g *Gateway) log(format string, args ...any) {
	if g.cfg.Log != nil {
		g.cfg.Log(fmt.Sprintf(format, args...))
	}
}

// now reads the clock.
func (g *Gateway) now() time.Time { return g.cfg.Now() }

// loopback reports whether a host is a loopback address or the name
// localhost.
func loopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// maxEcho bounds any text of a caller's that a page, an error or a log line
// repeats.
const maxEcho = 80

// clip cuts text of a caller's to maxEcho bytes on a rune boundary and drops
// control characters, so it can be shown or logged.
func clip(s string) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= maxEcho {
			b.WriteString("...")
			break
		}
		if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
