// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// The settings of the Modality Worklist (PS3.4 Annex K) and the Modality
// Performed Procedure Steps (PS3.4 Annex F) a tenant's DIMSE receivers
// answer.
const (
	// WorklistKeep is how long a scheduled procedure step is kept after its
	// study's first reception settles, its MPPS ends, or it is canceled:
	// its patient's values live sealed in the tenant's database until then,
	// and are removed with it. Ordinary.
	WorklistKeep = "worklist.keep"
	// WorklistExpire is how long a step that was never performed is kept
	// after its scheduled start. Ordinary.
	WorklistExpire = "worklist.expire"
	// WorklistMaxMatches is the most steps one worklist C-FIND answers:
	// past it the query ends Out of resources (A700, PS3.4 K.4.1.1.4)
	// asking to narrow it. Ordinary.
	WorklistMaxMatches = "worklist.max-matches"
	// WorklistCharset is the Specific Character Set (0008,0005) worklist
	// answers are written in: ISO_IR 192 (UTF-8) by default, ISO_IR 100
	// (Latin-1) or another single-byte set for an older modality that
	// knows no other. An answer whose text the set cannot hold is written
	// in UTF-8 instead. Ordinary.
	WorklistCharset = "worklist.charset"
	// MPPSKeep is how long an MPPS's record is kept after it ends, or
	// after it was made for one that never ends: its counts and archived
	// UIDs only, so the bound is of size, not of secrecy. Ordinary.
	MPPSKeep = "mpps.keep"
)

// WorklistCharsets are the values worklist.charset takes: UTF-8 and the
// single-byte sets of PS3.3 C.12.1.1.2 a modality may know alone.
var WorklistCharsets = []string{"ISO_IR 192", "ISO_IR 100", "ISO_IR 101", "ISO_IR 109", "ISO_IR 110", "ISO_IR 144",
	"ISO_IR 127", "ISO_IR 126", "ISO_IR 138", "ISO_IR 148", "ISO_IR 166", "ISO_IR 13"}

// The bounds of the worklist's settings.
const (
	// MinWorklistKeep and MaxWorklistKeep bound worklist.keep: an hour, for
	// a modality's last query of a step, to thirty days.
	MinWorklistKeep = time.Hour
	MaxWorklistKeep = 30 * 24 * time.Hour
	// MinWorklistExpire and MaxWorklistExpire bound worklist.expire: a day
	// to ninety days, a long-postponed exam.
	MinWorklistExpire = 24 * time.Hour
	MaxWorklistExpire = 90 * 24 * time.Hour
	// MaxWorklistMaxMatches bounds worklist.max-matches, which is at least
	// 1: a worklist of ten thousand steps answers no modality.
	MaxWorklistMaxMatches = 10_000
	// MinMPPSKeep and MaxMPPSKeep bound mpps.keep: a day to a year.
	MinMPPSKeep = 24 * time.Hour
	MaxMPPSKeep = 365 * 24 * time.Hour
)

// ParseWorklistKeep reads worklist.keep: a duration from 1h to 30d.
func ParseWorklistKeep(v string) (time.Duration, error) {
	return parseBetween(v, MinWorklistKeep, MaxWorklistKeep, "is a duration from 1h to 30d")
}

// ParseWorklistExpire reads worklist.expire: a duration from 1d to 90d.
func ParseWorklistExpire(v string) (time.Duration, error) {
	return parseBetween(v, MinWorklistExpire, MaxWorklistExpire, "is a duration from 1d to 90d")
}

// ParseMPPSKeep reads mpps.keep: a duration from 1d to 365d.
func ParseMPPSKeep(v string) (time.Duration, error) {
	return parseBetween(v, MinMPPSKeep, MaxMPPSKeep, "is a duration from 1d to 365d")
}

// ParseWorklistMaxMatches reads worklist.max-matches: a whole number from 1
// to MaxWorklistMaxMatches.
func ParseWorklistMaxMatches(v string) (int, error) {
	return parseWhole(v, MaxWorklistMaxMatches)
}

// ParseWorklistCharset reads worklist.charset: one of WorklistCharsets.
func ParseWorklistCharset(v string) (string, error) {
	if !slices.Contains(WorklistCharsets, v) {
		return "", errors.New("is one of " + strings.Join(WorklistCharsets, ", "))
	}
	return v, nil
}

// parseBetween reads a duration (ParseDuration) from least to most.
func parseBetween(v string, least, most time.Duration, rule string) (time.Duration, error) {
	d, err := ParseDuration(v)
	if err != nil {
		return 0, err
	}
	if d < least || d > most {
		return 0, errors.New(rule)
	}
	return d, nil
}

// worklistDefinitions are the settings of the worklist and the MPPS.
func worklistDefinitions() []Definition {
	return []Definition{{
		// Three days: a modality queries a step for a while after the exam
		// (a second series, a repeat), while a patient's values stay no
		// longer than a long weekend after the study arrived.
		Name:           WorklistKeep,
		Default:        "3d",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseWorklistKeep(v); return err },
	}, {
		// A week: a step postponed by days is still answered.
		Name:           WorklistExpire,
		Default:        "7d",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseWorklistExpire(v); return err },
	}, {
		// Five hundred: a large site's day on one station, while a query
		// with no key is refused rather than answered with the whole
		// worklist.
		Name:           WorklistMaxMatches,
		Default:        "500",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseWorklistMaxMatches(v); return err },
	}, {
		// UTF-8, which holds every name; a site whose modalities read only
		// Latin-1 sets ISO_IR 100.
		Name:           WorklistCharset,
		Default:        "ISO_IR 192",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseWorklistCharset(v); return err },
	}, {
		// Thirty days, as a storage commitment's record.
		Name:           MPPSKeep,
		Default:        "30d",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseMPPSKeep(v); return err },
	}}
}
