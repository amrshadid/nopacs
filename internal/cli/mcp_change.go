// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/mcp"
)

// Bounds of a call of a changing tool: its arguments, its flags, the values
// of a repeated flag, its document, and what a command may write before its
// output is cut.
const (
	mcpMaxArgs       = 8
	mcpMaxFlags      = 64
	mcpMaxFlagValues = 100
	mcpMaxDocument   = 1 << 20
	mcpMaxOutput     = 1 << 20
	mcpMaxNotes      = 20
)

// mcpCommandCall is one call of a command, read and checked: the command
// and the arguments, flags and document it is run with.
type mcpCommandCall struct {
	tool, path  string
	cover       mcpCover
	meta        *mcpCommandMeta
	args        []string
	flags       map[string][]string
	document    string
	hasDocument bool
}

// callChange answers a call of a tool that runs commands: a command that
// only reads runs at once; one that changes answers a preview and a confirm
// token, and runs only on a second call that carries the token.
func (t *mcpTools) callChange(ctx context.Context, tool string, args mcp.Args) (string, error) {
	cc, err := t.readCall(tool, args)
	if err != nil {
		return "", err
	}
	token, err := mcpText(args, "confirm_token")
	if err != nil {
		return "", err
	}
	if cc.reads() {
		run, err := t.runArgv(ctx, cc.path, cc.argv(), cc.stdin())
		if err != nil {
			return "", cc.handOver(err)
		}
		return runAnswer(cc, nil, run, false)
	}
	if cc.cover.serverConfirm && !cc.has("confirm") {
		// The server's own first step: its preview, and its token, which
		// the assistant gives back as --confirm for the change.
		extra := []string{"--" + cc.meta.preview}
		run, err := t.runArgv(ctx, cc.path, cc.argv(extra...), cc.stdin())
		if err != nil {
			return "", cc.handOver(err)
		}
		return runAnswer(cc, extra, run, false)
	}
	if token == "" {
		return t.preview(ctx, cc)
	}
	kept, err := t.redeemApproved(ctx, token, cc.patient(), "INVALID_ARGUMENT", func(string) (string, error) {
		return cc.approveMessage(), nil
	})
	if err != nil {
		return "", err
	}
	extra := cc.runExtra(kept)
	if linkNext[cc.path] != "" {
		file, err := t.packageLinkFile()
		if err != nil {
			return "", err
		}
		extra = append(extra, "--link-file="+file)
	}
	run, err := t.runArgv(ctx, cc.path, cc.argv(extra...), cc.stdin())
	if err != nil {
		return "", cc.handOver(err)
	}
	return runAnswer(cc, extra, run, true)
}

// handOver adds, to a refusal of this key (PERMISSION_DENIED: what a masked
// key may not do), the command line the person runs themselves, so the
// assistant never leaves a refusal as a dead end. Any other error is the
// command's own and stays as it is.
func (cc *mcpCommandCall) handOver(err error) error {
	if err == nil || !strings.HasPrefix(err.Error(), "PERMISSION_DENIED") {
		return err
	}
	return errors.New(err.Error() + "; the person can run it themselves: " + commandLine(cc.words("")))
}

// readCall reads a call's action, arguments, flags and document, refusing
// what the tool does not take before anything runs. It reads only what was
// read from the command tree when the tools were built.
func (t *mcpTools) readCall(tool string, args mcp.Args) (*mcpCommandCall, error) {
	selector := mcpSelector(tool)
	path, err := mcpText(args, selector)
	if err != nil {
		return nil, err
	}
	c, ok := mcpCommands[path]
	m := t.meta[path]
	if !ok || c.tool != tool || m == nil {
		article := "an"
		if selector != "action" {
			article = "a"
		}
		return nil, mcpInvalid("%q is not %s %s of %s; its description lists them", clip(path, 64), article, selector, tool)
	}
	cc := &mcpCommandCall{tool: tool, path: path, cover: c, meta: m, flags: map[string][]string{}}
	if cc.args, err = args.Strings("args", mcpArgsBound(tool), mcpMaxText); err != nil {
		return nil, mcpInvalid("%s", err.Error())
	}
	for _, a := range cc.args {
		if err := plainText("an argument", a); err != nil {
			return nil, err
		}
	}
	raw, err := args.Object("flags", mcpMaxFlags)
	if err != nil {
		return nil, mcpInvalid("%s", err.Error())
	}
	for name, v := range raw {
		f, ok := m.flags[name]
		switch {
		case mcpGlobalFlags[name]:
			return nil, mcpInvalid("--%s is not taken through the assistant: the tools use the key this server was started with and answer JSON", clip(name, 64))
		case !ok || f.hidden:
			return nil, mcpInvalid("%s has no flag %q; command_help lists its flags", path, clip(name, 64))
		case f.refusal != "":
			return nil, mcpInvalid("--%s is not taken through the assistant: %s", name, f.refusal)
		}
		vals, err := flagValues(name, f.typ, v)
		if err != nil {
			return nil, err
		}
		cc.flags[name] = vals
	}
	if args.Has("document") {
		if c.document == "" {
			return nil, mcpInvalid("%s reads no document", path)
		}
		if cc.document, err = args.String("document", mcpMaxDocument); err != nil {
			return nil, mcpInvalid("%s", err.Error())
		}
		cc.hasDocument = true
	} else if c.document == "arg" {
		return nil, mcpInvalid(`%s reads a document: give it in the "document" argument`, path)
	}
	if err := refuseUnseenDiscards(cc); err != nil {
		return nil, err
	}
	return cc, nil
}

// plainText refuses a value with a control character: the command line a
// preview shows must be the one that runs, read the same by a person and a
// shell, and a line break or an escape in it would show one thing and run
// another.
func plainText(what, s string) error {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return mcpInvalid("%s holds a control character (such as a line break); give it without", what)
		}
	}
	return nil
}

// flagValues reads a flag's value as the command line would be given it: a
// string or a number for a flag that takes a value, true or false for a
// switch, an array for a flag that repeats.
func flagValues(name, typ string, raw json.RawMessage) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, mcpInvalid("--%s: the value is not JSON", name)
	}
	repeats := strings.HasSuffix(typ, "Slice") || strings.HasSuffix(typ, "Array")
	scalar := func(v any) (string, error) {
		switch x := v.(type) {
		case string:
			if len(x) > mcpMaxText {
				return "", mcpInvalid("--%s: a value is longer than %d bytes", name, mcpMaxText)
			}
			return x, plainText("--"+name, x)
		case json.Number:
			return x.String(), nil
		case bool:
			if typ != "bool" {
				return "", mcpInvalid("--%s takes a value, not true or false", name)
			}
			if x {
				return "true", nil
			}
			return "false", nil
		}
		return "", mcpInvalid("--%s: a value is a string, a number or true or false", name)
	}
	if list, ok := v.([]any); ok {
		if !repeats {
			return nil, mcpInvalid("--%s takes one value, not an array", name)
		}
		if len(list) > mcpMaxFlagValues {
			return nil, mcpInvalid("--%s: more than %d values", name, mcpMaxFlagValues)
		}
		out := make([]string, 0, len(list))
		for _, e := range list {
			if _, isBool := e.(bool); isBool {
				return nil, mcpInvalid("--%s: a value is a string or a number", name)
			}
			s, err := scalar(e)
			if err != nil {
				return nil, err
			}
			out = append(out, s)
		}
		return out, nil
	}
	s, err := scalar(v)
	if err != nil {
		return nil, err
	}
	if typ == "bool" && s != "true" && s != "false" {
		return nil, mcpInvalid("--%s is true or false", name)
	}
	return []string{s}, nil
}

// has says whether the call gives the flag.
func (cc *mcpCommandCall) has(flag string) bool {
	_, ok := cc.flags[flag]
	return ok
}

// reads says whether the call changes nothing: a command marked so, one
// without its changing flag, or one asked only to say what it would do.
func (cc *mcpCommandCall) reads() bool {
	if cc.cover.reads {
		return true
	}
	if w := cc.cover.readsWithout; w != "" && !cc.has(w) {
		return true
	}
	for _, p := range append(mcpPreviewFlags, mcpTestFlag) {
		if v := cc.flags[p]; len(v) == 1 && v[0] == "true" {
			return true
		}
	}
	return false
}

// mcpTestFlag is the flag of an add or a change that has the server check
// and test it and save nothing (validate_only), so a call with it runs at
// once, as a preview does. It is not a preview flag of the command: a test
// that fails exits 1, which a change's own preview step must not stop on.
const mcpTestFlag = "test-only"

// runExtra is what the confirmed change adds to the call's own flags: the
// server's token its preview showed, for a command that takes one back;
// else --yes, the person's approval standing for the command's question.
func (cc *mcpCommandCall) runExtra(serverToken string) []string {
	switch {
	case cc.cover.serverToken != "":
		return []string{"--confirm=" + serverToken}
	case cc.meta.hasYes:
		return []string{"--yes"}
	}
	return nil
}

// flagWords writes the call's flags, sorted, each value as its own word: a
// switch set as --name, any other as --name=value, so a value is never read
// as another flag.
func (cc *mcpCommandCall) flagWords(without string) []string {
	names := make([]string, 0, len(cc.flags))
	for n := range cc.flags {
		if n != without {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	var out []string
	for _, n := range names {
		for _, v := range cc.flags[n] {
			if v == "true" && cc.meta.flags[n].typ == "bool" {
				out = append(out, "--"+n)
				continue
			}
			out = append(out, "--"+n+"="+v)
		}
	}
	if cc.hasDocument && cc.cover.document == "flag" {
		out = append(out, "--"+documentFlag+"=-")
	}
	return out
}

// words is the command line run, without --json: the command, its flags,
// the extra flags given, then "--" and its arguments, so an argument that
// starts with a dash is never read as a flag.
func (cc *mcpCommandCall) words(without string, extra ...string) []string {
	out := strings.Fields(cc.path)
	out = append(out, cc.flagWords(without)...)
	out = append(out, extra...)
	out = append(out, "--")
	out = append(out, cc.args...)
	if cc.hasDocument && cc.cover.document == "arg" {
		out = append(out, "-")
	}
	return out
}

// argv is words with --json, which the run needs for an answer it reads.
func (cc *mcpCommandCall) argv(extra ...string) []string {
	return withJSON(cc.words("", extra...))
}

// withJSON puts --json before the "--" of a command line.
func withJSON(words []string) []string {
	i := slices.Index(words, "--")
	out := append([]string{}, words[:i]...)
	out = append(out, "--json")
	return append(out, words[i:]...)
}

// commandLine is a command line as a person would type it: "nopacs" and its
// words, each quoted for a POSIX shell where it needs to be.
func commandLine(words []string) string {
	// A command with no argument ends in the "--" that ends its flags; typed,
	// it would only be noise.
	if n := len(words); n > 0 && words[n-1] == "--" {
		words = words[:n-1]
	}
	out := make([]string, 0, len(words)+1)
	out = append(out, "nopacs")
	for _, w := range words {
		out = append(out, shellWord(w))
	}
	return strings.Join(out, " ")
}

// stdin is what the command reads on standard input: the document, if any.
func (cc *mcpCommandCall) stdin() *string {
	if !cc.hasDocument {
		return nil
	}
	return &cc.document
}

// patient is the change a confirm token is bound to: the tool, the command
// line as it runs (flags sorted) and the document's digest.
func (cc *mcpCommandCall) patient() string {
	sum := sha256.Sum256([]byte(cc.document))
	return cc.tool + "\n" + strings.Join(cc.argv(), "\x00") + "\n" + fmt.Sprint(cc.hasDocument) + hex.EncodeToString(sum[:])
}

// plainWord is a word a shell reads as itself.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellWord quotes a word for a POSIX shell when it needs it. A word holds
// no control character (plainText refused it), so single quotes show it
// exactly.
func shellWord(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// showArgv is the command that reads what the call changes, or nil.
func (cc *mcpCommandCall) showArgv() []string {
	c := cc.cover
	if c.show == "" {
		return nil
	}
	out := strings.Fields(c.show)
	if c.keyShow {
		if len(cc.args) < 1 {
			return nil
		}
		return append(out, "--key-id="+cc.args[0], "--json")
	}
	if len(cc.args) < c.showArgs {
		return nil
	}
	for _, f := range c.showFlags {
		for _, v := range cc.flags[f] {
			out = append(out, "--"+f+"="+v)
		}
	}
	out = append(out, "--json", "--")
	return append(out, cc.args[:c.showArgs]...)
}

// preview answers a change's first call: what would change and the token
// that confirms it. Where the command has the server's own preview, it runs
// first, and a refusal there is the answer, with no token; where the server
// answers a token of its own, it is kept with this program's token and the
// confirmed change passes it back, so the change is the one shown.
func (t *mcpTools) preview(ctx context.Context, cc *mcpCommandCall) (string, error) {
	doc := map[string]any{"preview": true, "action": cc.path}
	if cc.hasDocument {
		sum := sha256.Sum256([]byte(cc.document))
		doc["document"] = fmt.Sprintf("the document argument, %d bytes, SHA-256 %s, read on standard input", len(cc.document), hex.EncodeToString(sum[:]))
	}
	var current any
	if show := cc.showArgv(); show != nil {
		run, err := t.runArgv(ctx, cc.cover.show, show, nil)
		if err != nil {
			doc["currentError"] = err.Error()
		} else {
			current = withoutMembers(parsedOutput(run.stdout), mcpCommands[cc.cover.show].omit)
			doc["current"] = current
		}
	}
	if f := cc.fields(current); len(f) > 0 {
		doc["fields"] = f
	}
	kept := ""
	if p := cc.meta.preview; p != "" {
		// The server's preview of the same change; for a command whose
		// --confirm carries the server's token, of the change without it.
		argv := withJSON(cc.words("confirm", "--"+p))
		if cc.has("confirm") && !cc.cover.serverConfirm {
			argv = nil // its --confirm is not a server's token (a clock's time)
		}
		if argv != nil {
			run, err := t.runArgv(ctx, cc.path, argv, cc.stdin())
			if err != nil {
				return "", err
			}
			sp := parsedOutput(run.stdout)
			doc["serverPreview"] = sp
			if path := cc.cover.serverToken; path != "" {
				v, _ := dig(sp, strings.Split(path, ".")...)
				if kept, _ = v.(string); kept == "" {
					return "", errors.New("INTERNAL: " + cc.path + ": the server's preview gave no confirm token")
				}
			}
		}
	}
	doc["commandLine"] = commandLine(cc.words("", cc.runExtra(kept)...))
	token, exp, err := t.confirms.IssueKeeping(cc.patient(), kept)
	if err != nil {
		return "", errors.New("RESOURCE_EXHAUSTED: " + err.Error())
	}
	doc["confirmToken"] = token
	doc["expiresAt"] = exp.UTC().Format(time.RFC3339)
	doc["next"] = "Show this preview to the person. Only if they approve, call " + cc.tool +
		` again with the same action, args, flags and document, and "confirm_token" set to confirmToken.`
	return boundedAnswer(doc)
}

// fields says, for each flag given, what the thing changed holds now where
// it can be read, and the value asked for; for a setting, its value before
// and after.
func (cc *mcpCommandCall) fields(current any) []map[string]any {
	switch cc.path {
	case "setting set", "setting unset":
		if len(cc.args) < 1 {
			return nil
		}
		f := map[string]any{"field": cc.args[0]}
		if v, ok := dig(current, "setting", "value"); ok {
			f["before"] = v
		}
		if cc.path == "setting set" && len(cc.args) > 1 {
			f["after"] = cc.args[1]
		} else {
			f["after"] = "(not set here: the value of the scope above, or the default)"
		}
		return []map[string]any{f}
	}
	names := make([]string, 0, len(cc.flags))
	for n := range cc.flags {
		names = append(names, n)
	}
	slices.Sort(names)
	var out []map[string]any
	for _, n := range names {
		f := map[string]any{"field": n}
		if vals := cc.flags[n]; len(vals) == 1 {
			f["after"] = vals[0]
		} else {
			f["after"] = vals
		}
		if found := findKeys(current, camel(n), nil); len(found) == 1 {
			f["before"] = found[0]
		}
		out = append(out, f)
	}
	return out
}

// camel is a flag's name as the contract's JSON names a field.
func camel(name string) string {
	parts := strings.Split(name, "-")
	for i := 1; i < len(parts); i++ {
		if parts[i] != "" {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}
	return strings.Join(parts, "")
}

// findKeys collects every value under key in a JSON document.
func findKeys(v any, key string, out []any) []any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if k == key {
				out = append(out, e)
				continue
			}
			out = findKeys(e, key, out)
		}
	case []any:
		for _, e := range x {
			out = findKeys(e, key, out)
		}
	}
	return out
}

// dig reads a value by its path of keys.
func dig(v any, keys ...string) (any, bool) {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		if v, ok = m[k]; !ok {
			return nil, false
		}
	}
	return v, true
}

// mcpLocalVariables are the variables a command of this computer's own files
// reads to find them: where the contexts file is (the file's variable, the
// configuration folder's, the home folder's).
var mcpLocalVariables = map[string]bool{"NOPACS_CONFIG": true, "XDG_CONFIG_HOME": true, "AppData": true, "HOME": true}

// withoutMembers returns v, a decoded JSON document, without the members
// named, at any depth.
func withoutMembers(v any, names []string) any {
	switch x := v.(type) {
	case map[string]any:
		for _, n := range names {
			delete(x, n)
		}
		for k, e := range x {
			x[k] = withoutMembers(e, names)
		}
	case []any:
		for i, e := range x {
			x[i] = withoutMembers(e, names)
		}
	}
	return v
}

// mcpRun is what a command wrote.
type mcpRun struct {
	stdout, stderr string
	cut            bool
}

// runArgv runs a command of the command line in this process, through the
// client "nopacs mcp" holds, so the server checks it as a call of the same
// masked key; what it writes is kept, bounded, and its error worded for the
// assistant. Each run builds its own command tree, so runs at once share
// nothing of it. Nothing it does reaches this process's own streams, and it
// reads no variable of the environment: whatever the command could take
// from one (a credential, a database's address) is the person's, never the
// assistant's.
func (t *mcpTools) runArgv(ctx context.Context, path string, argv []string, stdin *string) (mcpRun, error) {
	out := &cappedBuffer{max: mcpMaxOutput}
	errs := &cappedBuffer{max: 16 << 10}
	env := t.a.env
	env.Stdout, env.Stderr, env.Stdin = out, errs, nil
	env.Getenv = func(string) string { return "" }
	if mcpCommands[path].local {
		// A command of this computer's own files finds them by these
		// variables and no others: the key, the server and every other
		// variable stay unread.
		outer := t.a.env.Getenv
		env.Getenv = func(name string) string {
			if mcpLocalVariables[name] {
				return outer(name)
			}
			return ""
		}
	}
	if stdin != nil {
		env.Stdin = strings.NewReader(*stdin)
	}
	// Never a terminal: a command that would ask a person refuses instead.
	env.Terminal = func(io.Reader, io.Writer) bool { return false }
	sub := &app{env: env, args: argv, shared: t.c}
	root := sub.newRoot()
	root.SetArgs(argv)
	var said *answeredError
	if _, err := root.ExecuteContextC(ctx); errors.As(err, &said) {
		// The command answered whole and only its exit code says what the
		// answer holds; a note says it here.
		_, _ = io.WriteString(errs, "\n"+said.Error()+"\n")
	} else if err != nil {
		return mcpRun{}, t.commandError(path, err)
	}
	return mcpRun{stdout: out.String(), stderr: errs.String(), cut: out.cut}, nil
}

// commandError words a command's error as the read tools word theirs: the
// server's reason for a call, the kind's general reason for a refusal of
// the command line's own, and a usage error with where to read the usage.
func (t *mcpTools) commandError(path string, err error) error {
	var re *runError
	if !errors.As(err, &re) {
		return mcpInvalid("%s: %s; command_help shows its usage", path, err.Error())
	}
	err = re.err
	var ce *client.CallError
	if _, detailed := client.DetailOf(err); detailed || errors.As(err, &ce) {
		return t.fail(err)
	}
	if mcpCommands[path].local {
		// What a command of this computer's own files says names those files
		// (a key file, the contexts file) and so the person's account and
		// home folder, which the assistant's provider needs neither of: it is
		// answered the command and the kind of failure, and the person reads
		// the full text here.
		t.a.line("mcp: " + path + ": " + fault.Message(err))
		kind := fault.KindOf(err)
		return errors.New(codes.General(codes.Code(kind)) + ": " + path + " failed (" + kind.String() + "); its full reason is on this computer's standard error, where the person reads it")
	}
	return errors.New(codes.General(codes.Code(fault.KindOf(err))) + ": " + path + ": " + fault.Message(err))
}

// runAnswer is the answer of a command that ran: the command line run, its
// output, the notes it wrote for a person, and, for a confirmed change,
// that it was done.
func runAnswer(cc *mcpCommandCall, extra []string, run mcpRun, confirmed bool) (string, error) {
	doc := map[string]any{"action": cc.path, "commandLine": commandLine(cc.words("", extra...)), "answer": withoutMembers(parsedOutput(run.stdout), cc.cover.omit)}
	if confirmed {
		doc["done"] = true
	}
	if next := linkNext[cc.path]; confirmed && next != "" {
		doc["next"] = next
	}
	if cc.cover.serverConfirm && !cc.has("confirm") {
		doc["next"] = `This is the server's preview; nothing changed. To make the change, call again with the same arguments and flags.confirm set to the confirm token it shows: that call is previewed and confirmed as any change.`
	}
	if run.cut {
		doc["truncated"] = "the command wrote more than one answer holds; read the rest with the read tools"
	}
	var notes []string
	for _, l := range strings.Split(run.stderr, "\n") {
		if l = strings.TrimSpace(strings.TrimPrefix(l, "nopacs: ")); l != "" && len(notes) < mcpMaxNotes {
			notes = append(notes, l)
		}
	}
	if len(notes) > 0 {
		doc["notes"] = notes
	}
	return boundedAnswer(doc)
}

// parsedOutput is a command's output as JSON when it is, else as text.
func parsedOutput(s string) any {
	s = strings.TrimSpace(s)
	var v any
	if json.Unmarshal([]byte(s), &v) == nil {
		return v
	}
	return s
}

// boundedAnswer writes an answer within what one answer may hold: what the
// thing changed held is left out first, then the command's own output.
func boundedAnswer(doc map[string]any) (string, error) {
	for _, drop := range []string{"", "current", "answer", "serverPreview"} {
		if drop != "" {
			if _, ok := doc[drop]; !ok {
				continue
			}
			doc[drop] = "left out: more than one answer holds; read it with the read tools"
		}
		b, err := json.Marshal(doc)
		if err != nil {
			return "", errors.New("INTERNAL: an answer could not be written as JSON")
		}
		if len(b) <= mcpMaxResult-1024 {
			return string(b), nil
		}
	}
	return "", errors.New("INTERNAL: the answer is longer than one answer may be")
}

// cappedBuffer keeps what is written up to max bytes and drops the rest,
// so a command that writes without end holds no more memory.
type cappedBuffer struct {
	b   bytes.Buffer
	max int
	cut bool
}

// Write keeps what fits and reports every byte written, so the command is
// not failed for output nobody reads.
func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := c.max - c.b.Len(); room < len(p) {
		c.cut = true
		if room > 0 {
			c.b.Write(p[:room])
		}
		return len(p), nil
	}
	return c.b.Write(p)
}

// String returns what was kept.
func (c *cappedBuffer) String() string { return c.b.String() }
