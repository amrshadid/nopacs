// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"testing"

	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestMain runs the package's tests away from the person's own contexts and
// settings, so no screen opened here reaches a server the test did not start.
func TestMain(m *testing.M) {
	os.Exit(testkit.RunWithOwnHome(m))
}
