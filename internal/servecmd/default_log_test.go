// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"encoding/json"
	stdlog "log"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// defaultLineMessage is the warning defaultLine writes through slog's
// default logger, as a package with no logger of its own to hand does.
const defaultLineMessage = "servecmd test: a line through the default logger"

// defaultLine runs in a child: it waits until serve has replaced slog's
// default logger (or ten seconds have passed, so a serve that never
// replaces it is still shown), then warns through it, and writes one line
// through the standard log package, which must stay where it wrote.
func defaultLine() {
	initial := slog.Default()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if slog.Default() != initial {
			break
		}
	}
	slog.Warn(defaultLineMessage, "attribute", "EchoTime")
	stdlog.Print("servecmd test: a line of the standard log package")
}

// TestTheDefaultLoggersLinesGoToTheServersLog guards that serve routes
// slog's default logger into the server's own log: a warning a package
// writes through it comes out as a JSON line with its message, level and
// fields, not as a text line on standard error past the log's format, file
// and syslog; the standard log package, whose free text the log's schema
// does not take, keeps writing text where it wrote before.
func TestTheDefaultLoggersLinesGoToTheServersLog(t *testing.T) {
	dir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
	c := startChildEnv(t, []string{childDefaultLineEnv + "=1"}, "serve", "--data-dir", dir)
	waitServing(t, dir, c)

	deadline := time.Now().Add(15 * time.Second)
	for {
		text := c.logText()
		if strings.Contains(text, defaultLineMessage) && strings.Contains(text, "a line of the standard log package") {
			for line := range strings.SplitSeq(text, "\n") {
				switch {
				case strings.Contains(line, defaultLineMessage):
					var got map[string]any
					if err := json.Unmarshal([]byte(line), &got); err != nil {
						t.Fatalf("the default logger's warning is not a line of the server's JSON log: %q", line)
					}
					if got["msg"] != defaultLineMessage || got["level"] != "WARN" || got["attribute"] != "EchoTime" {
						t.Fatalf("the default logger's warning is %v, want its message, WARN and its attribute", got)
					}
				case strings.Contains(line, "a line of the standard log package"):
					if json.Valid([]byte(line)) {
						t.Fatalf("the standard log package's line was turned into a JSON line: %q", line)
					}
				}
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the lines never reached the output:\n%s", text)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
