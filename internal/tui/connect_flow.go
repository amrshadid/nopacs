// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/contexts"
	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/version"
)

// This file is the flow that connects the program to a server: the first
// screen when no server is known (no context saved, no flag, no variable), and
// the "add" of the contexts screen. A server is reached through a context, the
// address and the path of a key file; the flow asks for them, asks the server
// who the key is before it saves anything, and only then saves the context
// the way "nopacs context add" does, through the same file code.

// The labels of the connect form's fields.
const (
	lblConnectHow     = "Connect to"
	lblConnectAddress = "Address"
	lblConnectKeyFrom = "Key from"
	lblConnectKeyFile = "Key file"
	lblConnectKeyText = "Key"
	lblConnectCA      = "CA file"
	lblConnectName    = "Name"
)

// The words of the form's two choices. A key is never typed into a field of
// its own for the context: it is read from a file, and a key pasted here is
// written to a new file only its owner can read, first.
const (
	connectNetwork  = "a server on the network"
	connectKeyFile  = "a file that holds it"
	connectKeyPaste = "paste it now: it is written to a new private file"
)

// connectCommand is the command that saves the same context.
const connectCommand = "nopacs context add NAME --server URL --key-file PATH"

// connectInput is what the form asked for.
type connectInput struct {
	// localDir, when set, connects through that data directory's local socket
	// and saves nothing: a context holds a server address and a key file, and
	// the local socket has neither.
	localDir string
	name     string
	server   string
	keyFile  string
	caFile   string
	// pasted is a key the person pasted, written to keyFile (a new file)
	// before the server is asked; empty when keyFile already holds it.
	pasted secret
	// switchTo makes the program talk to the server once it answered; false
	// only saves the context, as "context add" does.
	switchTo bool
}

// localSocketDir returns the first of the data directories whose local socket
// is found, or empty: where the server's container image and its documentation
// put it.
func localSocketDir(dirs []string) string {
	for _, d := range dirs {
		if _, err := os.Lstat(client.SocketPath(d)); err == nil {
			return d
		}
	}
	return ""
}

// expandHome gives a typed path its home directory for a leading "~/": there
// is no shell here to do it, and a person who writes "~/.nopacs/key" means it.
func expandHome(getenv func(string) string, p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home := getenv("HOME"); home != "" {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// newConnectForm makes the form that connects to a server. first says it is
// the program's first screen, with no server yet: then the form also offers
// this computer's local socket when one is found, and a server that answers
// becomes the one every screen talks to. Otherwise (the contexts screen's add)
// it only saves a context.
func newConnectForm(c *ctx, first bool) screen {
	loc, _ := contexts.Locate(c.getenv)
	where := "the contexts file"
	if loc.Path != "" {
		where = loc.Path
	}
	local := ""
	if first {
		local = localSocketDir(c.localDirs)
	}
	heading, verb := "Add a context", "check and save"
	intro := []string{
		"A context is a name for a server and the file that holds your key. It saves two paths and an address in " + where + ", never the key.",
		"Before anything is saved, the server is asked who the key is. A key it refuses saves nothing.",
		"To undo: remove the context from the Contexts screen (d), or run nopacs context remove NAME. Your key file is never touched.",
	}
	if first {
		heading, verb = "Connect to a server", "connect"
		intro = append([]string{"No server is known yet. Choose the server this program should talk to."}, intro...)
		intro = append(intro, "Quit with esc or ctrl+c; nothing is saved until the server has answered.")
	}
	var fields []formField
	if local != "" {
		fields = append(fields, formField{label: lblConnectHow, choices: []string{connectNetwork, "this computer: the local socket in " + local},
			hint: "the local socket needs no key and is for whoever runs the server on this machine; nothing is saved for it"})
	}
	fields = append(fields,
		formField{label: lblConnectAddress, hint: "https://host:8443 (http:// only for localhost); ignored for the local socket", in: field{}.set("https://")},
		formField{label: lblConnectKeyFrom, choices: []string{connectKeyFile, connectKeyPaste},
			hint: "a key is shown once when it is made: keep it in a file only you can read"},
		formField{label: lblConnectKeyFile, hint: "the file that holds the key; with a pasted key, a new file to write it to"},
		formField{label: lblConnectKeyText, hidden: true, hint: "only to paste a key: written to the new file above, never kept anywhere else"},
		formField{label: lblConnectCA, hint: "only if the server's certificate is from a private authority: the PEM file of that authority; leave empty otherwise"},
		formField{label: lblConnectName, hint: "what to call this server, for example prod or lab1", in: field{}.set("main")},
	)
	f := formScreen{
		base:    base{c.newID()},
		heading: heading,
		intro:   intro,
		fields:  fields,
		verb:    verb,
		pop:     1,
		cmd:     connectCommand,
		topic:   topicContexts,
		refusal: true,
	}
	f.cmdOf = func(f formScreen) string {
		if f.valueOf(lblConnectHow) != "" && f.valueOf(lblConnectHow) != connectNetwork {
			return "nopacs --data-dir " + shellArg(local)
		}
		cmd := "nopacs context add " + orWords(shellArg(f.valueOf(lblConnectName)), "NAME") +
			" --server " + orWords(shellArg(f.valueOf(lblConnectAddress)), "URL") + " --key-file " + orWords(shellArg(f.valueOf(lblConnectKeyFile)), "PATH")
		if ca := f.valueOf(lblConnectCA); ca != "" {
			cmd += " --ca-file " + shellArg(ca)
		}
		return cmd
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		in, err := connectCheck(c, f, local)
		if err != nil {
			return nil, err
		}
		in.switchTo = first
		return connectContext(c, f.id, in), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		if k, ok := msg.(tea.KeyPressMsg); ok && first && k.String() == "esc" {
			// There is no screen under this one to go back to.
			return f, tea.Quit, true
		}
		return f, nil, false
	}
	return f
}

// connectCheck reads the form and refuses what is plainly wrong before any
// file is written or any server asked.
func connectCheck(c *ctx, f formScreen, local string) (connectInput, error) {
	if how := f.valueOf(lblConnectHow); how != "" && how != connectNetwork {
		return connectInput{localDir: local}, nil
	}
	in := connectInput{
		name:    f.valueOf(lblConnectName),
		server:  f.valueOf(lblConnectAddress),
		keyFile: expandHome(c.getenv, f.valueOf(lblConnectKeyFile)),
		caFile:  expandHome(c.getenv, f.valueOf(lblConnectCA)),
	}
	if err := contexts.ValidName(in.name); err != nil {
		return in, err
	}
	if _, err := client.ParseServer(in.server); err != nil {
		return in, err
	}
	if in.keyFile == "" {
		return in, fault.New(fault.Invalid, "name the key file: the file that holds the key, or the new file to write a pasted key to")
	}
	abs, err := filepath.Abs(in.keyFile)
	if err != nil {
		return in, fault.Wrap(fault.Invalid, err, "cannot use the path "+clean(in.keyFile))
	}
	in.keyFile = abs
	if in.caFile != "" {
		if in.caFile, err = filepath.Abs(in.caFile); err != nil {
			return in, fault.Wrap(fault.Invalid, err, "cannot use the path "+clean(in.caFile))
		}
	}
	if f.valueOf(lblConnectKeyFrom) == connectKeyPaste {
		text := f.valueOf(lblConnectKeyText)
		if text == "" {
			return in, fault.New(fault.Invalid, "paste the key into the Key field, or choose a file that holds it")
		}
		if err := newfile.Absent(in.keyFile, "key"); err != nil {
			return in, err
		}
		in.pasted = newSecret(text)
		return in, nil
	}
	if st, err := os.Stat(in.keyFile); err != nil || st.IsDir() {
		return in, fault.New(fault.Invalid, "there is no key file at "+clean(in.keyFile)+": name the file that holds the key, or choose to paste it into a new file")
	}
	return in, nil
}

// connectContext connects as the form asked and, for a network server, saves
// the context only after the server has said who the key is. A key pasted
// into a new file is written first, since the client reads its key from a
// file, and removed again when the server refuses it or the context cannot be
// saved, so a refused key leaves nothing behind. Answers a switchedMsg when
// the program is to talk to the server, else an actionDoneMsg.
func connectContext(c *ctx, owner int, in connectInput) tea.Cmd {
	getenv, timeout, dial := c.getenv, c.timeout, c.dial
	return c.call(owner, func(ctx context.Context) tea.Msg {
		if in.localDir != "" {
			cl, err := dial(client.Config{DataDir: in.localDir, Timeout: timeout})
			if err != nil {
				return failMsg{err}
			}
			res, err := client.Call(ctx, cl, "connect", func(ctx context.Context) (*v1.WhoAmIResponse, error) {
				return cl.Access.WhoAmI(ctx, &v1.WhoAmIRequest{})
			})
			if err != nil {
				cl.Close()
				return failMsg{err}
			}
			return switchedMsg{client: cl, where: cl.Target(), principal: res.GetPrincipal(),
				server: version.Info{Version: res.GetServerVersion(), Commit: res.GetServerCommit()},
				note:   "connected through the local socket, nothing saved; next time: nopacs --data-dir " + shellArg(in.localDir)}
		}
		loc, err := contexts.Locate(getenv)
		if err != nil {
			return failMsg{err}
		}
		file, err := contexts.Load(loc)
		if err != nil {
			return failMsg{err}
		}
		if err := file.Free(in.name, false, loc.Path); err != nil {
			return failMsg{err}
		}
		saved := contexts.Context{Server: in.server, KeyFile: in.keyFile, CAFile: in.caFile}
		if err := contexts.Validate(in.name, saved); err != nil {
			return failMsg{err}
		}
		wrote := false
		undo := func() {
			if wrote {
				_ = os.Remove(in.keyFile)
			}
		}
		if in.pasted.b != nil {
			defer in.pasted.wipe()
			if err := newfile.WriteKey(in.pasted.reveal(), in.keyFile, false); err != nil {
				return failMsg{err}
			}
			wrote = true
		}
		cl, err := dial(client.Config{Server: in.server, KeyFile: in.keyFile, CAFile: in.caFile, Getenv: withoutKeyVariable(getenv), Timeout: timeout})
		if err != nil {
			undo()
			return failMsg{err}
		}
		res, err := client.Call(ctx, cl, "context add", func(ctx context.Context) (*v1.WhoAmIResponse, error) {
			return cl.Access.WhoAmI(ctx, &v1.WhoAmIRequest{})
		})
		if err != nil {
			cl.Close()
			undo()
			return failMsg{fault.New(fault.KindOf(err), "nothing was saved: the key does not work with "+clean(in.server)+": "+refusalLine(err))}
		}
		file.Put(in.name, saved)
		if err := file.Save(loc); err != nil {
			cl.Close()
			undo()
			return failMsg{err}
		}
		holder := clean(res.GetPrincipal().GetKey().GetHolder())
		if holder == "" {
			holder = "the local operator"
		}
		note := "context " + clean(in.name) + " saved; the server knows the key as " + holder
		if !in.switchTo {
			cl.Close()
			return actionDoneMsg{note: note + "; enter on it switches to it"}
		}
		return switchedMsg{name: in.name, client: cl, where: cl.Target(), principal: res.GetPrincipal(),
			server: version.Info{Version: res.GetServerVersion(), Commit: res.GetServerCommit()}, note: note}
	})
}
