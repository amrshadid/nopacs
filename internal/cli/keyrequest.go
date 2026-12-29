// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/contexts"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/secret"
)

// pollFloor is the shortest time between two asks of the server where a
// request stands, the one the contract states: asking sooner is answered
// "slow_down".
const pollFloor = 5 * time.Second

// maxRequestHolder and maxRequestWhy are the contract's bounds on what the
// asker writes; the same words are refused here first, before a key file is
// written for a request the server would refuse.
const (
	maxRequestHolder = 256
	maxRequestWhy    = 500
)

// maxStatusFailures is how many asks in a row may fail with the server not
// answering before the wait ends: a restart of the server must not end a wait
// that lasts hours, and a server that stays away must not keep it forever.
const maxStatusFailures = 12

// requestStateWord is a request's state as a word, as the documents say it.
func requestStateWord(s v1.KeyRequestState) string {
	return strings.ToLower(strings.TrimPrefix(s.String(), "KEY_REQUEST_STATE_"))
}

// requestRole reads the role a person asks for: an admin is made by an admin,
// on purpose, so it is refused here before anything is sent.
func requestRole(s string) (v1.Role, error) {
	r, err := parseRole(s)
	if err != nil {
		return 0, err
	}
	if r == v1.Role_ROLE_ADMIN {
		return 0, fault.New(fault.Invalid, "--role admin cannot be asked for: an admin is made by an admin, on purpose; ask for reader, writer or operator")
	}
	if r == v1.Role_ROLE_UPLOADER {
		// The server refuses it too: an uploader's key is made by an admin
		// for a system, with the receivers that list it.
		return 0, fault.New(fault.Invalid, "--role uploader cannot be asked for: an admin makes an uploader's key and lists it on its receivers; ask for reader, writer or operator")
	}
	return r, nil
}

// nextPoll is the time to wait before the next ask: the server's interval, and
// five seconds more each time the server says to slow down (RFC 8628 3.5).
func nextPoll(current time.Duration, slowedDown bool) time.Duration {
	current = max(current, pollFloor)
	if slowedDown {
		return current + pollFloor
	}
	return current
}

// slowedDown reports whether an answer is the server's "slow_down".
func slowedDown(err error) bool {
	return fault.KindOf(err) == fault.Exhausted && strings.HasPrefix(fault.Message(err), "slow_down")
}

// pollPause is how long to wait before the next ask: the interval, or the
// short one a test sets.
func (a *app) pollPause(interval time.Duration) time.Duration {
	if a.env.KeyPollPause > 0 {
		return a.env.KeyPollPause
	}
	return interval
}

// keyRequestDoc is the JSON form of a key request as its asker sees it.
type keyRequestDoc struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	Tenant     string `json:"tenant"`
	Role       string `json:"role"`
	Masked     bool   `json:"masked"`
	Holder     string `json:"holder,omitempty"`
	Code       string `json:"code,omitempty"`
	ExpireTime string `json:"expireTime,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Context    string `json:"context"`
	KeyFile    string `json:"keyFile"`
}

// timeRFC3339 is a timestamp as --json writes it, empty for none.
func (a *app) timeRFC3339(ts *timestamppb.Timestamp) string {
	if ts == nil {
		return ""
	}
	return ts.AsTime().In(a.env.Location).Format(time.RFC3339)
}

// requestServer is the server a request is made to: --server, else the
// variable. A saved context is not used: the person has no key yet, and the
// context is what this command makes.
func (a *app) requestServer(cmd *cobra.Command) (string, error) {
	server := flagOrEnv(cmd.Flags().Changed("server"), a.opts.server, a.env.Getenv(client.EnvServer))
	if server == "" {
		return "", fault.New(fault.Invalid, "key request needs the server to ask: give --server URL (or set "+client.EnvServer+")")
	}
	if _, err := client.ParseServer(server); err != nil {
		return "", err
	}
	return server, nil
}

// requestConfig is how to reach a server for a key request: its authorities and
// the TLS client certificate of the person, if any; the key is added by the
// caller. A key of the environment is never read: a request is for a key the
// person does not hold yet.
func (a *app) requestConfig(cmd *cobra.Command, server string) client.Config {
	f := cmd.Flags()
	return client.Config{
		Server:     server,
		Getenv:     withoutKeyVariable(a.env.Getenv),
		Timeout:    a.opts.timeout,
		CAFile:     flagOrEnv(f.Changed("ca-file"), a.opts.caFile, a.env.Getenv(client.EnvCAFile)),
		ClientCert: flagOrEnv(f.Changed("tls-client-cert"), a.opts.clientCert, a.env.Getenv(client.EnvClientCert)),
		ClientKey:  flagOrEnv(f.Changed("tls-client-key"), a.opts.clientKey, a.env.Getenv(client.EnvClientKey)),
	}
}

// requestContextName is the name a request's context gets when --context does
// not give one: the server's host, which names where the key is for.
func requestContextName(server string) string {
	u, err := client.ParseServer(server)
	if err != nil {
		return "nopacs"
	}
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, u.Hostname())
	if contexts.ValidName(name) != nil || strings.HasPrefix(name, "nopacs_") {
		return "nopacs"
	}
	return name
}

// newKeyRequest builds "key request", which also holds "key request status".
func (a *app) newKeyRequest() *cobra.Command {
	var tenant, role, holder, why string
	var masked, noWait, replace bool
	cmd := &cobra.Command{
		Use:   "request --server URL --tenant NAME --role ROLE --holder TEXT [--why TEXT] [--masked] [--context NAME] [--no-wait] [--replace]",
		Short: "Ask for a key for yourself; an administrator approves it",
		Long: `Ask the server for a key of your own when you hold none. The server must have
turned requests on for the tenant (the installation's setting
key.request.tenants); ask its administrator if it answers that the key is
missing, unknown, expired or revoked.

This is what happens:
  1. This program makes the key's secret on this computer and sends the server
     only a fingerprint of it, never the secret. The administrator, the server
     and its logs never see the secret.
  2. It writes the key to the file NAME.key beside the contexts file, readable
     only by you, and saves a context NAME that is waiting for approval. The
     context is --context NAME, or the server's host name.
  3. It shows a code such as BCDF-GHJK. Tell the code to your administrator by
     phone or in a chat you trust, not in a ticket anyone can read: it ties the
     request to you, and the administrator types it to approve.
  4. Unless --no-wait, it waits, asking every 5 seconds, until the
     administrator decides. On approval the key works and the context is ready;
     on a refusal it shows the reason and removes the key file and the context;
     on expiry it says so and removes them too. Ctrl-C stops the waiting and
     leaves the request: "nopacs key request status" asks again later.

What you ask for is only a request: the administrator may give a lower role and
a shorter life, never a higher role. A key for an AI agent or another outside
service is asked with --masked: it is never answered an original patient value.
An admin cannot be asked for; an administrator makes one on purpose.

The key file is never replaced unasked: a file of that name that exists is
refused unless --replace is given. The related commands are "key requests",
"key approve" and "key refuse", which an installation administrator uses to
decide.`,
		Example: `  nopacs key request --server https://nopacs.example.org:8443 --tenant lab1 --role reader --holder "Alice Example" --why "reading the MR series of study 17"
  nopacs key request --server https://nopacs.example.org:8443 --tenant lab1 --role reader --holder "review agent" --masked --no-wait
  nopacs key request status`,
		Args: exactArgs(0),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			return a.runKeyRequest(ctx, cmd, keyRequestArgs{tenant: tenant, role: role, holder: holder, why: why, masked: masked, noWait: noWait, replace: replace})
		}),
	}
	cmd.Flags().StringVar(&tenant, "tenant", "", "the tenant the key is for (required)")
	cmd.Flags().StringVar(&role, "role", "", "the role asked: reader, writer or operator (required; what each allows: nopacs help roles)")
	cmd.Flags().StringVar(&holder, "holder", "", "who will hold the key, such as your name or the system's: at most 256 bytes (required)")
	cmd.Flags().StringVar(&why, "why", "", "why you want the key, for the administrator who decides: at most 500 bytes")
	cmd.Flags().BoolVar(&masked, "masked", false, "ask for a masked key, for an AI agent or another outside service: never answered an original value")
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "show the code and return; follow the request later with: nopacs key request status")
	cmd.Flags().BoolVar(&replace, "replace", false, "replace a context of the same name and the key file it keeps")
	_ = cmd.MarkFlagRequired("tenant")
	_ = cmd.MarkFlagRequired("role")
	_ = cmd.MarkFlagRequired("holder")
	cmd.AddCommand(a.newKeyRequestStatus())
	return cmd
}

// keyRequestArgs are the flags of "key request".
type keyRequestArgs struct {
	tenant, role, holder, why string
	masked, noWait, replace   bool
}

// runKeyRequest is "key request": it makes the secret, sends its fingerprint,
// keeps the key, and waits for the decision unless told not to.
func (a *app) runKeyRequest(ctx context.Context, cmd *cobra.Command, in keyRequestArgs) error {
	role, err := requestRole(in.role)
	if err != nil {
		return err
	}
	if strings.TrimSpace(in.holder) == "" || len(in.holder) > maxRequestHolder {
		return fault.New(fault.Invalid, "--holder says who will hold the key, in at most 256 bytes")
	}
	if len(in.why) > maxRequestWhy {
		return fault.New(fault.Invalid, "--why is at most 500 bytes")
	}
	server, err := a.requestServer(cmd)
	if err != nil {
		return err
	}
	name := a.opts.context
	if !cmd.Flags().Changed("context") {
		name = requestContextName(server)
	}
	if err := contexts.ValidName(name); err != nil {
		return err
	}
	loc, err := a.location()
	if err != nil {
		return err
	}
	file, err := contexts.Load(loc)
	if err != nil {
		return err
	}
	if err := file.Free(name, in.replace, loc.Path); err != nil {
		return err
	}
	keyPath := stdinKeyPath(loc, name)
	if _, err := checkKeyFileFree(keyPath, in.replace); err != nil {
		return err
	}

	// The secret is made here and never leaves: the server is sent its SHA-256.
	made, err := secret.MakeAPIKey()
	if err != nil {
		return err
	}
	_, sec, err := secret.ParseAPIKey(made.Key())
	if err != nil {
		return fault.Wrap(fault.Internal, err, "the key just made is not a key")
	}
	asker, err := client.New(withoutKey(a.requestConfig(cmd, server)))
	if err != nil {
		return err
	}
	defer asker.Close()
	res, err := call(ctx, asker, cmd, func(ctx context.Context) (*v1.RequestKeyResponse, error) {
		return asker.Access.RequestKey(ctx, &v1.RequestKeyRequest{
			Tenant: in.tenant, Role: role, Holder: in.holder, Masked: in.masked, Justification: in.why, Hash: made.Hash[:],
		})
	})
	if err != nil {
		return err
	}

	// The key is kept at once, before any waiting, so a closed terminal loses
	// nothing: the request is on the server and the key is in its file.
	key := secret.APIKeyPrefix + res.GetId() + "_" + sec
	staged, err := a.beginKey(keyPath, in.replace, key)
	if err != nil {
		return a.keyLost(res.GetId(), err)
	}
	defer staged.close()
	if err := staged.commit(); err != nil {
		return a.keyLost(res.GetId(), err)
	}
	cfg := a.requestConfig(cmd, server)
	pending := contexts.Context{Server: server, KeyFile: keyPath, Tenant: in.tenant, Pending: true,
		CAFile: cfg.CAFile, TLSClientCert: cfg.ClientCert, TLSClientKey: cfg.ClientKey}
	for _, p := range []*string{&pending.CAFile, &pending.TLSClientCert, &pending.TLSClientKey} {
		if *p, err = absPath(*p); err != nil {
			staged.rollback()
			return err
		}
	}
	if err := contexts.Validate(name, pending); err != nil {
		staged.rollback()
		return err
	}
	file.Put(name, pending)
	if err := file.Save(loc); err != nil {
		staged.rollback()
		return err
	}

	doc := keyRequestDoc{ID: res.GetId(), State: "pending", Tenant: in.tenant, Role: roleText(role), Masked: in.masked, Holder: in.holder,
		Code: res.GetCode(), ExpireTime: a.timeRFC3339(res.GetExpireTime()), Context: name, KeyFile: keyPath}
	a.showRequestMade(doc, res.GetExpireTime())
	if in.noWait {
		a.next("when the administrator has decided, nopacs key request status --context " + word(name) + " finishes it")
		return a.requestJSON(doc)
	}
	return a.waitAndFinish(ctx, cmd, name, loc, doc, nextPoll(res.GetPollInterval().AsDuration(), false))
}

// withoutKey returns cfg for a client that sends no key.
func withoutKey(cfg client.Config) client.Config {
	cfg.WithoutKey = true
	return cfg
}

// keyLost words the failure to keep the key after the server took the request:
// the request stays pending with a secret nobody holds, which an administrator
// refuses by its id.
func (a *app) keyLost(id string, err error) error {
	return fault.Wrap(fault.KindOf(err), err, fault.Message(err)+"; the server holds request "+output.Clean(id)+
		", whose key was not kept, so it can never be used: ask the administrator to refuse it, then ask again")
}

// showRequestMade tells the person what was made and what to do with the code.
// With --json the document is the answer and the code goes to standard error,
// so a person waiting still reads it.
func (a *app) showRequestMade(doc keyRequestDoc, expires *timestamppb.Timestamp) {
	if a.opts.json {
		a.line("key request " + doc.ID + " made; tell your administrator the code " + doc.Code + " (phone or a trusted chat); it expires " + a.timeRFC3339(expires))
		return
	}
	_ = a.write(func(w io.Writer) error {
		if err := output.Details(w, a.style(), []output.Pair{
			{Label: "Request", Value: doc.ID},
			{Label: "Code", Value: doc.Code},
			{Label: "Tenant", Value: doc.Tenant + ", role " + doc.Role},
			{Label: "Holder", Value: output.Clean(doc.Holder)},
			{Label: "Expires", Value: a.when(expires) + " if no one decides"},
			{Label: "Key file", Value: doc.KeyFile + " (readable only by you; it works once approved)"},
			{Label: "Context", Value: doc.Context + " (waiting for approval)"},
		}); err != nil {
			return err
		}
		_, err := fmt.Fprintf(w, "\nTell the code %s to your administrator by phone or in a chat you trust, with\nthe request id; they type it to approve. Nobody but you has the key's secret.\n", doc.Code)
		return err
	})
}

// requestJSON writes the document of a request with --json.
func (a *app) requestJSON(doc keyRequestDoc) error {
	if !a.opts.json {
		return nil
	}
	return a.write(func(w io.Writer) error { return output.JSONValue(w, doc) })
}

// askerClient makes the client a request is followed with: the key the person
// made, which the server knows once it is approved and only as a request until
// then.
func (a *app) askerClient(cmd *cobra.Command, c contexts.Context) (*client.Client, error) {
	cfg := a.requestConfig(cmd, c.Server)
	// The context's own files, as every command of a context uses them; flags
	// that name another server are not used here.
	cfg.CAFile, cfg.ClientCert, cfg.ClientKey = c.CAFile, c.TLSClientCert, c.TLSClientKey
	cfg.KeyFile = c.KeyFile
	return client.New(cfg)
}

// waitAndFinish follows the request until it is decided and finishes it.
func (a *app) waitAndFinish(ctx context.Context, cmd *cobra.Command, name string, loc contexts.Location, doc keyRequestDoc, interval time.Duration) error {
	_, _, c, err := a.named(name)
	if err != nil {
		return err
	}
	cl, err := a.askerClient(cmd, c)
	if err != nil {
		return err
	}
	defer cl.Close()
	a.line("waiting for an administrator to decide; asking every " + interval.String() + "; Ctrl-C stops waiting and the request stays")
	res, err := a.followRequest(ctx, cmd, cl, interval, true)
	if errors.Is(err, context.Canceled) {
		a.line("stopped waiting; the request is still pending; ask where it stands with: nopacs key request status --context " + name)
		return &exitError{exitSignal}
	}
	if err != nil {
		a.line("the request may still be pending; ask where it stands with: nopacs key request status --context " + name)
		return err
	}
	return a.finishRequest(ctx, cmd, cl, name, loc, doc, res)
}

// followRequest asks where a request stands, once or, with wait, until it is
// no longer pending. The server's "slow_down" widens the interval; a server
// that does not answer is tried again a few times.
func (a *app) followRequest(ctx context.Context, cmd *cobra.Command, cl *client.Client, interval time.Duration, wait bool) (*v1.KeyRequestStatusResponse, error) {
	failures := 0
	for {
		res, err := call(ctx, cl, cmd, func(ctx context.Context) (*v1.KeyRequestStatusResponse, error) {
			return cl.Access.KeyRequestStatus(ctx, &v1.KeyRequestStatusRequest{})
		})
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case err == nil:
			failures = 0
			interval = nextPoll(res.GetPollInterval().AsDuration(), false)
			if !wait || res.GetState() != v1.KeyRequestState_KEY_REQUEST_STATE_PENDING {
				return res, nil
			}
		case slowedDown(err):
			interval = nextPoll(interval, true)
		case fault.KindOf(err) == fault.Unavailable && wait && failures < maxStatusFailures:
			failures++
		default:
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(a.pollPause(interval)):
		}
	}
}

// finishRequest acts on a request that is no longer pending (or says that it
// still is): an approved request makes its context ready, a refused or expired
// one removes the key file and the context.
func (a *app) finishRequest(ctx context.Context, cmd *cobra.Command, cl *client.Client, name string, loc contexts.Location, doc keyRequestDoc, res *v1.KeyRequestStatusResponse) error {
	doc.State = requestStateWord(res.GetState())
	doc.Code, doc.Reason = res.GetCode(), output.Clean(res.GetReason())
	if res.GetTenant() != "" {
		doc.Tenant, doc.Role, doc.Masked = res.GetTenant(), roleText(res.GetRole()), res.GetMasked()
	}
	if res.GetExpireTime() != nil {
		doc.ExpireTime = a.timeRFC3339(res.GetExpireTime())
	}
	switch res.GetState() {
	case v1.KeyRequestState_KEY_REQUEST_STATE_APPROVED:
		return a.requestApproved(ctx, cmd, cl, name, loc, doc)
	case v1.KeyRequestState_KEY_REQUEST_STATE_REFUSED:
		a.dropRequest(name, loc)
		reason := doc.Reason
		if reason == "" {
			reason = "no reason was given"
		}
		return fault.New(fault.Denied, "the request was refused: "+reason+"; the key file and the context "+name+" were removed")
	case v1.KeyRequestState_KEY_REQUEST_STATE_EXPIRED:
		a.dropRequest(name, loc)
		return fault.New(fault.Precondition, "no one decided the request before it expired, or the server no longer knows it; the key file and the context "+name+" were removed; ask again with: nopacs key request")
	}
	return a.requestPending(doc)
}

// requestPending says where a request that is still pending stands.
func (a *app) requestPending(doc keyRequestDoc) error {
	if a.opts.json {
		return a.requestJSON(doc)
	}
	return a.write(func(w io.Writer) error {
		pairs := []output.Pair{
			{Label: "Request", Value: doc.ID},
			{Label: "State", Value: "pending: no administrator has decided yet"},
			{Label: "Code", Value: output.Dash(doc.Code)},
			{Label: "Tenant", Value: doc.Tenant + ", role " + doc.Role},
			{Label: "Expires", Value: output.Dash(a.rfcLocal(doc.ExpireTime)) + " if no one decides"},
			{Label: "Context", Value: doc.Context + " (waiting for approval)"},
		}
		if err := output.Details(w, a.style(), pairs); err != nil {
			return err
		}
		if doc.Code == "" {
			// The server answers no code for a request made before its key
			// file was rotated: no approval takes it, so waiting is in vain.
			_, err := fmt.Fprintf(w, "\nThe server's key file was rotated after this request was made, so its code ended and no\nadministrator can approve it. Remove it with: nopacs context remove %s\nthen ask again with: nopacs key request\n", shellQuote(doc.Context))
			return err
		}
		_, err := fmt.Fprintf(w, "\nTell the code %s to your administrator by phone or in a chat you trust; they type it to approve.\nFollow the request with: nopacs key request status --wait --context %s\n", doc.Code, shellQuote(doc.Context))
		return err
	})
}

// rfcLocal rewrites a --json time in the table's form; the text itself when it
// does not parse.
func (a *app) rfcLocal(s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return output.Moment(t, a.env.Location)
}

// requestApproved makes the context ready and shows what the key is.
func (a *app) requestApproved(ctx context.Context, cmd *cobra.Command, cl *client.Client, name string, loc contexts.Location, doc keyRequestDoc) error {
	file, err := contexts.Load(loc)
	if err != nil {
		return err
	}
	if c, ok := file.Contexts[name]; ok && c.Pending {
		c.Pending = false
		file.Put(name, c)
		if err := file.Save(loc); err != nil {
			return err
		}
	}
	who, werr := call(ctx, cl, cmd, func(ctx context.Context) (*v1.WhoAmIResponse, error) {
		return cl.Access.WhoAmI(ctx, &v1.WhoAmIRequest{})
	})
	if a.opts.json {
		return a.requestJSON(doc)
	}
	if werr != nil {
		a.line("approved, but asking who the key is failed: " + output.Clean(fault.Message(werr)))
	}
	err = a.write(func(w io.Writer) error {
		if _, err := fmt.Fprintf(w, "Approved: your key works now, as %s on tenant %s.\n", doc.Role, output.Clean(doc.Tenant)); err != nil {
			return err
		}
		if who == nil {
			return nil
		}
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
		return a.whoamiTable(w, who)
	})
	if err != nil {
		return err
	}
	if file.Current == name {
		a.next("nopacs whoami shows who you are; nopacs catalog patients " + word(doc.Tenant) + " lists what you may read")
	} else {
		a.next("nopacs whoami --context " + word(name) + " shows who you are; nopacs context use " + word(name) + " makes it the one commands use")
	}
	return nil
}

// dropRequest removes the key file and the context of a request that ended
// without a key, as long as the context is still the pending one this request
// made: a context the person has replaced since is left alone.
func (a *app) dropRequest(name string, loc contexts.Location) {
	file, err := contexts.Load(loc)
	if err != nil {
		a.line("could not remove the context " + name + ": " + output.Clean(fault.Message(err)))
		return
	}
	c, ok := file.Contexts[name]
	if !ok || !c.Pending {
		return
	}
	if err := os.Remove(c.KeyFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		a.line("could not remove the key file " + c.KeyFile + ": " + output.Clean(err.Error()))
	}
	file.Remove(name)
	if err := file.Save(loc); err != nil {
		a.line("could not remove the context " + name + ": " + output.Clean(fault.Message(err)))
	}
}

// pendingContext finds the context "key request status" follows: the one
// --context or the context variable names, else the current one when it is
// waiting, else the only one that is.
func (a *app) pendingContext(cmd *cobra.Command) (contexts.Location, string, contexts.Context, error) {
	loc, err := a.location()
	if err != nil {
		return loc, "", contexts.Context{}, err
	}
	file, err := contexts.Load(loc)
	if err != nil {
		return loc, "", contexts.Context{}, err
	}
	name, asked := "", false
	switch {
	case cmd.Flags().Changed("context"):
		name, asked = a.opts.context, true
	case a.env.Getenv(EnvContext) != "":
		name, asked = a.env.Getenv(EnvContext), true
	}
	if asked {
		c, ok := file.Contexts[name]
		if !ok {
			return loc, "", c, fault.New(fault.NotFound, "there is no context "+shown(name)+" in "+loc.Path)
		}
		if !c.Pending {
			return loc, "", c, fault.New(fault.Precondition, "context "+shown(name)+" is not waiting for a key request; nothing to follow")
		}
		return loc, name, c, nil
	}
	if c, ok := file.Contexts[file.Current]; ok && c.Pending {
		return loc, file.Current, c, nil
	}
	var waiting []string
	for _, n := range file.Names() {
		if file.Contexts[n].Pending {
			waiting = append(waiting, n)
		}
	}
	switch len(waiting) {
	case 0:
		return loc, "", contexts.Context{}, fault.New(fault.NotFound, "no context is waiting for a key request in "+loc.Path+"; ask for a key with: nopacs key request")
	case 1:
		return loc, waiting[0], file.Contexts[waiting[0]], nil
	}
	return loc, "", contexts.Context{}, fault.New(fault.Invalid, "several contexts are waiting ("+strings.Join(waiting, ", ")+"): name one with --context")
}

// newKeyRequestStatus builds "key request status".
func (a *app) newKeyRequestStatus() *cobra.Command {
	var wait bool
	cmd := &cobra.Command{
		Use:   "status [--wait] [--context NAME]",
		Short: "Ask where your key request stands, and finish it when it is decided",
		Long: `Ask the server where a key request made on this computer stands. It follows the
context a "key request" left waiting: --context NAME, else the current
context when it is waiting, else the only context that is.

While the request is pending it shows the code again, so you can tell it to
your administrator if you lost it, and when the request expires. When an
administrator has approved it, the context is made ready and the command shows
who the key is and what it may do. When it was refused, it shows the reason
and removes the key file and the context; when it expired, it says so and
removes them too: ask again with "nopacs key request".

--wait keeps asking, every 5 seconds, until the request is decided, as
"key request" does without --no-wait. The only call this context makes is this
one: any other command refuses a waiting context, because a key the server
does not know yet would count as a failed call of this computer.`,
		Example: `  nopacs key request status
  nopacs key request status --wait --context nopacs.example.org`,
		Args: exactArgs(0),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			loc, name, c, err := a.pendingContext(cmd)
			if err != nil {
				return err
			}
			key, err := client.ReadKey(c.KeyFile, a.env.Getenv)
			if err != nil {
				return err
			}
			id, _, err := secret.ParseAPIKey(key)
			if err != nil {
				return fault.New(fault.Invalid, "the key file "+filepath.Clean(c.KeyFile)+" does not hold a key made by key request")
			}
			cl, err := a.askerClient(cmd, c)
			if err != nil {
				return err
			}
			defer cl.Close()
			doc := keyRequestDoc{ID: id, State: "pending", Tenant: c.Tenant, Context: name, KeyFile: c.KeyFile}
			res, err := a.followRequest(ctx, cmd, cl, pollFloor, wait)
			if errors.Is(err, context.Canceled) {
				a.line("stopped waiting; the request is still pending")
				return &exitError{exitSignal}
			}
			if err != nil {
				return err
			}
			return a.finishRequest(ctx, cmd, cl, name, loc, doc, res)
		}),
	}
	cmd.Flags().BoolVar(&wait, "wait", false, "keep asking until the request is decided")
	return cmd
}
