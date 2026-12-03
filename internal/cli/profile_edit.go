package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tui"
)

// newProfileEdit builds "profile edit".
func (a *app) newProfileEdit() *cobra.Command {
	var note string
	var yes bool
	cmd := &cobra.Command{
		Use:   "edit <tenant> <name> [--note TEXT] [--yes]",
		Short: "Change a profile in an editor; it is checked, compared and stored as the next version",
		Long: `Open the document of a profile's latest version, in its file form, in the
editor VISUAL or EDITOR names. When the editor closes, the document is read and
checked as "profile validate" checks it; a document with problems lists them on
standard error and, on a terminal, the editor opens again on what was written,
so nothing typed is lost. A valid document is compared, line by line, with the
version it came from, its warnings listed, and stored as the next version once
you confirm it, with a note saying why (--note, or asked for).

A document saved unchanged stores nothing, and so does one whose spaces, line
breaks or key order alone changed: it is compared formatted again. The version
is stored only if it is still the latest one, so two people who each opened
version 3 do not both store a version 4 unaware of each other (exit 5
otherwise). When a changed document is declined, refused or has problems, it is
kept in a file the message names, for "profile create --document", and so is
one the server could not check (unreachable, say); on an interrupt the file is
removed. Without a terminal it needs --yes and --note,
and a document with problems ends with exit 2. Needs the admin role on the
tenant.`,
		Example: `  nopacs profile edit lab1 research
  EDITOR="code --wait" nopacs profile edit lab1 research --note "keep the study id"`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			editor := strings.Fields(a.env.Getenv("VISUAL"))
			if len(editor) == 0 {
				editor = strings.Fields(a.env.Getenv("EDITOR"))
			}
			if len(editor) == 0 {
				return fault.New(fault.Precondition, "set VISUAL or EDITOR to the editor to open, such as EDITOR=vi")
			}
			if !a.terminal() && (!yes || strings.TrimSpace(note) == "") {
				return fault.New(fault.Invalid, "without a terminal nothing can be confirmed or asked: give --yes and --note")
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			e := &profileEdit{a: a, c: c, cmd: cmd, tenant: args[0], name: args[1], editor: editor, note: note, yes: yes}
			return e.run(ctx)
		}),
	}
	cmd.Flags().StringVar(&note, "note", "", "why this version is made, at most 1024 bytes (asked for when not given)")
	cmd.Flags().BoolVar(&yes, "yes", false, "store the version without asking")
	return cmd
}

// profileEdit is one run of "profile edit".
type profileEdit struct {
	a            *app
	c            *client.Client
	cmd          *cobra.Command
	tenant, name string
	editor       []string
	note         string
	yes          bool
	path         string
	// named is set once a message has named path as where the edited
	// document is kept; a file no message names is removed, so no copy of a
	// profile is left behind unseen.
	named bool
}

// run edits, checks, compares and stores. The file the document is edited
// in is kept only where a message names it (a document declined, refused,
// with problems or that the server could not check, an editor that failed):
// it is removed when a version is stored, when nothing was changed, on an
// interrupt, and on any failure that names no file.
func (e *profileEdit) run(ctx context.Context) error {
	got, err := call(ctx, e.c, e.cmd, func(ctx context.Context) (*v1.GetProfileVersionResponse, error) {
		return e.c.Profiles.GetProfileVersion(ctx, &v1.GetProfileVersionRequest{Tenant: e.tenant, Name: e.name, View: v1.ProfileView_PROFILE_VIEW_DOCUMENT})
	})
	if err != nil {
		return err
	}
	v := got.GetVersion()
	if v.GetTermsWithheld() {
		// A document without its lists' terms would store other lists.
		return fault.New(fault.Denied, "the version's text lists' terms were withheld from this key, so its document cannot be edited; edit it with a key that is not masked")
	}
	before, err := profile.FormatDocument(v.GetDocument())
	if err != nil {
		return fault.Wrap(fault.Internal, err, "writing the document: "+err.Error())
	}
	if e.path, err = editFile(e.name, before); err != nil {
		return err
	}
	defer func() {
		if !e.named || ctx.Err() != nil {
			_ = os.Remove(e.path)
		}
	}()
	text, doc, warnings, err := e.edit(ctx, before)
	if err != nil {
		return err
	}
	if text == nil {
		_, _ = fmt.Fprintf(e.a.env.Stderr, "nopacs: the document is unchanged; no version was made\n")
		return nil
	}
	if err := e.show(v.GetVersion(), before, text, warnings); err != nil {
		return err
	}
	next := v.GetVersion() + 1
	if !e.yes {
		if !e.a.askYesNo(fmt.Sprintf("Store this as version %d of %s? [y/N] ", next, e.name), false) {
			return e.kept("nothing was stored")
		}
	}
	if strings.TrimSpace(e.note) == "" {
		_, _ = fmt.Fprint(e.a.env.Stderr, "Note (why this version is made): ")
		line, _ := readLine(e.a.env.Stdin, 4096)
		if e.note = strings.TrimSpace(line); e.note == "" {
			return e.kept("nothing was stored: a version needs a note")
		}
	}
	latest := v.GetVersion()
	res, err := call(ctx, e.c, e.cmd, func(ctx context.Context) (*v1.CreateProfileVersionResponse, error) {
		return e.c.Profiles.CreateProfileVersion(ctx, &v1.CreateProfileVersionRequest{Tenant: e.tenant, Name: e.name, Document: doc, Note: e.note, ExpectedLatestVersion: &latest})
	})
	if err != nil {
		if ctx.Err() == nil {
			e.named = true
			_, _ = fmt.Fprintf(e.a.env.Stderr, "nopacs: the edited document is kept in %s\n", output.Clean(e.path))
		}
		return e.a.withProblems(err)
	}
	e.named = false
	return messageOut(e.a, res, func(w io.Writer) error { return e.a.versionDetails(w, res.GetVersion()) })
}

// edit opens the editor until the document it leaves is valid, and returns
// it, in the file form the version was written in, as text and as a
// document with the server's warnings, or a nil text when it was left
// unchanged. A document is compared in that form, formatted again from what
// it parses to, so spaces, line breaks and key order alone are no change.
func (e *profileEdit) edit(ctx context.Context, before []byte) ([]byte, *v1.ProfileDocument, []*v1.ProfileProblem, error) {
	for {
		if err := e.openEditor(ctx); err != nil {
			return nil, nil, nil, err
		}
		text, err := readEdited(e.path, profile.MaxDocumentBytes)
		if err != nil {
			e.named = strings.Contains(fault.Message(err), e.path)
			return nil, nil, nil, err
		}
		if doc, perr := profile.ParseDocument(text); perr == nil {
			if canonical, ferr := profile.FormatDocument(doc); ferr == nil {
				text = canonical
			}
		}
		if bytes.Equal(text, before) {
			return nil, nil, nil, nil
		}
		problem, doc, warnings, err := e.check(ctx, text)
		if err != nil {
			if ctx.Err() != nil {
				return nil, nil, nil, err
			}
			// A server that could not check the document must not cost the
			// person the edit: the file is kept and named, with the
			// failure's own kind, so a retry can be told apart.
			// The call's own line (what failed, with its request id) is
			// kept whole and the file is added to it.
			e.named = true
			said := fault.Message(err)
			var ce *client.CallError
			if errors.As(err, &ce) {
				said = ce.Error()
			}
			return nil, nil, nil, fault.New(fault.KindOf(err), said+"; nothing was stored; your edit is kept in "+output.Clean(e.path))
		}
		if problem == "" {
			return text, doc, warnings, nil
		}
		_, _ = fmt.Fprintf(e.a.env.Stderr, "nopacs: %s\n", problem)
		if !e.a.terminal() || !e.a.askYesNo("Open the editor again? [Y/n] ", true) {
			return nil, nil, nil, e.kept("nothing was stored: " + problem)
		}
	}
}

// check reads the text as a document and asks the server whether it is
// valid. A problem is said in words, with the server's table of problems
// written to standard error first.
func (e *profileEdit) check(ctx context.Context, text []byte) (problem string, doc *v1.ProfileDocument, warnings []*v1.ProfileProblem, err error) {
	doc, perr := profile.ParseDocument(text)
	if perr != nil {
		return strings.TrimPrefix(perr.Error(), "profile: "), nil, nil, nil
	}
	res, err := call(ctx, e.c, e.cmd, func(ctx context.Context) (*v1.ValidateProfileResponse, error) {
		return e.c.Profiles.ValidateProfile(ctx, &v1.ValidateProfileRequest{Tenant: e.tenant, Document: doc})
	})
	if err != nil {
		return "", nil, nil, err
	}
	if n := len(res.GetProblems()); n > 0 {
		_ = problemsTable(e.a.env.Stderr, e.a, res.GetProblems())
		return fmt.Sprintf("the document has %d problem(s)", n), nil, nil, nil
	}
	return "", doc, res.GetWarnings(), nil
}

// show writes what the edit changes, line by line against the version it
// came from, and the document's warnings: to standard output, or to
// standard error when standard output carries the JSON answer.
func (e *profileEdit) show(from int32, before, after []byte, warnings []*v1.ProfileProblem) error {
	w := e.a.env.Stdout
	if e.a.opts.json {
		w = e.a.env.Stderr
	}
	var b strings.Builder
	b.WriteString("Changes from " + output.Clean(e.name) + "@" + strconv.Itoa(int(from)) + ":\n")
	for _, line := range output.LineDiff(string(before), string(after)) {
		b.WriteString(output.Clean(line) + "\n")
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return err
	}
	if len(warnings) > 0 {
		_, _ = fmt.Fprintln(w, "\nWarnings:")
		return problemsTable(w, e.a, warnings)
	}
	return nil
}

// kept is the refusal of an edit that stored nothing, naming the file the
// edited document is kept in.
func (e *profileEdit) kept(what string) error {
	e.named = true
	return fault.New(fault.Invalid, what+"; the edited document is kept in "+output.Clean(e.path))
}

// openEditor runs the editor on the file and waits for it to close. The
// editor gets the terminal itself when the command has one; standard input
// that is not a terminal (a pipe, a file of answers) is never handed to it,
// so the answers to this command's questions stay this command's.
func (e *profileEdit) openEditor(ctx context.Context) error {
	ed := exec.CommandContext(ctx, e.editor[0], append(e.editor[1:], e.path)...) // #nosec G204 -- the editor the person named in VISUAL or EDITOR.
	if f, ok := e.a.env.Stdin.(*os.File); ok && tui.IsTerminal(f) {
		ed.Stdin = f
	}
	ed.Stdout, ed.Stderr = e.a.env.Stderr, e.a.env.Stderr
	if f, ok := e.a.env.Stdout.(*os.File); ok && tui.IsTerminal(f) {
		ed.Stdout = f
	}
	if err := ed.Run(); err != nil {
		if ctx.Err() != nil {
			// Interrupted: the editor was stopped and its file goes with it.
			return fault.Wrap(fault.Invalid, ctx.Err(), "interrupted; nothing was stored")
		}
		e.named = true
		return fault.Wrap(fault.Invalid, err, fmt.Sprintf("the editor %s ended with %v; nothing was stored, and the document is in %s", output.Clean(e.editor[0]), err, output.Clean(e.path)))
	}
	return nil
}

// editFile writes the document to a new file only its owner can read, named
// for the profile so an editor shows which one it is.
func editFile(name string, text []byte) (string, error) {
	f, err := os.CreateTemp("", "nopacs-profile-"+filepath.Base(name)+"-*.json")
	if err != nil {
		return "", fault.Wrap(fault.Internal, err, "cannot make a file to edit the document in: "+err.Error())
	}
	path := f.Name()
	if _, err := f.Write(text); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", fault.Wrap(fault.Internal, err, "cannot write the document to "+path)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", fault.Wrap(fault.Internal, err, "cannot write the document to "+path)
	}
	return path, nil
}

// readEdited reads the edited document, of at most limit bytes.
func readEdited(path string, limit int) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304 -- the file this command made for the editor.
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read the edited document: "+err.Error())
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read the edited document: "+err.Error())
	}
	if len(b) > limit {
		return nil, fault.New(fault.Invalid, fmt.Sprintf("the edited document is larger than %d bytes, the most a document may be; it is in %s", limit, path))
	}
	return b, nil
}

// askYesNo asks a question on standard error and reads the answer from
// standard input; an empty answer is yes when dflt is true. Without a
// terminal it answers no.
func (a *app) askYesNo(question string, dflt bool) bool {
	if a.env.Stdin == nil || !a.terminal() {
		return false
	}
	_, _ = fmt.Fprint(a.env.Stderr, question)
	line, err := readLine(a.env.Stdin, 4096)
	answer := strings.ToLower(strings.TrimSpace(line))
	switch {
	case answer == "" && err == nil:
		return dflt
	case answer == "y" || answer == "yes":
		return true
	}
	return false
}

// readLine reads one line of at most limit bytes, a byte at a time, so the
// next question's answer is still there to read: a buffered reader would
// take what follows the line too.
func readLine(r io.Reader, limit int) (string, error) {
	if r == nil {
		return "", io.EOF
	}
	var b strings.Builder
	one := make([]byte, 1)
	for b.Len() < limit {
		n, err := r.Read(one)
		if n == 1 {
			if one[0] == '\n' {
				return b.String(), nil
			}
			b.WriteByte(one[0])
		}
		if err != nil {
			if b.Len() > 0 && err == io.EOF {
				return b.String(), nil
			}
			return b.String(), err
		}
	}
	return b.String(), nil
}
