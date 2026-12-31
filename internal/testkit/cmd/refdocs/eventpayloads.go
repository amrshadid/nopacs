// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// protoField is one field of a message in the contract, with the comment
// written above it.
type protoField struct {
	name, typ, comment string
}

// protoMessage is one top-level message of the contract: the comment above
// it and its fields, a oneof's members included. Nested messages and enums
// are left out; the page names their type only.
type protoMessage struct {
	comment string
	fields  []protoField
}

var (
	messageStart = regexp.MustCompile(`^message (\w+) \{`)
	fieldLine    = regexp.MustCompile(`^\s+((?:repeated |optional )?(?:map<[^>]+>|[\w.]+)) (\w+) = \d+`)
)

// readMessages reads every top-level message of every .proto file under
// api/proto/nopacs/v1. The generated Go code keeps no comments, and the
// contract's comments are the one place that says what a payload field
// holds, so the events page reads them from there rather than say it twice.
func readMessages(root string) (map[string]*protoMessage, error) {
	files, err := filepath.Glob(filepath.Join(root, "api", "proto", "nopacs", "v1", "*.proto"))
	if err != nil {
		return nil, err
	}
	out := map[string]*protoMessage{}
	for _, f := range files {
		text, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		parseMessages(string(text), out)
	}
	return out, nil
}

// parseMessages adds the top-level messages of one proto file's text to out.
// A blank line ends a comment, so a comment belongs to the declaration right
// below it.
func parseMessages(text string, out map[string]*protoMessage) {
	var comment []string
	var cur *protoMessage
	skip := 0 // depth inside a nested message or enum, which is not listed
	for _, line := range strings.Split(text, "\n") {
		trim := strings.TrimSpace(line)
		switch {
		case cur == nil:
			if m := messageStart.FindStringSubmatch(line); m != nil {
				cur = &protoMessage{comment: strings.Join(comment, " ")}
				out[m[1]] = cur
				if strings.HasSuffix(trim, "}") {
					cur = nil // Empty, and ended on its own line.
				}
			}
			if strings.HasPrefix(trim, "//") {
				comment = append(comment, strings.TrimSpace(strings.TrimPrefix(trim, "//")))
			} else {
				comment = comment[:0]
			}
		case skip > 0:
			skip += strings.Count(line, "{") - strings.Count(line, "}")
		case strings.HasPrefix(line, "}"):
			cur = nil
			comment = comment[:0]
		case strings.HasPrefix(trim, "//"):
			comment = append(comment, strings.TrimSpace(strings.TrimPrefix(trim, "//")))
		case strings.HasPrefix(trim, "message ") || strings.HasPrefix(trim, "enum "):
			skip = strings.Count(line, "{") - strings.Count(line, "}")
			comment = comment[:0]
		default:
			if m := fieldLine.FindStringSubmatch(line); m != nil && !strings.HasPrefix(trim, "reserved") {
				cur.fields = append(cur.fields, protoField{name: m[2], typ: m[1], comment: strings.Join(comment, " ")})
			}
			comment = comment[:0]
		}
	}
}

// eventPayloads maps each event type's suffix (RECEPTION_STEP) to the name of
// the message its payload field holds, read from the oneof of Event: the
// field of a type is named for it, in lower case.
func eventPayloads(msgs map[string]*protoMessage) (map[string]string, error) {
	ev, ok := msgs["Event"]
	if !ok {
		return nil, fmt.Errorf("the message Event is not in the contract")
	}
	out := map[string]string{}
	for _, f := range ev.fields {
		out[strings.ToUpper(f.name)] = f.typ
	}
	return out, nil
}

// renderPayloads lists, for each payload message the event types use, its
// comment and its fields. The messages come in the order of their first event
// type, so the section reads in the table's order.
func renderPayloads(types []string, payload map[string]string, msgs map[string]*protoMessage) (string, error) {
	var order []string
	seen := map[string]bool{}
	users := map[string][]string{}
	for _, t := range types {
		m, ok := payload[t]
		if !ok {
			return "", fmt.Errorf("%s has no payload field in Event", t)
		}
		users[m] = append(users[m], t)
		if !seen[m] {
			seen[m] = true
			order = append(order, m)
		}
	}
	var b strings.Builder
	b.WriteString("\n## Payloads\n\n" +
		"The field named for the event's type holds its payload, and only that one is set. A message here names its\n" +
		"fields as the contract does; the JSON encoding of a webhook body writes them in camelCase\n" +
		"([events](../api/events.md#the-json-encoding)).\n")
	for _, m := range order {
		msg, ok := msgs[m]
		if !ok {
			return "", fmt.Errorf("the message %s is not in the contract", m)
		}
		sort.Strings(users[m])
		fmt.Fprintf(&b, "\n### %s\n\n", m)
		names := make([]string, len(users[m]))
		for i, u := range users[m] {
			names[i] = "`" + u + "`"
		}
		fmt.Fprintf(&b, "Carried by %s.", strings.Join(names, ", "))
		if msg.comment != "" {
			fmt.Fprintf(&b, " %s", cell(msg.comment))
		}
		b.WriteString("\n\n")
		if len(msg.fields) == 0 {
			b.WriteString("It has no fields.\n")
			continue
		}
		b.WriteString("| Field | Type | Meaning |\n|---|---|---|\n")
		for _, f := range msg.fields {
			fmt.Fprintf(&b, "| `%s` | `%s` | %s |\n", f.name, f.typ, cell(f.comment))
		}
	}
	return b.String(), nil
}
