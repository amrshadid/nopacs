// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"testing"

	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestMain runs the package's tests away from the person's own contexts and
// settings, so no test reaches a server it did not start.
func TestMain(m *testing.M) {
	os.Exit(testkit.RunWithOwnHome(m))
}
