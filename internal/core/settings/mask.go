// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/pathname"
)

// The settings of the mask: what a masked key (a key held by a service
// outside the site, an AI assistant among them) is shown of a series a
// receiver archived as received, whose values are the sender's originals.
// Off, such a series' values read from its files are withheld from a masked
// key and match none of its searches. On, the key is shown what PS3.15
// Table E.1-1's Basic Profile keeps, and what each option ticked in
// mask.keep keeps or cleans, and its searches may name what it is shown,
// never what is hidden. A series archived de-identified is answered as it
// is either way: its profile already decided.
const (
	// Mask is "off" or "on" (ParseMask). Ordinary: the installation's value
	// is every tenant's default, and a tenant's admin sets the tenant's.
	Mask = "mask"
	// MaskKeep is the options of PS3.15 E.3 the mask shows more by, a list
	// of MaskBoxes separated by commas (ParseMaskKeep): full-dates and
	// modified-dates exclude each other.
	MaskKeep = "mask.keep"
	// MaskExactLookup is "true" when a masked key may search a series
	// archived as received by the whole of a Patient ID it gives, alone,
	// and be told which rows it names, by their labels and nothing else
	// (ParseBool): the person has then given the model that value already.
	MaskExactLookup = "mask.exact-lookup"
	// MaskSearchesPerHour is the most searches with a condition one masked
	// key makes through the mask in an hour (ParseMaskSearchesPerHour): a
	// brake on asking again and again to learn by what is matched.
	MaskSearchesPerHour = "mask.searches-per-hour"
	// MaskSendTo is the senders of the tenant a masked key may make a send
	// job to, their names separated by commas (ParseMaskSendTo); empty, the
	// default, lets it send nowhere. A tenant's value only, since a sender
	// exists in one tenant.
	MaskSendTo = "mask.send-to"
)

// The values of mask.
const (
	MaskOff = "off"
	MaskOn  = "on"
)

// MaskModes are the values mask takes.
var MaskModes = []string{MaskOff, MaskOn}

// The boxes of mask.keep, each an option of PS3.15 E.3 the de-identification
// engine has, by the name the setting writes it.
const (
	MaskBoxDescriptors            = "descriptors"
	MaskBoxFullDates              = "full-dates"
	MaskBoxModifiedDates          = "modified-dates"
	MaskBoxPatientCharacteristics = "patient-characteristics"
	MaskBoxDeviceIdentity         = "device-identity"
)

// MaxMaskSearchesPerHour bounds mask.searches-per-hour.
const MaxMaskSearchesPerHour = 100_000

// MaxMaskSendTo bounds the senders mask.send-to lists.
const MaxMaskSendTo = 32

// maxSenderName is the longest name a sender has: a tenant's name, which
// is at most 63 characters, less the "send-" its work is named by.
const maxSenderName = 57

// MaskBoxes are the boxes mask.keep takes, in the order of their sections of
// PS3.15 E.3.
var MaskBoxes = []string{MaskBoxDescriptors, MaskBoxFullDates, MaskBoxModifiedDates, MaskBoxPatientCharacteristics, MaskBoxDeviceIdentity}

// ParseMask reads mask: "off" or "on".
func ParseMask(v string) (bool, error) {
	switch v {
	case MaskOff:
		return false, nil
	case MaskOn:
		return true, nil
	}
	return false, errors.New("is off or on")
}

// ParseMaskKeep reads mask.keep: empty, or MaskBoxes separated by commas,
// each once, never full-dates beside modified-dates (PS3.15 E.3.6 offers
// one or the other).
func ParseMaskKeep(v string) ([]string, error) {
	if v == "" {
		return nil, nil
	}
	boxes := strings.Split(v, ",")
	for i, b := range boxes {
		if !slices.Contains(MaskBoxes, b) {
			return nil, errors.New("is boxes separated by commas without spaces, each one of " + strings.Join(MaskBoxes, ", "))
		}
		if slices.Contains(boxes[:i], b) {
			return nil, errors.New("names " + b + " twice")
		}
	}
	if slices.Contains(boxes, MaskBoxFullDates) && slices.Contains(boxes, MaskBoxModifiedDates) {
		return nil, errors.New("keeps dates whole or shifted, not both: full-dates or modified-dates")
	}
	return boxes, nil
}

// ParseMaskSearchesPerHour reads mask.searches-per-hour: a whole number from
// 1 to 100000.
func ParseMaskSearchesPerHour(v string) (int64, error) {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 1 || n > MaxMaskSearchesPerHour {
		return 0, errors.New("is a whole number from 1 to 100000")
	}
	return n, nil
}

// ParseMaskSendTo reads mask.send-to: empty, or at most MaxMaskSendTo
// sender names separated by commas, each once and each following the rule
// of a sender's name.
func ParseMaskSendTo(v string) ([]string, error) {
	if v == "" {
		return nil, nil
	}
	names := strings.Split(v, ",")
	if len(names) > MaxMaskSendTo {
		return nil, errors.New("lists at most " + strconv.Itoa(MaxMaskSendTo) + " senders")
	}
	for i, n := range names {
		if !pathname.ValidName(n) || len(n) > maxSenderName {
			return nil, errors.New("has a sender's name that does not follow its rule: 1 to 57 of a-z, 0-9 and -, starting with a letter, separated by commas without spaces")
		}
		if slices.Contains(names[:i], n) {
			return nil, errors.New("names the sender " + n + " twice")
		}
	}
	return names, nil
}

// maskDefinitions are the settings of the mask.
func maskDefinitions() []Definition {
	return []Definition{{
		// Off: a masked key is answered what it was before the mask, no
		// value of a series archived as received, until a person turns it
		// on for a tenant.
		Name:           Mask,
		Default:        MaskOff,
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseMask(v); return err },
	}, {
		// Nothing more than the Basic Profile keeps.
		Name:           MaskKeep,
		Default:        "",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseMaskKeep(v); return err },
	}, {
		// Off: even a whole Patient ID is a hidden field.
		Name:           MaskExactLookup,
		Default:        "false",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseBool(v); return err },
	}, {
		// Ten a minute on average: more than a person asking an assistant
		// makes it search, and far fewer than trying values one by one
		// needs.
		Name:           MaskSearchesPerHour,
		Default:        "600",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseMaskSearchesPerHour(v); return err },
	}, {
		// Empty: a masked key sends nowhere until a person lists a sender
		// of the tenant. No installation value, since a sender exists in
		// one tenant's database only.
		Name:           MaskSendTo,
		Default:        "",
		TenantOverride: true,
		TenantOnly:     true,
		Validate:       func(v string) error { _, err := ParseMaskSendTo(v); return err },
	}}
}
