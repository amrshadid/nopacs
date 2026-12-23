// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"crypto/tls"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/contexts"
	"github.com/amrshadid/nopacs/internal/cli/mcpgate"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/filelock"
	"github.com/amrshadid/nopacs/internal/secret"
)

// mcpListenFlags are the flags of "nopacs mcp --listen".
type mcpListenFlags struct {
	listen, tlsCert, tlsKey, publicURL, keyFile string
	origins, redirects                          []string
	allowUnmasked                               bool
	lookupBudget                                int
}

// mcpListenOnly names the flags that mean something only with --listen.
var mcpListenOnly = []string{"tls-cert", "tls-key", "public-url", "allow-origin", "gateway-key-file", "allow-unmasked", "redirect-uri", "lookup-budget"}

// gatewaySecretName is the file name of the gateway's own key in the
// directory of the contexts file, when --gateway-key-file is not given.
const gatewaySecretName = "mcp-gateway.key" //nolint:gosec // G101: a file's name, not a credential.

// addListenFlags adds the flags of the HTTP gateway to "nopacs mcp".
func addListenFlags(cmd *cobra.Command, f *mcpListenFlags) {
	fl := cmd.Flags()
	fl.StringVar(&f.listen, "listen", "", "serve MCP over HTTP at this HOST:PORT instead of standard input and output, for an assistant that connects from its provider's cloud; without --tls-cert only a loopback address such as 127.0.0.1:8765")
	fl.StringVar(&f.tlsCert, "tls-cert", "", "path of the PEM certificate (with its chain) the gateway serves HTTPS with; needs --tls-key")
	fl.StringVar(&f.tlsKey, "tls-key", "", "path of the PEM private key of --tls-cert")
	fl.StringVar(&f.publicURL, "public-url", "", "the address the assistants' providers reach the gateway at, such as https://mcp.example.org:8765, named in its sign-in documents (default: the --listen address, for a loopback one)")
	fl.StringArrayVar(&f.origins, "allow-origin", nil, "an Origin a browser-based client may send, such as https://app.example.org; repeat for more (requests without an Origin, as from a provider's servers, are not checked)")
	fl.StringVar(&f.keyFile, "gateway-key-file", "", "path of the gateway's own key, which seals its tokens (not a key of the archive); made, private to you, on first start (default: "+gatewaySecretName+" beside the contexts file); a new file signs every assistant out")
	fl.BoolVar(&f.allowUnmasked, "allow-unmasked", false, "also accept a key that is not masked, which can read original values and would hand them to the assistant's provider; refused by default")
	fl.IntVar(&f.lookupBudget, "lookup-budget", mcpgate.DefaultLookupBudget, "how many keys the archive may refuse in a minute before the gateway stops asking it and answers 429, half for keys it knows and half for new ones (2 to 1000); keep it below the archive's access.failure-limit, which blocks the gateway's address for everyone at twice that")
	fl.StringArrayVar(&f.redirects, "redirect-uri", nil, "the callback an assistant's provider sends a person back to after signing in, exactly as the provider publishes it, such as https://assistant.example.org/oauth/callback; repeat for more (default: none, so only a key sent as a bearer header works)")
}

// serveMCPHTTP runs the gateway until ctx ends: the same tools and
// resources as on standard input, over Streamable HTTP at /mcp, each request
// run as the key its bearer token holds.
func (a *app) serveMCPHTTP(ctx context.Context, cmd *cobra.Command, f *mcpListenFlags) error {
	host, _, err := net.SplitHostPort(f.listen)
	if err != nil {
		return fault.New(fault.Invalid, "--listen takes HOST:PORT, such as 127.0.0.1:8765")
	}
	if (f.tlsCert == "") != (f.tlsKey == "") {
		return fault.New(fault.Invalid, "give both --tls-cert and --tls-key, or neither")
	}
	haveCert := f.tlsCert != ""
	if !haveCert && !loopbackIP(host) {
		// The server's own rule: keys and tokens never cross the network in
		// clear text.
		return fault.New(fault.Invalid, "listening on "+f.listen+" without TLS is refused, since keys and tokens would cross the network in clear text; "+
			"give --tls-cert and --tls-key, or listen on a loopback address such as 127.0.0.1:8765")
	}
	if f.publicURL == "" && !loopbackIP(host) {
		return fault.New(fault.Invalid, "give --public-url, the https:// address the assistants' providers reach this gateway at")
	}
	var tlsCfg *tls.Config
	if haveCert {
		pair, err := tls.LoadX509KeyPair(f.tlsCert, f.tlsKey)
		if err != nil {
			return fault.Wrap(fault.Invalid, err, "the certificate in --tls-cert and --tls-key cannot be read: "+err.Error())
		}
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}}
	}
	cfg, named, err := a.clientConfig(cmd, true)
	if err != nil {
		return err
	}
	if cfg.DataDir != "" {
		return fault.New(fault.Invalid, "the gateway reaches the archive over the network with each assistant's key; give --server (or "+client.EnvServer+") or a context, not the local socket")
	}
	if f.lookupBudget < mcpgate.MinLookupBudget || f.lookupBudget > 1000 {
		return fault.New(fault.Invalid, "--lookup-budget takes a whole number from 2 to 1000")
	}
	probe, err := client.New(cfg)
	if err != nil {
		return named(err)
	}
	defer probe.Close()
	archive := probe.Target()
	// The lock is taken before the key file is read, so a gateway that
	// starts while a rotation runs (which holds the same lock) is refused,
	// rather than run on the keys of before it.
	keyPath, err := a.gatewayKeyPath(f.keyFile)
	if err != nil {
		return err
	}
	unlock, err := lockApprovals(approvalsPath(keyPath))
	if err != nil {
		return err
	}
	defer unlock()
	keys, _, err := a.gatewayKeys(keyPath)
	if err != nil {
		return err
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", f.listen)
	if err != nil {
		return fault.Wrap(fault.Unavailable, err, "cannot listen on "+f.listen+": "+err.Error())
	}
	public := f.publicURL
	if public == "" {
		scheme := "http"
		if haveCert {
			scheme = "https"
		}
		public = scheme + "://" + ln.Addr().String()
	}
	timeout := a.opts.timeout
	if timeout <= 0 {
		timeout = client.DefaultTimeout
	}
	callers := newMCPCallers(a, cmd.Root(), cfg, probe.HTTP())
	defer callers.closeAll()
	g, err := mcpgate.New(mcpgate.Config{
		PublicURL: public, Origins: f.origins, RedirectURIs: f.redirects,
		AllowUnmasked: f.allowUnmasked, Keys: keys, Resolve: callers.resolve, Archive: archive,
		Now: a.env.Now, Log: func(s string) { a.line("mcp: " + s) }, Wait: timeout,
		LookupBudget: f.lookupBudget, Store: approvalFile{path: approvalsPath(keyPath)},
	})
	if err != nil {
		_ = ln.Close()
		return err
	}
	srv := &http.Server{
		Handler:           g.Handler(),
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// Room for the wait for a slot and the call itself.
		WriteTimeout:   2*timeout + 15*time.Second,
		IdleTimeout:    2 * time.Minute,
		MaxHeaderBytes: 64 << 10,
		ErrorLog:       log.New(lineWriter{a}, "mcp: http: ", 0),
	}
	if len(f.redirects) == 0 {
		a.line("mcp: no --redirect-uri: nobody can sign in, and only a key sent as \"Authorization: Bearer\" works")
	}
	if f.allowUnmasked {
		a.line("mcp: --allow-unmasked: keys that are not masked are accepted, and what they read reaches the assistant's provider")
	}
	a.line("mcp: serving MCP at " + g.Endpoint() + " for the archive at " + archive + " (listening on " + ln.Addr().String() + ")")
	errc := make(chan error, 1)
	go func() {
		if tlsCfg != nil {
			errc <- srv.ServeTLS(ln, "", "")
			return
		}
		errc <- srv.Serve(ln)
	}()
	select {
	case <-ctx.Done():
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(stop)
		// Serve answers http.ErrServerClosed once Shutdown has begun.
		if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.line("mcp: the gateway stopped: " + err.Error())
		}
		a.line("mcp: stopped")
		return nil
	case err := <-errc:
		return fault.Wrap(fault.Unavailable, err, "mcp: the gateway stopped: "+err.Error())
	}
}

// gatewayKeys loads the gateway's secret, making it on first start: a file
// private to the person, in the format of the installation's key file,
// whose key seals the gateway's tokens and client ids with AES-256-GCM.
func (a *app) gatewayKeys(path string) (*secret.Keys, string, error) {
	path, err := a.gatewayKeyPath(path)
	if err != nil {
		return nil, "", err
	}
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		if err := secret.CreateKeyFile(path); err != nil {
			return nil, "", err
		}
		a.line("mcp: made the gateway's key file " + path + "; keep it private, and replace it to sign every assistant out")
	}
	keys, err := secret.LoadKeyFile(path)
	return keys, path, err
}

// gatewayKeyPath returns the path of the gateway's key file: path when
// given, else gatewaySecretName beside the contexts file, whose directory
// is made, private to the person, when it is this program's own.
func (a *app) gatewayKeyPath(path string) (string, error) {
	if path != "" {
		return path, nil
	}
	loc, err := contexts.Locate(a.env.Getenv)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(loc.Path)
	if loc.Own {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", fault.Wrap(fault.Internal, err, "cannot make the directory "+dir+" for the gateway's secret: "+err.Error())
		}
	}
	return filepath.Join(dir, gatewaySecretName), nil
}

// approvalsPath is the file of the table of approvals, beside the gateway's
// key file: its name with .approvals for .key.
func approvalsPath(keyPath string) string {
	return strings.TrimSuffix(keyPath, ".key") + ".approvals"
}

// lockApprovals takes the lock of a table of approvals for this process,
// so a second gateway on the same key file is refused: two would each save
// their own copy of the table, and one's copy would bring back an approval
// the other revoked.
func lockApprovals(path string) (func(), error) {
	lockPath := path + ".lock"
	f, held, err := filelock.Take(lockPath)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "cannot lock "+lockPath+": "+err.Error())
	}
	if held {
		msg := "another nopacs mcp --listen, or a nopacs mcp rotate-key, uses the table of approvals " + path
		if pid := filelock.Holder(lockPath); pid != "" {
			msg += " (process " + pid + ")"
		}
		return nil, fault.New(fault.Conflict, msg+"; stop the gateway or wait for the rotation to end, or give this one another --gateway-key-file (which signs its assistants in apart)")
	}
	filelock.Mark(f)
	return func() {
		_ = f.Truncate(0)
		_ = filelock.Release(f)
	}, nil
}

// approvalFile keeps the gateway's table of approvals in a file private to
// the person, replaced whole on each save (a new private file renamed over
// the old one), so a crash leaves the old table or the new one. The table
// is sealed by the gateway, and names keys only by digest.
type approvalFile struct{ path string }

// Load reads the file; nil when there is none yet.
func (f approvalFile) Load() ([]byte, error) {
	b, err := os.ReadFile(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// Save replaces the file with doc.
func (f approvalFile) Save(doc []byte) error {
	dir := filepath.Dir(f.path)
	tmp, err := secret.CreatePrivateTemp(dir, "."+filepath.Base(f.path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(doc); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, f.path); err != nil {
		return err
	}
	return syncDir(dir)
}

// syncDir makes a rename in dir durable: until the directory itself is
// synced, a crash can leave the old name pointing at the old file, and a
// revocation saved in the new one lost. Windows has no such sync (a
// directory cannot be opened as a file there), and its rename is
// journaled by the file system.
func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir) //nolint:gosec // G304: the directory of the gateway's own key file.
	if err != nil {
		return err
	}
	err = d.Sync()
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	return err
}

// loopbackIP reports whether host is a loopback address written as one. A
// name is not accepted, not even localhost: it resolves through files and
// servers this program does not control.
func loopbackIP(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// lineWriter writes the HTTP server's own error lines (a TLS handshake that
// failed, a client that sent a malformed request) as lines of standard
// error, cleaned.
type lineWriter struct{ a *app }

// Write writes p as one line.
func (w lineWriter) Write(p []byte) (int, error) {
	w.a.line(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}
