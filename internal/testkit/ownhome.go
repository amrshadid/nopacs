// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"fmt"
	"os"
	"testing"
)

// commandLineSettings are the variables the command line reads as its own
// settings, and the base of its file of contexts. The variables that steer
// the tests themselves (NOPACS_TEST_*, NOPACS_PYTHON, ...) are not among them.
var commandLineSettings = []string{
	"NOPACS_SERVER", "NOPACS_KEY", "NOPACS_CA_FILE", "NOPACS_CONFIG", "NOPACS_CONTEXT",
	"NOPACS_DATA_DIR", "NOPACS_TLS_CLIENT_CERT", "NOPACS_TLS_CLIENT_KEY", "XDG_CONFIG_HOME",
}

// RunWithOwnHome runs m with a home directory of its own and none of the
// person's command line settings, and returns m's exit status; a package's
// TestMain calls it. A test that gives the command line no HOME makes it look
// for the file of contexts in the real home directory: on a computer whose
// current context names a live server, the test would call that server with
// the person's key, and its answer would decide the test. Each test talks
// only to the servers it starts.
func RunWithOwnHome(m *testing.M) int {
	home, err := os.MkdirTemp("", "nopacs-test-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(home) }()
	for _, name := range commandLineSettings {
		_ = os.Unsetenv(name)
	}
	// HOME on Unix, USERPROFILE and AppData on Windows: the places the
	// command line and os.UserHomeDir read.
	for _, name := range []string{"HOME", "USERPROFILE", "AppData"} {
		if err := os.Setenv(name, home); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return m.Run()
}
