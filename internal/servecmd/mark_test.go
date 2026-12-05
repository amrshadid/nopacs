// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// TestMarkIsNotPrintedToANonTerminal guards the logs: when standard error is
// not a terminal (a service manager, a container, a file) the server writes
// nothing before its log, so every line a log shipper reads is a log record.
func TestMarkIsNotPrintedToANonTerminal(t *testing.T) {
	var errb bytes.Buffer
	printMark(Options{Stderr: &errb, Getenv: func(string) string { return "" }}, serveFlags{dataDir: t.TempDir(), listen: "127.0.0.1:1"})
	if errb.Len() != 0 {
		t.Errorf("a non-terminal stderr received %q", errb.String())
	}
}

// TestWriteMarkNamesTheVersionAndTheAddresses guards what a person starting
// the server by hand reads: the mark, the name, the version, the local
// socket and the network address when there is one, with color only when
// asked.
func TestWriteMarkNamesTheVersionAndTheAddresses(t *testing.T) {
	var plain, colored bytes.Buffer
	f := serveFlags{dataDir: "/data", listen: "127.0.0.1:8443", tlsCert: "c.pem"}
	writeMark(&plain, false, f)
	writeMark(&colored, true, f)
	// The socket is shown as the operating system spells its path.
	socket := "local socket " + filepath.Join("/data", "run", "nopacs.sock")
	for _, want := range []string{"NoPACs", "medical imaging archive", "version ", "━━━━ · ━━━━", "╱", socket, "network      https://127.0.0.1:8443"} {
		if !strings.Contains(plain.String(), want) {
			t.Errorf("the mark lacks %q:\n%s", want, plain.String())
		}
	}
	if strings.Contains(plain.String(), "\x1b") {
		t.Errorf("the plain mark has an escape sequence: %q", plain.String())
	}
	if !strings.Contains(colored.String(), "\x1b[31m") {
		t.Errorf("the colored mark has no red section line: %q", colored.String())
	}
	var local bytes.Buffer
	writeMark(&local, false, serveFlags{dataDir: "/data"})
	if strings.Contains(local.String(), "network") {
		t.Errorf("a server with no network address printed one:\n%s", local.String())
	}
}
