// SPDX-License-Identifier: Apache-2.0

package tenant_test

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestPixelRerunNamesNoVersion guards the pixel re-run's job: it blanks
// each instance under the version the instance records, so a job naming a
// version is refused as invalid and one naming none is made; it writes
// revisions, and a profile re-run's preview does not.
func TestPixelRerunNamesNoVersion(t *testing.T) {
	at := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	ok := tenant.NewJob{ID: "job00000001", Kind: tenant.JobDeid, Mode: tenant.DeidRerunPixels, Created: at}
	if err := ok.Validate(); err != nil {
		t.Errorf("a pixel re-run naming no version: %v", err)
	}
	named := ok
	named.Profile = tenant.ProfileRef{Name: "research", Version: 2}
	if err := named.Validate(); fault.KindOf(err) != fault.Invalid {
		t.Errorf("a pixel re-run naming a version: %v, want invalid", err)
	}
	if !tenant.DeidRerunPixels.Valid() || !tenant.DeidRerunPixels.Revises() || tenant.DeidRerunPixels.Rerun() || tenant.DeidRerunPreview.Revises() {
		t.Error("the pixel re-run's mode is not a valid mode that revises, apart from the profile re-run's")
	}
}
