// SPDX-License-Identifier: Apache-2.0

package settings

import "strconv"

// RejectionMaxTargets is the most instances a rejection note may name and
// still be applied (ParseRejectionMaxTargets): a note naming more is
// archived as a document, its rejection ignored with that reason. One note
// becomes one job of deletes, and a listed caller's notes run one at a time,
// so the bound keeps what one note asks of the tenant bounded (OWASP
// API4:2023).
const RejectionMaxTargets = "rejection.max-targets"

// The bounds of rejection.max-targets.
const (
	// MaxRejectionMaxTargets is the largest: a note is read whole into
	// memory with its references.
	MaxRejectionMaxTargets = 100000
)

// ParseRejectionMaxTargets reads rejection.max-targets: a whole number from
// 1 to MaxRejectionMaxTargets.
func ParseRejectionMaxTargets(v string) (int64, error) {
	n, err := parseWhole(v, MaxRejectionMaxTargets)
	return int64(n), err
}

// rejectionDefinitions are the settings of rejection notes.
func rejectionDefinitions() []Definition {
	return []Definition{{
		// 10,000 instances covers a whole large study (a long CT with
		// several reconstructions) in one note; a modality that rejects more
		// at once sends several notes, or an installation raises it.
		Name:           RejectionMaxTargets,
		Default:        strconv.Itoa(10000),
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseRejectionMaxTargets(v); return err },
	}}
}
