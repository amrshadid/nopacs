// SPDX-License-Identifier: Apache-2.0

package testkit_test

import (
	"context"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestInstallationKeepsTheHostDiskOutOfTests guards that a test's
// installation reads a reserve of Headroom, which is small, and leaves every
// other setting at its default, so a nearly full host disk cannot make a
// test's server refuse files.
func TestInstallationKeepsTheHostDiskOutOfTests(t *testing.T) {
	r := settingvalue.Reader{Master: testkit.Installation{}}
	got, err := r.Reserve(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want, err := settings.ParseReserve(testkit.Headroom)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("reserve %+v, want %+v", got, want)
	}
	// The larger of the two terms applies: 1% of a 1 TiB disk, about
	// 10 GiB, where the built-in 10%,10GiB would keep about 102 GiB.
	if got.Of(1<<40) > 11<<30 {
		t.Errorf("the reserve of a 1 TiB disk is %d bytes", got.Of(1<<40))
	}
	if _, err := (testkit.Installation{}).Setting(context.Background(), "storage.directory-roots"); fault.KindOf(err) != fault.NotFound {
		t.Errorf("another setting answered %v, want not found", err)
	}
}
