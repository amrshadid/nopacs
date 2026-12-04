// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"errors"
	"strconv"
)

// The settings of the Query/Retrieve service a DIMSE receiver answers
// (PS3.4 Annex C).
const (
	// QRMaxMatches is the most matches one C-FIND answers, and the most
	// instances one C-MOVE or C-GET plans: past it a C-FIND ends Out of
	// resources (A700, PS3.4 C.4.1.1.4) with an Error Comment asking to
	// narrow the query, and a retrieve is refused the same way before
	// anything is sent. Ordinary: the cost is the tenant's own database's,
	// so a tenant's admin may set a bound of its own.
	QRMaxMatches = "qr.max-matches"
	// QRMaxRetrieves is the most C-MOVE and C-GET operations one receiver
	// runs at once; one past it is refused Out of resources (A702,
	// PS3.4 C.4.2.1.5) and asked again by its requestor. Set on a tenant by
	// the installation's admin only, since each holds the server's reads
	// and, for a C-MOVE, an association of its own.
	QRMaxRetrieves = "qr.max-retrieves"
	// QRCallerAssociations is the most Query/Retrieve associations one
	// caller, by its address, holds open on one receiver while it is
	// served: an operation on an association past it is refused Out of
	// resources (A700 for a C-FIND, A702 for a retrieve), audited and
	// reported (qr_refused). Set on a tenant by the installation's admin
	// only, since it bounds what one caller takes of the server.
	QRCallerAssociations = "qr.caller-associations"
	// QRCallerFindsPerMinute is the most C-FINDs one caller, by its
	// address, makes of one receiver in a minute; one past it is refused
	// A700, audited and reported. Set by the installation's admin only, as
	// qr.caller-associations.
	QRCallerFindsPerMinute = "qr.caller-finds-per-minute"
	// QRTranscodeMaxBytes is the largest instance a C-MOVE or C-GET sends
	// decoded or re-encoded for a peer that accepted no context of the
	// syntax it is stored in (ParseQRTranscodeMaxBytes), measured as the
	// larger of its stored bytes and its pixels decoded: the DICOM library
	// reads such an instance whole into memory, one at a time per
	// retrieve, where an instance sent as stored streams. A larger one is
	// not sent, listed with why. Installation-only: the memory is the
	// server's, which tenants share.
	QRTranscodeMaxBytes = "qr.transcode-max-bytes"
)

// The bounds and default of qr.transcode-max-bytes.
const (
	// MinQRTranscodeMaxBytes is the smallest: below it an ordinary CT
	// slice could not be sent decoded.
	MinQRTranscodeMaxBytes = 1 << 20
	// MaxQRTranscodeMaxBytes is the largest, as deid.pixel-limit's: past
	// it one retrieve's instance would pass any memory a server has.
	MaxQRTranscodeMaxBytes = 64 << 30
	// DefaultQRTranscodeMaxBytes is the built-in value, 1 GiB.
	DefaultQRTranscodeMaxBytes = 1 << 30
)

// ParseQRTranscodeMaxBytes reads qr.transcode-max-bytes: a size
// (ParseSize) from MinQRTranscodeMaxBytes to MaxQRTranscodeMaxBytes.
func ParseQRTranscodeMaxBytes(v string) (int64, error) {
	n, err := ParseSize(v)
	if err != nil {
		return 0, err
	}
	if n < MinQRTranscodeMaxBytes || n > MaxQRTranscodeMaxBytes {
		return 0, errors.New("is a size from 1MiB to 64GiB")
	}
	return n, nil
}

// The bounds of the Query/Retrieve settings.
const (
	// MinQRMaxMatches and MaxQRMaxMatches bound qr.max-matches: a hundred
	// matches, a page a viewer shows, to a million, past which a query is
	// a bulk export (an export of a search answers it).
	MinQRMaxMatches = 100
	MaxQRMaxMatches = 1_000_000
	// MaxQRRetrieves bounds qr.max-retrieves, which is at least 1.
	MaxQRRetrieves = 64
	// MaxQRCallerAssociations bounds qr.caller-associations, which is at
	// least 1.
	MaxQRCallerAssociations = 64
	// MaxQRCallerFindsPerMinute bounds qr.caller-finds-per-minute, which
	// is at least 1: past ten thousand a minute a caller is a bulk export.
	MaxQRCallerFindsPerMinute = 10_000
)

// ParseQRCallerAssociations reads qr.caller-associations: a whole number
// from 1 to MaxQRCallerAssociations.
func ParseQRCallerAssociations(v string) (int, error) {
	return parseWhole(v, MaxQRCallerAssociations)
}

// ParseQRCallerFindsPerMinute reads qr.caller-finds-per-minute: a whole
// number from 1 to MaxQRCallerFindsPerMinute.
func ParseQRCallerFindsPerMinute(v string) (int, error) {
	return parseWhole(v, MaxQRCallerFindsPerMinute)
}

// parseWhole reads a whole number from 1 to most, written without sign or
// leading zero.
func parseWhole(v string, most int) (int, error) {
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > most || strconv.Itoa(n) != v {
		return 0, errors.New("is a whole number from 1 to " + strconv.Itoa(most))
	}
	return n, nil
}

// ParseQRMaxMatches reads qr.max-matches: a whole number from 100 to
// 1000000.
func ParseQRMaxMatches(v string) (int, error) {
	n, err := strconv.Atoi(v)
	if err != nil || n < MinQRMaxMatches || n > MaxQRMaxMatches || strconv.Itoa(n) != v {
		return 0, errors.New("is a whole number from 100 to 1000000")
	}
	return n, nil
}

// ParseQRMaxRetrieves reads qr.max-retrieves: a whole number from 1 to
// MaxQRRetrieves.
func ParseQRMaxRetrieves(v string) (int, error) {
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > MaxQRRetrieves || strconv.Itoa(n) != v {
		return 0, errors.New("is a whole number from 1 to " + strconv.Itoa(MaxQRRetrieves))
	}
	return n, nil
}

// qrDefinitions are the settings of the Query/Retrieve service.
func qrDefinitions() []Definition {
	return []Definition{{
		// Ten thousand matches: every study of a large site's day, while a
		// C-FIND over a whole archive is refused rather than streamed for
		// minutes.
		Name:           QRMaxMatches,
		Default:        "10000",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseQRMaxMatches(v); return err },
	}, {
		// Four at once: a viewer's prefetch and a few moves, while the reads
		// of the reception and the API keep their share.
		Name:                    QRMaxRetrieves,
		Default:                 "4",
		TenantOverride:          true,
		TenantSetByInstallation: true,
		Validate:                func(v string) error { _, err := ParseQRMaxRetrieves(v); return err },
	}, {
		// Eight at once: a workstation's viewer and its prefetch, with room
		// for a second program on the same host.
		Name:                    QRCallerAssociations,
		Default:                 "8",
		TenantOverride:          true,
		TenantSetByInstallation: true,
		Validate:                func(v string) error { _, err := ParseQRCallerAssociations(v); return err },
	}, {
		// Six hundred a minute: ten a second, more than a person browsing
		// and a viewer's prefetch ask, far less than a script walking the
		// archive patient by patient.
		Name:                    QRCallerFindsPerMinute,
		Default:                 "600",
		TenantOverride:          true,
		TenantSetByInstallation: true,
		Validate:                func(v string) error { _, err := ParseQRCallerFindsPerMinute(v); return err },
	}, {
		// 1 GiB, as deid.pixel-limit: a 2,000-frame 512 by 512 CT of 16
		// bits decoded, while a few retrieves at once (qr.max-retrieves)
		// stay within an ordinary server's memory; an installation that
		// serves larger instances to such viewers raises it without a new
		// release.
		Name:     QRTranscodeMaxBytes,
		Default:  "1GiB",
		Validate: func(v string) error { _, err := ParseQRTranscodeMaxBytes(v); return err },
	}}
}
