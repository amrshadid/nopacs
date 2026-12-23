// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// enumComments reads the comment above each value of the enum named enum in a
// proto file's text. The generated Go code keeps the values but not their
// comments, and the contract's comment is the one place that says what an
// event type is, so the page reads it from there rather than say it twice.
func enumComments(proto, enum string) (map[string]string, error) {
	start := regexp.MustCompile(`^enum ` + regexp.QuoteMeta(enum) + ` \{`)
	value := regexp.MustCompile(`^\s+([A-Z][A-Z0-9_]*) = \d+;`)
	out := map[string]string{}
	var comment []string
	inside := false
	sc := bufio.NewScanner(strings.NewReader(proto))
	for sc.Scan() {
		line := sc.Text()
		switch {
		case !inside:
			inside = start.MatchString(line)
		case strings.HasPrefix(line, "}"):
			return out, nil
		case strings.HasPrefix(strings.TrimSpace(line), "//"):
			comment = append(comment, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "//")))
		default:
			if m := value.FindStringSubmatch(line); m != nil {
				out[m[1]] = strings.Join(comment, " ")
			}
			comment = nil
		}
	}
	return nil, fmt.Errorf("the enum %s is not in the proto file", enum)
}

// renderEvents lists the event types of the contract: the generated enum's
// values, each with the contract's comment.
func renderEvents(root string) (string, error) {
	text, err := os.ReadFile(filepath.Join(root, "api", "proto", "nopacs", "v1", "monitor.proto"))
	if err != nil {
		return "", err
	}
	comments, err := enumComments(string(text), "EventType")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("A tenant's events are its live feed: `nopacs tenant watch <tenant>` and `MonitorService.Watch` follow them, and\n" +
		"`--type` (`types` in the call) keeps only the types named. An event is written in the same transaction as the\n" +
		"change it reports, and is kept for the tenant's `events.retention`. A client skips an event of a type it does\n" +
		"not know and takes its cursor, so a type added in a later version breaks no client. How to follow them (the\n" +
		"webhook and the feed, order, duplicates, resuming, a masked key's view, the JSON encoding) is in\n" +
		"[Events](../api/events.md).\n\n" +
		"An event that names a patient, a study or a series carries their stable ids beside the labels (`patient_id`,\n" +
		"`study_id`, `series_id`; a move's `from_patient_id` and `to_patient_id`), read from the catalog when the event is\n" +
		"written: a relabel and a move keep them, so a platform follows the data by them, and an id is empty only when\n" +
		"the catalog held no row under the labels then (a reception not yet identified).\n\n" +
		"The installation has a feed of its own, which `nopacs tenant watch --installation` and `MonitorService.Watch` with\n" +
		"`installation_feed` follow, and the installation's webhooks deliver: `KEY_CHANGED`, `GRANT_CHANGED` and\n" +
		"`TENANT_CHANGED`, each written with the audit entry of its change, `CONFIG_CHANGED` for the installation's\n" +
		"settings and webhooks, and a copy of every tenant's `CONFIG_CHANGED`. It is kept for the installation's\n" +
		"`events.retention`, and only the installation's admin reads it. A stream of every tenant ends, with an error that\n" +
		"names the tenant, when one tenant's history is renewed (a rebuild replaced its catalog, or a restore); the client\n" +
		"opens it again. A tenant whose creation was interrupted and whose database is down when the server starts has no\n" +
		"event of its own for that: it is seen only through the types below (`TENANT_CHANGED` for its creation and, once\n" +
		"it is ready or failed, for the change of state), and the status shows it unreachable meanwhile.\n\n" +
		"| Event type | Number | Payload | What it reports |\n|---|---|---|---|\n")
	msgs, err := readMessages(root)
	if err != nil {
		return "", err
	}
	payload, err := eventPayloads(msgs)
	if err != nil {
		return "", err
	}
	var types []string
	for n := int32(0); int(n) < len(v1.EventType_name); n++ {
		name, ok := v1.EventType_name[n]
		if !ok {
			return "", fmt.Errorf("the event type numbers are not consecutive at %d", n)
		}
		if n == 0 {
			continue // Never answered by the server.
		}
		text, ok := comments[name]
		if !ok || text == "" {
			return "", fmt.Errorf("%s has no comment in monitor.proto", name)
		}
		short := strings.TrimPrefix(name, "EVENT_TYPE_")
		pm, ok := payload[short]
		if !ok {
			return "", fmt.Errorf("%s has no payload field in the message Event", name)
		}
		types = append(types, short)
		fmt.Fprintf(&b, "| `%s` | %d | [%s](#%s) | %s |\n", short, n, pm, strings.ToLower(pm), cell(text))
	}
	section, err := renderPayloads(types, payload, msgs)
	if err != nil {
		return "", err
	}
	b.WriteString(section)
	return b.String(), nil
}
