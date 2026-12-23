// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"strings"

	"github.com/spf13/cobra"
)

// fieldFlags says which flags set each field of a request: the path the
// server names a field by (sender.dimse.port) maps to the flags the person
// types for it. A command keeps its table beside its flags, and a test walks
// every table to flags the command has.
type fieldFlags map[string][]string

// fieldFlagsKey is the annotation of a command that holds its fieldFlags as
// JSON, with the request's prefix already on each path.
const fieldFlagsKey = "field-flags"

// setFieldFlags records on cmd the table of its request: each path of table
// is named by the server with prefix in front of it, or bare when prefix is
// empty.
func setFieldFlags(cmd *cobra.Command, prefix string, table fieldFlags) {
	full := make(fieldFlags, len(table))
	if prefix != "" {
		prefix += "."
	}
	for path, flags := range table {
		full[prefix+path] = flags
	}
	b, err := json.Marshal(full)
	if err != nil {
		// A map of strings always encodes; leaving the table out only keeps the
		// server's own words.
		return
	}
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[fieldFlagsKey] = string(b)
}

// fieldFlagsOf returns the table setFieldFlags recorded on cmd, nil when
// there is none.
func fieldFlagsOf(cmd *cobra.Command) fieldFlags {
	if cmd == nil || cmd.Annotations[fieldFlagsKey] == "" {
		return nil
	}
	var t fieldFlags
	if err := json.Unmarshal([]byte(cmd.Annotations[fieldFlagsKey]), &t); err != nil {
		return nil
	}
	return t
}

// flagList words flags as a person typed them: "--port", "--a or --b",
// "--a, --b or --c".
func flagList(flags []string) string {
	words := make([]string, len(flags))
	for i, f := range flags {
		words[i] = "--" + f
	}
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " or " + words[len(words)-1]
}

// pathByte says whether c may be part of a field path or of the word that
// continues one.
func pathByte(c byte) bool {
	return c == '_' || c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// withFlagNames puts the flags of cmd in place of the field paths the server
// named in text, so the line says what the person typed: "--port" for
// "sender.dimse.port". A path is replaced only as a whole: not inside a longer
// path ("sender.dimse.port.x"), and not inside a word.
func withFlagNames(cmd *cobra.Command, text string) string {
	table := fieldFlagsOf(cmd)
	if len(table) == 0 {
		return text
	}
	var out strings.Builder
	quoted := false
	for i := 0; i < len(text); {
		// Text between double quotes is a value the person gave or a server
		// echoed (a URL, a name), never a field path: it is copied as it is.
		if text[i] == '"' {
			quoted = !quoted
		}
		best, flags := "", []string(nil)
		if !quoted && (i == 0 || !pathByte(text[i-1]) && text[i-1] != '.') {
			for path, f := range table {
				if len(path) > len(best) && strings.HasPrefix(text[i:], path) && endsPath(text[i+len(path):]) && (strings.Contains(path, ".") || bareFieldAt(text, i, len(path))) {
					best, flags = path, f
				}
			}
		}
		if best == "" {
			out.WriteByte(text[i])
			i++
			continue
		}
		out.WriteString(flagList(flags))
		i += len(best)
	}
	return out.String()
}

// bareFieldAt says whether a path of one word (no dot) at text[i:i+n] stands as
// a field's name: at the start of the message or of a clause, and followed by a
// colon, as "networks: lists at most 64 networks" names the field. The same
// word in the middle of a sentence is English and stays as it is.
func bareFieldAt(text string, i, n int) bool {
	if i+n >= len(text) || text[i+n] != ':' {
		return false
	}
	before := strings.TrimRight(text[:i], " ")
	return before == "" || strings.ContainsRune(",;.:(\n", rune(before[len(before)-1]))
}

// endsPath says whether rest, the text after a path, ends it: it does not go
// on with a word byte or with a dot and another name.
func endsPath(rest string) bool {
	if rest == "" {
		return true
	}
	if pathByte(rest[0]) {
		return false
	}
	return rest[0] != '.' || len(rest) == 1 || !pathByte(rest[1])
}
