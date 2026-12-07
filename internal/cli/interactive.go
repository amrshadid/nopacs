// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"fmt"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tui"
)

// exitSignal is the status of a program ended by an interrupt: 128 plus the
// signal's number (SIGINT is 2), the shell convention.
const exitSignal = 130

// exitError is an error that carries the exit code and nothing to print.
type exitError struct{ code int }

// Error describes the exit for a caller that does print it.
func (e *exitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

// terminal says whether input and output are both terminals.
func (a *app) terminal() bool {
	if a.env.Terminal != nil {
		return a.env.Terminal(a.env.Stdin, a.env.Stdout)
	}
	return tui.IsTerminal(a.env.Stdin) && tui.IsTerminal(a.env.Stdout)
}

// canOpenInteractive is the one rule for opening the interactive program: no
// arguments (cobra has already refused any, so this is reached only for none)
// and a terminal at both ends. The flags that find the server do not count as
// arguments, so "nopacs --data-dir DIR" opens it too.
func (a *app) canOpenInteractive() bool { return a.terminal() }

// openInteractive makes the client the way every command does, from the same
// flags and environment, and runs the program on it. An error making the client
// is a usage error, with the pointer to the help, as for a command.
func (a *app) openInteractive(cmd *cobra.Command) error {
	c, err := a.client(cmd)
	where, waiting := "", ""
	sel, selErr := a.selectContext(cmd)
	switch {
	case err != nil && selErr == nil && sel != nil && sel.Pending && fault.KindOf(err) == fault.Precondition:
		// The context in use is waiting for a key request nobody has decided:
		// its key is not sent. The program opens on the contexts screen and says
		// so, instead of ending with an error.
		c, waiting = nil, sel.name
	case errors.Is(err, errNoServer):
		// No server is known: the program opens on the screen that connects
		// to one and saves the context, instead of ending with a usage error.
		c = nil
	case err != nil:
		return err
	default:
		defer c.Close()
		where = c.Target()
	}
	run := a.env.Interactive
	if run == nil {
		run = tui.Run
	}
	// The context the client was made from, so the program marks it in its
	// contexts screen; none when the server was named by flags or the
	// environment. The client was made from this selection, so it holds.
	context := ""
	if selErr == nil && sel != nil && waiting == "" {
		context = sel.name
	}
	err = run(cmd.Context(), tui.Options{
		Client:   c,
		Where:    where,
		Input:    a.env.Stdin,
		Output:   a.env.Stdout,
		Color:    ColorAllowed(true, a.env.Getenv, runtime.GOOS),
		Now:      a.env.Now,
		Location: a.env.Location,
		Getenv:   a.env.Getenv,
		Timeout:  a.opts.timeout,
		Context:  context,
		Waiting:  waiting,
		// The data directory the server's container image and its documentation
		// use, where the first screen looks for a local socket.
		LocalDirs: localDataDirs(runtime.GOOS),
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, tui.ErrInterrupted):
		return &runError{&exitError{exitSignal}}
	}
	return &runError{err}
}

// localDataDirs are the data directories where a server's local socket is
// looked for when no server is named: the one the server's documentation and
// container image use. Windows has no such socket.
func localDataDirs(goos string) []string {
	if goos == "windows" {
		return nil
	}
	return []string{"/var/lib/nopacs"}
}
