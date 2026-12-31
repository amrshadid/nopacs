// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestScrubJobTargets guards what a scrub job may name: the whole tenant or
// one series, on a storage or on every one; a patient or a study alone is
// refused.
func TestScrubJobTargets(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	series := JobTarget{PatientLabel: "pat-01", StudyLabel: "stu-1", SeriesLabel: "ser-1"}
	for _, c := range []struct {
		name   string
		target JobTarget
		ok     bool
	}{
		{"the whole tenant", JobTarget{}, true},
		{"one series", series, true},
		{"a patient", JobTarget{PatientLabel: "pat-01"}, false},
		{"a study", JobTarget{PatientLabel: "pat-01", StudyLabel: "stu-1"}, false},
		{"a series without its study", JobTarget{PatientLabel: "pat-01", SeriesLabel: "ser-1"}, false},
	} {
		for _, storage := range []string{"", "main"} {
			err := NewJob{ID: "j1", Kind: JobScrub, Storage: storage, Target: c.target, Created: now}.Validate()
			if c.ok && err != nil {
				t.Errorf("a scrub of %s on %q = %v; want it made", c.name, storage, err)
			}
			if !c.ok && fault.KindOf(err) != fault.Invalid {
				t.Errorf("a scrub of %s on %q = %v; want Invalid", c.name, storage, err)
			}
		}
	}
}

// TestRebuildFromStorageIsACompareOnly guards that a rebuild names a
// storage to read from only in compare mode, by a valid name.
func TestRebuildFromStorageIsACompareOnly(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	mk := func(mode RebuildMode, from string) error {
		return NewJob{ID: "j1", Kind: JobRebuild, Rebuild: &RebuildJob{Mode: mode, FromStorage: from}, Created: now}.Validate()
	}
	if err := mk(RebuildCompare, "copy"); err != nil {
		t.Errorf("a compare from a storage = %v; want it made", err)
	}
	if err := mk(RebuildReplace, "copy"); fault.KindOf(err) != fault.Invalid {
		t.Errorf("a replace from a storage = %v; want Invalid", err)
	}
	if err := mk(RebuildCompare, "Bad Name"); fault.KindOf(err) != fault.Invalid {
		t.Errorf("a compare from a malformed name = %v; want Invalid", err)
	}
}

// TestAssociationRefusedForATime guards that a receiver's event of a
// caller turned away for a time, because its storage is being switched or it
// does not listen now on a port it shares, is one the tenant's feed takes.
func TestAssociationRefusedForATime(t *testing.T) {
	for _, f := range []AssociationFailure{FailureStorageSwitching, FailureReceiverUnavailable} {
		_, err := NewEvent(&AssociationFailed{Receiver: "recv", Failure: f, Count: 3, Hosts: 2},
			time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC))
		if err != nil {
			t.Errorf("an association refused as %s = %v; want an event", f, err)
		}
	}
}
