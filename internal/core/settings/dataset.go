// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"errors"
	"strconv"
)

// The settings of dataset snapshots (dataset.proto, DatasetService).
const (
	// DatasetMembers is the most instances one snapshot may hold
	// (ParseDatasetMembers). The members are written in one transaction: on
	// SQLite, which runs one writer at a time, a reception waits for it to end,
	// so the default is a size whose wait was measured in seconds.
	DatasetMembers = "dataset.members"
	// DatasetSnapshots is the most snapshots the tenant may hold at once
	// (ParseDatasetSnapshots).
	DatasetSnapshots = "dataset.snapshots"
)

// The bounds of the settings of dataset snapshots.
const (
	MaxDatasetMembers   = 1_000_000
	MaxDatasetSnapshots = 100_000
)

// ParseDatasetMembers reads dataset.members: a whole number from 1 to
// 1000000.
func ParseDatasetMembers(v string) (int64, error) {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 1 || n > MaxDatasetMembers {
		return 0, errors.New("is a whole number from 1 to 1000000")
	}
	return n, nil
}

// ParseDatasetSnapshots reads dataset.snapshots: a whole number from 1 to
// 100000.
func ParseDatasetSnapshots(v string) (int64, error) {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 1 || n > MaxDatasetSnapshots {
		return 0, errors.New("is a whole number from 1 to 100000")
	}
	return n, nil
}

// datasetDefinitions are the settings of dataset snapshots.
func datasetDefinitions() []Definition {
	return []Definition{{
		Name:           DatasetMembers,
		Default:        "200000",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseDatasetMembers(v); return err },
	}, {
		Name:           DatasetSnapshots,
		Default:        "1000",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseDatasetSnapshots(v); return err },
	}}
}
