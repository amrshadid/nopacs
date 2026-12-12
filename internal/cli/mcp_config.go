// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/fault"
)

// mcpFormats are the shapes "mcp config" prints, in the order the help lists
// them.
var mcpFormats = []string{"servers-json", "entry-json", "toml", "command"}

// newMCPConfig builds "nopacs mcp config".
func (a *app) newMCPConfig() *cobra.Command {
	var format string
	cmd := &cobra.Command{
		Use:   "config --format FORMAT --context NAME",
		Short: "Print the text that tells an assistant's host to start this program with a context",
		Long: `Print, in the shape a host's settings take, the entry that starts "nopacs mcp"
with a context. The formats:

  servers-json  the "mcpServers" object a settings file holds: paste its
                "nopacs" member into the host's existing "mcpServers" object
  entry-json    one server as a JSON object with its name, for a host whose
                add command takes the server as JSON
  toml          a [mcp_servers.nopacs] table, for a host that reads TOML
  command       the program and its arguments, shell-quoted, to put after a
                host's own add command (after its "--", for example)

Each holds this program's absolute path (a host starts programs without your
shell's search path) and the context's name; none holds a key or a secret,
since the context names its key file.

The context must exist and its key must be masked, the one kind of key "nopacs
mcp" serves; the command asks the server and refuses otherwise, naming how to
make one. It writes no file: you paste or run what it prints.`,
		Example: `  nopacs mcp config --format servers-json --context lab-agent
  nopacs mcp config --format toml --context lab-agent
  nopacs mcp config --format command --context lab-agent`,
		Args: noArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			if !isMCPFormat(format) {
				return fault.New(fault.Invalid, "--format is one of "+strings.Join(mcpFormats, ", "))
			}
			if !cmd.Flags().Changed("context") {
				return fault.New(fault.Invalid, "give --context NAME: the entry starts \"nopacs mcp\" with that context, which must hold a masked key (nopacs key create --masked --holder NAME)")
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			if _, err := maskedKeyID(ctx, c, cmd); err != nil {
				return err
			}
			exe, err := a.executablePath()
			if err != nil {
				return err
			}
			text, where, err := mcpSnippet(format, exe, a.opts.context)
			if err != nil {
				return fault.Wrap(fault.Internal, err, "writing the entry: "+err.Error())
			}
			a.line(where)
			return a.write(func(w io.Writer) error {
				_, err := io.WriteString(w, text)
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&format, "format", "", "the shape to print: "+strings.Join(mcpFormats, ", "))
	_ = cmd.MarkFlagRequired("format")
	return cmd
}

// isMCPFormat reports whether f is a shape "mcp config" prints.
func isMCPFormat(f string) bool {
	for _, x := range mcpFormats {
		if x == f {
			return true
		}
	}
	return false
}

// executablePath is the absolute path of the running program with symbolic
// links resolved, as a host must be given it.
func (a *app) executablePath() (string, error) {
	get := a.env.Executable
	if get == nil {
		get = os.Executable
	}
	p, err := get()
	if err != nil {
		return "", fault.Wrap(fault.Internal, err, "finding this program's path: "+err.Error())
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	if !filepath.IsAbs(p) {
		if p, err = filepath.Abs(p); err != nil {
			return "", fault.Wrap(fault.Internal, err, "finding this program's path: "+err.Error())
		}
	}
	return p, nil
}

// mcpSnippet is the text of format that starts exe as "mcp --context name",
// and a line saying where such text usually goes. The shapes are the ones
// hosts document: the "mcpServers" object of a JSON settings file, one named
// server as JSON, a [mcp_servers.NAME] TOML table, and a shell command line.
func mcpSnippet(format, exe, context string) (text, where string, err error) {
	args := []string{"mcp", "--context", context}
	switch format {
	case "command":
		words := []string{shellQuote(exe)}
		for _, w := range args {
			words = append(words, shellQuote(w))
		}
		return strings.Join(words, " ") + "\n", "put this after the \"--\" of a host's own add-server command", nil
	case "entry-json":
		doc, err := marshalNoEscape(map[string]any{"name": "nopacs", "type": "stdio", "command": exe, "args": args}, "")
		if err != nil {
			return "", "", err
		}
		return doc, "give this to a host's add-server command that takes the server as JSON", nil
	case "servers-json":
		doc, err := marshalNoEscape(map[string]any{"mcpServers": map[string]any{"nopacs": map[string]any{"type": "stdio", "command": exe, "args": args}}}, "  ")
		if err != nil {
			return "", "", err
		}
		return doc, "paste the \"nopacs\" member into the \"mcpServers\" object of the host's settings file, then restart the host", nil
	case "toml":
		q, err := json.Marshal(exe) // a JSON string is a TOML basic string
		if err != nil {
			return "", "", err
		}
		list, err := marshalNoEscape(args, "")
		if err != nil {
			return "", "", err
		}
		return "[mcp_servers.nopacs]\ncommand = " + string(q) + "\nargs = " + strings.TrimSpace(list) + "\n",
			"add this table to the host's TOML settings file, then restart the host", nil
	}
	return "", "", fmt.Errorf("no such format %q", format)
}

// marshalNoEscape writes v as JSON without turning < > & into escapes, so a
// path or name reads as written; indent is the indent, empty for one line.
func marshalNoEscape(v any, indent string) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if indent != "" {
		enc.SetIndent("", indent)
	}
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return b.String(), nil
}
