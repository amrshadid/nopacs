// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"sort"
	"strings"

	"github.com/amrshadid/nopacs/internal/obs"
	"github.com/amrshadid/nopacs/internal/testkit/logschema"
)

// fieldKindMeanings says what each kind of a field's value is, in the order the
// page lists them. The names are the registry's own.
var fieldKindMeanings = []struct {
	kind    obs.FieldKind
	meaning string
}{
	{obs.KindLabel, "A name an administrator chose, or an archive label of a patient, study or series."},
	{obs.KindID, "An identifier the server made or read from its own records. Never a secret."},
	{obs.KindCount, "A whole number: a count, a size in bytes, a sequence number, a port or a status."},
	{obs.KindDuration, "A length of time."},
	{obs.KindTime, "A moment."},
	{obs.KindProgramText, "Words the program wrote itself, never a value from a file or a person."},
	{obs.KindErrorText, "The text of an error. It may quote a value that came from a file or a person through a library's error: the least trusted kind."},
	{obs.KindAddress, "A network address, a host name or an application entity title of a peer."},
	{obs.KindPeerUID, "A unique identifier of the standard or of a vendor that a peer sent, left out when it is not written as one."},
	{obs.KindPath, "A path or folder the installation was configured with."},
	{obs.KindBoolean, "True or false."},
	{obs.KindState, "One word of a fixed set the program defines."},
}

// event is one distinct line the server can write: its message, its level and
// the package that writes it.
type event struct {
	message, level, pkg string
}

// renderLog writes the log reference from the registry of fields and from a
// scan of every log call in the tree. It fails on a call the schema does not
// allow, so a page is never written from a tree the test of the schema would
// refuse.
func renderLog(root string) (string, error) {
	calls, err := logschema.Scan(root)
	if err != nil {
		return "", err
	}
	seen := map[event]bool{}
	var events []event
	for _, c := range calls {
		if len(c.Problems) > 0 {
			return "", fmt.Errorf("%s:%d: %s", c.File, c.Line, strings.Join(c.Problems, "; "))
		}
		for _, k := range c.Keys {
			if _, ok := obs.LookupField(k); !ok {
				return "", fmt.Errorf("%s:%d: the key %q is not in the registry of log fields", c.File, c.Line, k)
			}
		}
		if c.With {
			continue
		}
		e := event{c.Message, c.Level, c.Package}
		if !seen[e] {
			seen[e] = true
			events = append(events, e)
		}
	}
	// The lines the log writes of itself, which no log call holds.
	for _, o := range obs.OwnEvents() {
		for _, k := range o.Keys {
			if _, ok := obs.LookupField(k); !ok {
				return "", fmt.Errorf("the log's own line %q carries %q, which is not in the registry of log fields", o.Message, k)
			}
		}
		if e := (event{o.Message, o.Level, "internal/obs"}); !seen[e] {
			seen[e] = true
			events = append(events, e)
		}
	}
	sort.Slice(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if a.message != b.message {
			return a.message < b.message
		}
		if a.level != b.level {
			return a.level < b.level
		}
		return a.pkg < b.pkg
	})

	var b strings.Builder
	b.WriteString("What a line of the server's log holds, every event it can write and every field a line can carry. The server writes\n" +
		"the log to standard error, and when asked to a rotated file and a syslog server ([Where the server's log goes](../operate/logging.md)),\n" +
		"as one JSON object per line (`--log-format json`, the default) or as `key=value` pairs\n" +
		"(`--log-format text`). A line is the time, the level, the message, then its fields:\n\n" +
		"```json\n" +
		"{\"time\":\"2026-12-12T10:15:00.123456+01:00\",\"level\":\"INFO\",\"msg\":\"server: listening on the network\",\"address\":\"[::]:8443\",\"tls\":true,\"max_connections\":1024}\n" +
		"```\n\n" +
		"The message is the name of the event: a constant, in words, usually \"component: what happened\". It never holds a\n" +
		"value that varies; the value is a field. A search for an event is a search for its message.\n\n")

	b.WriteString("## Mapping to OpenTelemetry\n\n" +
		"The fields of a line map one to one onto the OpenTelemetry Logs Data Model, so a\n" +
		"collector needs no parsing rule beyond the names below. The server links no OpenTelemetry library.\n\n" +
		"| Line | OpenTelemetry | Note |\n|---|---|---|\n" +
		"| `time` | `Timestamp` | When the line was written. |\n" +
		"| `level` | `SeverityText` and `SeverityNumber` | `DEBUG` 5, `INFO` 9, `WARN` 13, `ERROR` 17. |\n" +
		"| `msg` | `EventName` and `Body` | The same constant text serves as the class of the event and as its body. |\n" +
		"| every other field | `Attributes` | The keys below. A collector adds the `Resource` (the service and its host). |\n\n")

	b.WriteString("## Levels\n\n| Level | Meaning |\n|---|---|\n" +
		"| `DEBUG` | Detail for a person looking into one problem: a message went by, a step began. Off by default (`--log-level`). |\n" +
		"| `INFO` | Something the server did or something that changed that an administrator may want to know: a listener opened, a job ended, a request was served. |\n" +
		"| `WARN` | Something went wrong or is close to wrong and the server went on: a retry, a dropped notice, a limit that is too low, a refusal. Someone should look. |\n" +
		"| `ERROR` | Something failed and what it was doing did not complete, or data may be at risk: a panic recovered, a check that failed, a close that did not finish. Someone must look. |\n\n")

	b.WriteString("## Fields\n\n" +
		"A log call may carry only a key from this list; a test of the tree refuses any other, so a field's meaning is written\n" +
		"down before a line can carry it. The kinds are below the table.\n\n" +
		"| Field | Kind | Meaning |\n|---|---|---|\n")
	for _, f := range obs.Fields() {
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", f.Key, f.Kind, cell(f.Meaning))
	}
	b.WriteString("\n### Kinds of value\n\n| Kind | Meaning |\n|---|---|\n")
	for _, k := range fieldKindMeanings {
		fmt.Fprintf(&b, "| %s | %s |\n", k.kind, cell(k.meaning))
	}
	b.WriteString("\nA field of the kind `error text` is the place a line is most likely to carry text that came from outside the program; a rule that\n" +
		"masks or drops a column in a log pipeline starts there. An attribute named `authorization` is always written as\n" +
		"`[hidden]`.\n\n")

	varies := false
	fmt.Fprintf(&b, "## Events\n\nEvery line the server can write, by message, with its level and the package that writes it. %d events.\n\n"+
		"| Message | Level | Package |\n|---|---|---|\n", len(events))
	for _, e := range events {
		lvl := strings.ToLower(e.level)
		if e.level == "varies" {
			varies = true
		}
		fmt.Fprintf(&b, "| %s | %s | `%s` |\n", codeSpan(e.message), lvl, e.pkg)
	}
	if varies {
		b.WriteString("\nA level of `varies` is chosen when the line is written, from the outcome of what it reports.\n")
	}
	return b.String(), nil
}

// codeSpan writes s as a Markdown code span inside a table cell, with longer
// fences when s holds a backtick or a pipe.
func codeSpan(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "|", `\|`), "\n", " ")
	if !strings.Contains(s, "`") {
		return "`" + s + "`"
	}
	return "`` " + s + " ``"
}
