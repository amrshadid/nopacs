// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/charset"
	"github.com/amrshadid/go-dicom/config"

	"github.com/amrshadid/nopacs/internal/obs"
)

// libraryLine runs in a child: it waits until serve has replaced the DICOM
// library's global logger (or ten seconds have passed, so a serve that
// never replaces it is still shown), then has the library warn through it.
func libraryLine() {
	initial := config.GetLogger()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if config.GetLogger() != initial {
			break
		}
	}
	// A character set the library does not know is read as its default,
	// with a warning through the global logger.
	_, _ = charset.ConvertEncodings([]string{"ISO_IR 999"})
}

// TestTheLibrarysGlobalLinesGoToTheServersLog guards that serve routes the
// DICOM library's global logger into the server's own log: a warning the
// library writes where no context carries the server's logger comes out as
// a JSON line of the log's schema, not as a text line on standard error
// past the log's format, file and syslog.
func TestTheLibrarysGlobalLinesGoToTheServersLog(t *testing.T) {
	dir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
	c := startChildEnv(t, []string{childLibraryLineEnv + "=1"}, "serve", "--data-dir", dir)
	waitServing(t, dir, c)

	deadline := time.Now().Add(15 * time.Second)
	for {
		text := c.logText()
		if strings.Contains(text, "Unknown encoding") {
			for line := range strings.SplitSeq(text, "\n") {
				if !strings.Contains(line, "Unknown encoding") {
					continue
				}
				var got map[string]any
				if err := json.Unmarshal([]byte(line), &got); err != nil {
					t.Fatalf("the library's warning is not a line of the server's JSON log: %q", line)
				}
				if got["msg"] != obs.LibraryMessage || got["level"] != "WARN" {
					t.Fatalf("the library's warning is %v, want the message %q at WARN", got, obs.LibraryMessage)
				}
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the library's warning never reached the server's log:\n%s", text)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
