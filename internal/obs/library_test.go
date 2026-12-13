// SPDX-License-Identifier: Apache-2.0

package obs

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/charset"
	"github.com/amrshadid/go-dicom/config"
)

// lines decodes every JSON line written to buf.
func lines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for l := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("a line is not JSON: %q: %v", l, err)
		}
		out = append(out, m)
	}
	return out
}

// TestTheLibrarysGlobalLinesJoinTheLog guards that a line the DICOM library
// writes through its global logger, where no context carries the server's,
// reaches the server's JSON log under one constant message with the
// library's words in a registered field, and not standard error as text.
// It is not parallel: it sets the library's global logger.
func TestTheLibrarysGlobalLinesJoinTheLog(t *testing.T) {
	var buf bytes.Buffer
	previous := config.GetLogger()
	config.SetLogger(LibraryLogger(NewLogger(&buf, LogOptions{})))
	t.Cleanup(func() { config.SetLogger(previous) })

	// A character set the library does not know is read as its default,
	// with a warning through the global logger.
	if _, err := charset.ConvertEncodings([]string{"ISO_IR 999"}); err != nil {
		t.Fatalf("converting an unknown character set: %v", err)
	}
	got := lines(t, &buf)
	if len(got) != 1 {
		t.Fatalf("the library's warning wrote %d lines to the server's log, want 1: %q", len(got), buf.String())
	}
	line := got[0]
	if line["msg"] != LibraryMessage || line["level"] != "WARN" {
		t.Errorf("the line is %v, want the message %q at WARN", line, LibraryMessage)
	}
	text, _ := line[LibraryTextKey].(string)
	if !strings.Contains(text, "Unknown encoding") || !strings.Contains(text, "module=charset") {
		t.Errorf("%s = %q, want the library's message and its attributes", LibraryTextKey, text)
	}
	if len(line) != 4 {
		t.Errorf("the line carries %v; want time, level, msg and %s only, as a library's keys are not registered", line, LibraryTextKey)
	}
}

// TestALibraryLineKeepsItsLevelAndShape guards the levels a library line is
// written at (Info and Debug only when the server writes debug lines, as
// the library's Info lines describe each step of a read) and that bound
// attributes and groups are folded into the one text field.
func TestALibraryLineKeepsItsLevelAndShape(t *testing.T) {
	t.Parallel()
	var info, debug bytes.Buffer
	atInfo := LibraryLogger(NewLogger(&info, LogOptions{}))
	atDebug := LibraryLogger(NewLogger(&debug, LogOptions{Level: slog.LevelDebug}))
	for _, l := range []*slog.Logger{atInfo, atDebug} {
		l.Debug("step", "n", 1)
		l.Info("read a tag")
		l.With("module", "reader").WithGroup("tag").Error("bad length", "group", 8, slog.Group("at", "offset", 12))
	}

	gotInfo := lines(t, &info)
	if len(gotInfo) != 1 || gotInfo[0]["level"] != "ERROR" {
		t.Fatalf("a server at info wrote %v; want the error line alone", gotInfo)
	}
	want := "bad length module=reader tag.group=8 tag.at.offset=12"
	if got := gotInfo[0][LibraryTextKey]; got != want {
		t.Errorf("%s = %q, want %q", LibraryTextKey, got, want)
	}
	gotDebug := lines(t, &debug)
	if len(gotDebug) != 3 {
		t.Fatalf("a server at debug wrote %d lines, want 3: %v", len(gotDebug), gotDebug)
	}
	for i, level := range []string{"DEBUG", "INFO", "ERROR"} {
		if gotDebug[i]["level"] != level || gotDebug[i]["msg"] != LibraryMessage {
			t.Errorf("line %d is %v, want %s under %q", i, gotDebug[i], level, LibraryMessage)
		}
	}
	if got := gotDebug[0][LibraryTextKey]; got != "step n=1" {
		t.Errorf("%s = %q, want %q", LibraryTextKey, got, "step n=1")
	}
}
