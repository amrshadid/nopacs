// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/localsock"
)

// TestInitRefusesALongSocketPath guards init on a data directory whose
// local socket path is longer than a system accepts: it is refused with the
// words serve and the command line use, before anything is made, rather than
// making an installation that cannot be served or reached.
func TestInitRefusesALongSocketPath(t *testing.T) {
	parent, err := os.MkdirTemp("", "mgc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(parent) })
	dir := filepath.Join(parent, strings.Repeat("d", localsock.MaxPathLength))
	_, err = run(t, nil, "init", "--data-dir", dir)
	want := localsock.CheckPath(installation.SocketPath(dir))
	if want == nil {
		t.Fatalf("the test's path %q is not too long", installation.SocketPath(dir))
	}
	if fault.KindOf(err) != fault.Invalid || err.Error() != want.Error() || !strings.Contains(err.Error(), "use a data directory with a shorter path") {
		t.Errorf("init on a long path: %v, want %v", err, want)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("init made %s before it refused", dir)
	}
}
