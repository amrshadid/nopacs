// SPDX-License-Identifier: Apache-2.0

package settings

import "errors"

// DeidChangeTrialStudies is how many of a receiver's last receptions (its
// newest studies) a new profile version is tried over before the receiver
// is pointed at it (ParseChangeTrialStudies). A tenant's admin sets it
// beside the other limits of the tenant's de-identification.
const DeidChangeTrialStudies = "deid.change-trial-studies"

// The bounds of deid.change-trial-studies.
const (
	// DefaultChangeTrialStudies is the default: a few weeks of a busy
	// receiver, a day of a quiet one.
	DefaultChangeTrialStudies = 20
	// MaxChangeTrialStudies is the largest: a trial reads a file of each
	// series of each study within one request.
	MaxChangeTrialStudies = 200
)

// ParseChangeTrialStudies reads deid.change-trial-studies: a whole number
// from 1 to MaxChangeTrialStudies.
func ParseChangeTrialStudies(v string) (int, error) {
	n, err := wholeNumber(v, MaxChangeTrialStudies)
	if err != nil || n < 1 {
		return 0, errors.New("is a whole number from 1 to 200")
	}
	return int(n), nil
}

// deidTrialDefinitions are the definitions of the settings of change
// control, for Builtin.
func deidTrialDefinitions() []Definition {
	return []Definition{{
		Name:           DeidChangeTrialStudies,
		Default:        "20",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseChangeTrialStudies(v); return err },
	}}
}
