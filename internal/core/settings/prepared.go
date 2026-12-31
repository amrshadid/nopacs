// SPDX-License-Identifier: Apache-2.0

package settings

import "time"

// The settings of the patients and studies prepared before their files
// arrive.
const (
	// PreparedExpire is how long a prepared patient or study waits for its
	// first files before it is removed. Ordinary.
	PreparedExpire = "prepared.expire"
	// PreparedMaxWaiting is the most prepared studies, and the most prepared
	// patients, the tenant holds waiting at once. Ordinary.
	PreparedMaxWaiting = "prepared.max-waiting"
)

// The bounds of the settings of prepared patients and studies.
const (
	// MinPreparedExpire and MaxPreparedExpire bound prepared.expire: a day to
	// ten years, a study whose visits are planned at its start.
	MinPreparedExpire = 24 * time.Hour
	MaxPreparedExpire = 3650 * 24 * time.Hour
	// MaxPreparedMaxWaiting bounds prepared.max-waiting, which is at least 1.
	MaxPreparedMaxWaiting = 1_000_000
)

// ParsePreparedExpire reads prepared.expire: a duration from 1d to 3650d.
func ParsePreparedExpire(v string) (time.Duration, error) {
	return parseBetween(v, MinPreparedExpire, MaxPreparedExpire, "is a duration from 1d to 3650d")
}

// ParsePreparedMaxWaiting reads prepared.max-waiting: a whole number from 1 to
// MaxPreparedMaxWaiting.
func ParsePreparedMaxWaiting(v string) (int, error) {
	return parseWhole(v, MaxPreparedMaxWaiting)
}

// preparedDefinitions are the settings of prepared patients and studies.
func preparedDefinitions() []Definition {
	return []Definition{{
		// Half a year: the planned exams of most trials arrive within it, and
		// labels set aside for one that never came are free again.
		Name:           PreparedExpire,
		Default:        "180d",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParsePreparedExpire(v); return err },
	}, {
		// Ten thousand: a platform that prepares without end is told, not left
		// to fill the tenant's database.
		Name:           PreparedMaxWaiting,
		Default:        "10000",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParsePreparedMaxWaiting(v); return err },
	}}
}
