// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"errors"
	"strconv"
	"time"
)

// The settings of study links (study_link.proto, StudyLinkService).
const (
	// StudyLinkEnabled is "true" when keys of the tenant may make study links
	// and the links open their studies (ParseBool). It is off until a person
	// turns it on, as a receiver is closed until it is opened: a link lets
	// someone with no key read. Turned off, no link is made and every link
	// made before stops answering, at its next request and within 15 seconds
	// in the middle of one; turned on again, those that have not ended answer
	// again.
	StudyLinkEnabled = "study-link.enabled"
	// StudyLinkLifetime is the longest a study link of the tenant lives, and
	// the life of one made without a lifetime of its own
	// (ParseStudyLinkLifetime). A link is revocable and read in the database
	// at every request, so it may live for days; a tenant's admin may shorten
	// it, never lengthen it past 30 days.
	StudyLinkLifetime = "study-link.lifetime"
	// StudyLinksPerKey is the most open study links one key may hold at once
	// (ParseStudyLinksPerKey).
	StudyLinksPerKey = "study-link.per-key"
)

// The bounds of the settings of study links.
const (
	MinStudyLinkLifetime = time.Minute
	MaxStudyLinkLifetime = 30 * 24 * time.Hour
	MinStudyLinksPerKey  = 1
	MaxStudyLinksPerKey  = 10_000
)

// ParseStudyLinkLifetime reads study-link.lifetime: a duration
// (ParseDuration) from 1m to 30d.
func ParseStudyLinkLifetime(v string) (time.Duration, error) {
	d, err := ParseDuration(v)
	if err != nil {
		return 0, err
	}
	if d < MinStudyLinkLifetime || d > MaxStudyLinkLifetime {
		return 0, errors.New("is a duration from 1m to 30d")
	}
	return d, nil
}

// ParseStudyLinksPerKey reads study-link.per-key: a whole number from 1 to
// 10000.
func ParseStudyLinksPerKey(v string) (int64, error) {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < MinStudyLinksPerKey || n > MaxStudyLinksPerKey {
		return 0, errors.New("is a whole number from 1 to 10000")
	}
	return n, nil
}

// studyLinkDefinitions are the settings of study links.
func studyLinkDefinitions() []Definition {
	return []Definition{{
		Name:           StudyLinkEnabled,
		Default:        "false",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseBool(v); return err },
	}, {
		// A week: long enough for a person to open a study on another day,
		// short enough that a link forgotten ends by itself.
		Name:           StudyLinkLifetime,
		Default:        "7d",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseStudyLinkLifetime(v); return err },
	}, {
		Name:           StudyLinksPerKey,
		Default:        "100",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseStudyLinksPerKey(v); return err },
	}}
}
