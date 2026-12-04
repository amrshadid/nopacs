// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"errors"
	"time"
)

// CommitmentTimeout is how long a storage commitment request a DIMSE
// receiver took (PS3.4 Annex J) waits for its instances to be archived:
// when it passes, every instance not yet held whole is reported failed
// (Failure Reason 0112H, or 0110H for one held but not whole), and the
// report goes to its requestor. Ordinary: a tenant's admin may give its
// modalities more time, or less, as its own receptions' quiet periods and
// loads ask.
const CommitmentTimeout = "commitment.timeout"

// The bounds and default of commitment.timeout.
const (
	// MinCommitmentTimeout is a minute: less than a reception's quiet
	// period and its archiving take for an ordinary study.
	MinCommitmentTimeout = time.Minute
	// MaxCommitmentTimeout is seven days: past it a requestor has long
	// asked again or kept its copies.
	MaxCommitmentTimeout = 7 * 24 * time.Hour
)

// ParseCommitmentTimeout reads commitment.timeout: a duration
// (ParseDuration) from 1m to 7d.
func ParseCommitmentTimeout(v string) (time.Duration, error) {
	d, err := ParseDuration(v)
	if err != nil {
		return 0, err
	}
	if d < MinCommitmentTimeout || d > MaxCommitmentTimeout {
		return 0, errors.New("is a duration from 1m to 7d")
	}
	return d, nil
}

// commitmentDefinitions are the settings of the storage commitment a DIMSE
// receiver answers.
func commitmentDefinitions() []Definition {
	return []Definition{{
		// An hour: a study's quiet period and its archiving many times
		// over, while a modality that holds its copies until it is told is
		// told the same working hour.
		Name:           CommitmentTimeout,
		Default:        "1h",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseCommitmentTimeout(v); return err },
	}}
}
