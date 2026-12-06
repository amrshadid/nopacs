// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"path/filepath"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/contexts"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// contextDoc is the JSON form of one context. It holds paths only, as the
// file does.
type contextDoc struct {
	Name          string `json:"name"`
	Current       bool   `json:"current"`
	Server        string `json:"server"`
	CAFile        string `json:"caFile"`
	TLSClientCert string `json:"tlsClientCert"`
	TLSClientKey  string `json:"tlsClientKey"`
	KeyFile       string `json:"keyFile"`
	Tenant        string `json:"tenant"`
	Pending       bool   `json:"pending,omitempty"`
}

// docOf makes the document of a context.
func docOf(name string, c contexts.Context, current bool) contextDoc {
	return contextDoc{Name: name, Current: current, Server: c.Server, CAFile: c.CAFile,
		TLSClientCert: c.TLSClientCert, TLSClientKey: c.TLSClientKey, KeyFile: c.KeyFile, Tenant: c.Tenant, Pending: c.Pending}
}

// newContext builds the context noun.
func (a *app) newContext() *cobra.Command {
	return group("context", "Name the servers and keys this machine uses: add, list, show, use, remove",
		`A context is a name for one way to reach one installation: the server's
address, the files that reach it over TLS, the file that holds a key, and
optionally a default tenant. It is kept in a file only you can read
($XDG_CONFIG_HOME/nopacs/contexts.json, ~/.config/nopacs/contexts.json when that is
unset, %AppData%\nopacs\contexts.json on Windows, or the file named by
NOPACS_CONFIG). The file holds paths, never a key.

A command uses --context NAME, else NOPACS_CONTEXT, else the current context of
the file, which "context use" sets. --server, --data-dir, --key-file, --ca-file,
--tls-client-cert and --tls-client-key, and the variables NOPACS_SERVER,
NOPACS_DATA_DIR, NOPACS_KEY, NOPACS_CA_FILE, NOPACS_TLS_CLIENT_CERT and
NOPACS_TLS_CLIENT_KEY, win over what a context holds. A context's key, authorities and
certificate are used only for the context's own server, never sent to another.
A context's default tenant stands in for the tenant a command would otherwise
need or lack, and the command says which one on standard error ("using tenant
lab1 from context prod"):
  - where --tenant is optional (setting get, set, unset and list, audit list,
    verify, checkpoints and export) it fills --tenant when the flag is not given;
    --installation says the installation instead, and --tenant "" is refused;
  - where the tenant is the first argument (storage list <tenant>, job show
    <tenant> <id>, tenant show <name>) it is filled when the arguments given are
    one short of what the command needs, so "nopacs storage show main" means
    "storage show <default tenant> main". A command whose one argument could be
    the tenant or its next argument (catalog studies <tenant> [<patient>],
    search) takes it as the tenant, as ever, and needs the tenant named;
  - a command that removes something or changes archived data never takes it:
    the verbs remove, delete, delete-batch, purge, cancel, discard, reject,
    detach, rebuild, dispose, switch, edit, move, merge, relabel, replace, undo,
    allow, rerun and release, and any command with --yes or --confirm (a
    transfer included) need the tenant named.
A tenant named on the command line always wins.

"context list --check" asks every context's server whether it is up and who its
key is, and shows the answers (see its help).`,
		a.newContextAdd(), a.newContextList(), a.newContextShow(), a.newContextUse(), a.newContextRemove())
}

// absPath makes a path absolute so a context works from any directory; an
// empty path stays empty.
func absPath(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fault.Wrap(fault.Invalid, err, "cannot use the path "+p)
	}
	return abs, nil
}

// location finds the file of contexts for this run.
func (a *app) location() (contexts.Location, error) { return contexts.Locate(a.env.Getenv) }

// newContextAdd builds "context add".
func (a *app) newContextAdd() *cobra.Command {
	var tenant string
	var replace, keyStdin bool
	cmd := &cobra.Command{
		Use:   "add <name> --server URL (--key-file PATH | --key-stdin) [--ca-file PATH] [--tls-client-cert PATH --tls-client-key PATH] [--tenant NAME] [--replace]",
		Short: "Save a context after checking its key against the server",
		Long: `Save a context. The key in --key-file is first sent to --server with a WhoAmI
call, and the context is saved only if the server accepts it; the answer, who the
key is and what it is granted, is printed. Only the key file's path is saved,
never the key. A key given as text, where a file is awkward to make (a
PowerShell prompt, a shell's "read -rs"), is piped in with --key-stdin: it is
kept, once the server accepts it, in a file NAME.key with mode 0600 beside the
contexts file, and that file's path is what the context holds; a file of that
name that exists is refused unless --replace is given. On a terminal the key is
asked for with its characters not shown. The key is never shown. The first
context saved becomes the current one. A name that is taken is refused unless
--replace is given. The flags are the ones every command
takes, and only the flags are used here, not the environment, so what is checked
is what is saved.`,
		Example: `  nopacs context add prod --server https://nopacs.example.org:8443 --key-file ~/.nopacs/prod.key --ca-file ~/.nopacs/ca.pem
  nopacs context add lab1 --server https://nopacs.example.org:8443 --key-file ~/.nopacs/lab1.key --tenant lab1
  read -rs KEY && printf '%s\n' "$KEY" | nopacs context add prod --server https://nopacs.example.org:8443 --key-stdin`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			name := args[0]
			if err := contexts.ValidName(name); err != nil {
				return err
			}
			if a.opts.server == "" || (a.opts.keyFile == "" && !keyStdin) {
				return fault.New(fault.Invalid, "a context needs --server and --key-file (or --key-stdin)")
			}
			if keyStdin && a.opts.keyFile != "" {
				return fault.New(fault.Invalid, "give the key as --key-file or as --key-stdin, not both")
			}
			if _, err := client.ParseServer(a.opts.server); err != nil {
				return err
			}
			loc, err := a.location()
			if err != nil {
				return err
			}
			c := contexts.Context{Server: a.opts.server, Tenant: tenant}
			keySrc := a.opts.keyFile
			if keyStdin {
				// The key read from standard input is kept in a file of its own
				// beside the contexts file, which holds paths only.
				keySrc = stdinKeyPath(loc, name)
			}
			for _, p := range []struct {
				dst *string
				src string
			}{{&c.KeyFile, keySrc}, {&c.CAFile, a.opts.caFile}, {&c.TLSClientCert, a.opts.clientCert}, {&c.TLSClientKey, a.opts.clientKey}} {
				if *p.dst, err = absPath(p.src); err != nil {
					return err
				}
			}
			if err := contexts.Validate(name, c); err != nil {
				return err
			}
			file, err := contexts.Load(loc)
			if err != nil {
				return err
			}
			if err := file.Free(name, replace, loc.Path); err != nil {
				return err
			}
			checkKeyFile := c.KeyFile
			var sk *stdinKey
			if keyStdin {
				if sk, err = a.beginStdinKey(c.KeyFile, replace); err != nil {
					return err
				}
				// Gone after the key is moved into place, or when the key is
				// refused or the run is ended: no copy of it stays under
				// another name.
				defer sk.close()
				checkKeyFile = sk.path()
			}
			cl, err := client.New(client.Config{
				Server: c.Server, KeyFile: checkKeyFile, CAFile: c.CAFile, ClientCert: c.TLSClientCert, ClientKey: c.TLSClientKey,
				Getenv: a.env.Getenv, Timeout: a.opts.timeout,
			})
			if err != nil {
				return err
			}
			defer cl.Close()
			res, err := call(ctx, cl, cmd, func(ctx context.Context) (*v1.WhoAmIResponse, error) {
				return cl.Access.WhoAmI(ctx, &v1.WhoAmIRequest{})
			})
			if err != nil {
				// The error's own line says what the server answered; this one
				// says what it means for the context.
				a.line("context add: the key file of context " + name + " does not work with " + c.Server + ", so nothing was saved")
				return err
			}
			a.warnVersion(res, name)
			if sk != nil {
				if err := sk.commit(); err != nil {
					return err
				}
			}
			current := file.Put(name, c)
			if err := file.Save(loc); err != nil {
				if sk != nil {
					sk.rollback()
				}
				return err
			}
			if a.opts.json {
				raw, err := protojson.MarshalOptions{EmitUnpopulated: true}.Marshal(res.GetPrincipal())
				if err != nil {
					return fault.Wrap(fault.Internal, err, "encoding the answer: "+err.Error())
				}
				return a.write(func(w io.Writer) error {
					return output.JSONValue(w, struct {
						contextDoc
						File      string  `json:"file"`
						Principal rawJSON `json:"principal"`
					}{docOf(name, c, current), loc.Path, rawJSON(raw)})
				})
			}
			return a.write(func(w io.Writer) error {
				if err := a.contextTable(w, name, c, current, loc.Path); err != nil {
					return err
				}
				if _, err := fmt.Fprintln(w); err != nil {
					return err
				}
				return a.whoamiTable(w, res)
			})
		}),
	}
	cmd.Flags().StringVar(&tenant, "tenant", "", "the tenant to act on where a command's tenant is optional")
	cmd.Flags().BoolVar(&replace, "replace", false, "replace a context of the same name")
	cmd.Flags().BoolVar(&keyStdin, "key-stdin", false, "read the key from standard input, up to its end, instead of --key-file: it is kept in NAME.key beside the contexts file, readable only by you")
	return cmd
}

// rawJSON is JSON already encoded, kept as it is.
type rawJSON []byte

// MarshalJSON returns the encoded document unchanged.
func (r rawJSON) MarshalJSON() ([]byte, error) { return r, nil }

// contextTable writes the details of one context.
func (a *app) contextTable(w io.Writer, name string, c contexts.Context, current bool, path string) error {
	none := func(s string) string {
		if s == "" {
			return "-"
		}
		return s
	}
	cur := "no"
	if current {
		cur = "yes"
	}
	pairs := []output.Pair{
		{Label: "Context", Value: name},
		{Label: "Current", Value: cur},
		{Label: "Server", Value: c.Server},
		{Label: "Key file", Value: c.KeyFile},
		{Label: "CA file", Value: none(c.CAFile)},
		{Label: "Client certificate", Value: none(c.TLSClientCert)},
		{Label: "Client key", Value: none(c.TLSClientKey)},
		{Label: "Tenant", Value: none(c.Tenant)},
		{Label: "File", Value: path},
	}
	if c.Pending {
		pairs = append(pairs, output.Pair{Label: "Pending", Value: "yes: the key was asked for and no administrator has decided; nopacs key request status --context " + name})
	}
	return output.Details(w, a.style(), pairs)
}

// newContextList builds "context list".
func (a *app) newContextList() *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:   "list [--check]",
		Short: "List the contexts, the current one marked",
		Long: `List the contexts in the file, with the current one marked "*". Without --check
it reads only the file and does not contact any server.

With --check it asks every context's server, up to 8 at a time, each for at
most 5 seconds in all (or --timeout; one deadline shared by both questions),
first whether it serves (the health service, which takes no key and no client
certificate and is sent none), then who the key is (WhoAmI). Each context
shows one state in the STATUS column:
  up           the server serves and took the key; the key's id and holder, when
               it expires, its grants and the server's version follow
  not serving  the server answered that it is not serving: a stop signal came
               and it is draining; try again in a moment
  down         the server did not answer, with the reason: nothing listens, the
               connection or its certificate failed, the address is not a
               NoPACs server (it has no health service), or something in front
               of it refused the health call
  key refused  the server serves but did not take the key (unknown, expired,
               revoked or outside its network rules), or the key file or the
               TLS client certificate cannot be used; the reason follows
  waiting for approval
               the context was made by "key request" and no administrator has
               decided yet: the server is not asked and the key is not sent
A context that is not up never stops the others from being shown. The exit code
is 0 when every context is up and 1 when any is not; with --json the same facts
are one document, each context with a "state" of up, not_serving, down,
key_refused or pending. A key is read from its context's own file only, never from
NOPACS_KEY, and a reason never shows a key.`,
		Example: `  nopacs context list
  nopacs context list --json
  nopacs context list --check`,
		Args: exactArgs(0),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			loc, err := a.location()
			if err != nil {
				return err
			}
			file, err := contexts.Load(loc)
			if err != nil {
				return err
			}
			names := file.Names()
			if check {
				return a.checkOut(a.checkAll(ctx, a.checkTimeoutFor(cmd), names, file), file.Current, loc.Path)
			}
			if a.opts.json {
				docs := make([]contextDoc, 0, len(names))
				for _, n := range names {
					docs = append(docs, docOf(n, file.Contexts[n], n == file.Current))
				}
				return a.write(func(w io.Writer) error {
					return output.JSONValue(w, struct {
						Current  string       `json:"current"`
						Contexts []contextDoc `json:"contexts"`
						More     bool         `json:"more"`
						File     string       `json:"file"`
					}{file.Current, docs, false, loc.Path})
				})
			}
			rows := make([][]string, 0, len(names))
			for _, n := range names {
				mark := ""
				if n == file.Current {
					mark = "*"
				}
				c := file.Contexts[n]
				rows = append(rows, []string{mark, n, c.Server, c.Tenant})
			}
			return a.write(func(w io.Writer) error {
				return output.Table(w, a.style(), []string{"", "NAME", "SERVER", "TENANT"}, rows)
			})
		}),
	}
	cmd.Flags().BoolVar(&check, "check", false, "ask every context's server whether it is up (up, not serving, down, key refused), and who its key is: the key, its grants and the server's version")
	return cmd
}

// named loads the file and finds a context by name, with the errors that name
// the context and the file.
func (a *app) named(name string) (contexts.Location, *contexts.File, contexts.Context, error) {
	loc, err := a.location()
	if err != nil {
		return loc, nil, contexts.Context{}, err
	}
	file, err := contexts.Load(loc)
	if err != nil {
		return loc, nil, contexts.Context{}, err
	}
	c, ok := file.Contexts[name]
	if !ok {
		return loc, file, c, fault.New(fault.NotFound, "there is no context "+output.Clean(name)+" in "+loc.Path)
	}
	return loc, file, c, nil
}

// newContextShow builds "context show".
func (a *app) newContextShow() *cobra.Command {
	return &cobra.Command{
		Use:     "show <name>",
		Short:   "Show one context",
		Long:    `Show what a context holds: the server, the paths of its files and its default tenant. It reads only the file.`,
		Example: `  nopacs context show prod`,
		Args:    exactArgs(1),
		RunE: a.run(func(_ context.Context, _ *cobra.Command, args []string) error {
			loc, file, c, err := a.named(args[0])
			if err != nil {
				return err
			}
			current := file.Current == args[0]
			if a.opts.json {
				return a.write(func(w io.Writer) error {
					return output.JSONValue(w, struct {
						contextDoc
						File string `json:"file"`
					}{docOf(args[0], c, current), loc.Path})
				})
			}
			return a.write(func(w io.Writer) error { return a.contextTable(w, args[0], c, current, loc.Path) })
		}),
	}
}

// newContextUse builds "context use".
func (a *app) newContextUse() *cobra.Command {
	return &cobra.Command{
		Use:   "use <name>",
		Short: "Make a context the current one",
		Long: `Make a context the one commands use when neither --context nor NOPACS_CONTEXT
names another, and no --server, --data-dir, NOPACS_SERVER or NOPACS_DATA_DIR says
where the server is.`,
		Example: `  nopacs context use prod`,
		Args:    exactArgs(1),
		RunE: a.run(func(_ context.Context, _ *cobra.Command, args []string) error {
			loc, file, _, err := a.named(args[0])
			if err != nil {
				return err
			}
			file.Current = args[0]
			if err := file.Save(loc); err != nil {
				return err
			}
			if a.opts.json {
				return a.write(func(w io.Writer) error {
					return output.JSONValue(w, struct {
						Current string `json:"current"`
						File    string `json:"file"`
					}{args[0], loc.Path})
				})
			}
			return a.write(func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "Current context: %s\n", output.Clean(args[0]))
				return err
			})
		}),
	}
}

// newContextRemove builds "context remove".
func (a *app) newContextRemove() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a context",
		Long: `Remove a context from the file. The key file it names is not touched. When it
was the current context there is none afterward, and commands without a server
use the local socket again.`,
		Example: `  nopacs context remove prod`,
		Args:    exactArgs(1),
		RunE: a.run(func(_ context.Context, _ *cobra.Command, args []string) error {
			loc, file, _, err := a.named(args[0])
			if err != nil {
				return err
			}
			file.Remove(args[0])
			if err := file.Save(loc); err != nil {
				return err
			}
			if a.opts.json {
				return a.write(func(w io.Writer) error {
					return output.JSONValue(w, struct {
						Removed string `json:"removed"`
						Current string `json:"current"`
						File    string `json:"file"`
					}{args[0], file.Current, loc.Path})
				})
			}
			return a.write(func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "Removed context %s\n", output.Clean(args[0]))
				return err
			})
		}),
	}
}
