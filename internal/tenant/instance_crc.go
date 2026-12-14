// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"strconv"

	"github.com/amrshadid/nopacs/internal/core/label"
)

// MaxCRCLookup is the most instances one InstanceChecksums call reads.
const MaxCRCLookup = 1000

// CRC32 is the CRC-32 of an archived instance's bytes (ISO 3309, ITU-T
// V.42: the polynomial 0xEDB88320 reflected, the one ZIP records in a local
// file header, APPNOTE 4.4.7, and hash/crc32.ChecksumIEEE computes). It may
// be unknown: an instance archived before the catalog kept it, one
// rebuilt from the storages (the series' metadata file and manifest do not
// hold it), or one whose bytes a correction replaced without reading them
// again. Known false means Sum is meaningless; InstanceCRCs and
// FillInstanceCRC32 make it known.
type CRC32 struct {
	// Sum is the checksum; zero is a valid sum, so Known tells it apart.
	Sum uint32
	// Known says Sum is the checksum of the instance's archived bytes.
	Known bool
}

// KnownCRC32 returns the CRC-32 sum as a known one.
func KnownCRC32(sum uint32) CRC32 { return CRC32{Sum: sum, Known: true} }

// InstanceChecksums are an instance's archived checksums as the catalog
// holds them now: the SHA-256 of its archived bytes and, when known, their
// CRC-32. A caller that computes a missing CRC-32 hands the SHA-256 it read
// back to FillInstanceCRC32.
type InstanceChecksums struct {
	// ArchivedSHA256 is the checksum of what was written and read back.
	ArchivedSHA256 SHA256
	// CRC32 is the CRC-32 of the same bytes, possibly unknown.
	CRC32 CRC32
}

// InstanceCRCs reads and fills the CRC-32 of archived instances. A feature
// that serves instances as a stored ZIP needs every CRC-32 before the first
// byte (its local headers come first), so a set whose CRC-32 is unknown is
// read once, filled, and never read for it again.
type InstanceCRCs interface {
	// InstanceChecksums returns the checksums of the instances held under
	// these SOP Instance UIDs, keyed by UID; a UID the catalog does not hold
	// (or only claims) is not in the map. At most MaxCRCLookup UIDs.
	InstanceChecksums(ctx context.Context, uids []string) (map[string]InstanceChecksums, error)
	// FillInstanceCRC32 records the CRC-32 computed for the instance's
	// archived bytes, which the caller read with the SHA-256 archived. It
	// returns true when it recorded the value, false when the instance
	// already had one (a known value is never overwritten). An instance the
	// catalog does not hold is NotFound; one whose archived SHA-256 is no
	// longer archived (a correction replaced its bytes since the caller
	// read it) is refused as a precondition, so a CRC-32 of other bytes is
	// never attached.
	FillInstanceCRC32(ctx context.Context, sopInstanceUID string, archived SHA256, sum uint32) (bool, error)
}

// ValidateCRCLookup returns an Invalid error unless uids is a lookup
// InstanceChecksums takes.
func ValidateCRCLookup(uids []string) error {
	if len(uids) > MaxCRCLookup {
		return invalid("at most " + strconv.Itoa(MaxCRCLookup) + " instances are looked up at once")
	}
	for _, u := range uids {
		if err := ValidateInstanceUID(u); err != nil {
			return err
		}
	}
	return nil
}

// ValidateFillCRC32 returns an Invalid error unless the arguments of
// FillInstanceCRC32 can name an instance's bytes.
func ValidateFillCRC32(sopInstanceUID string, archived SHA256) error {
	if err := ValidateInstanceUID(sopInstanceUID); err != nil {
		return err
	}
	if archived.IsZero() {
		return invalid("a CRC-32 is recorded against the archived checksum it was computed under")
	}
	return nil
}

// InstanceSeriesPaths finds where instances are by their SOP Instance UIDs
// alone, for a reader that kept the UIDs of a set (a download package) and
// must reach each instance's bytes later, whatever the labels the series has
// by then.
type InstanceSeriesPaths interface {
	// InstanceSeriesPaths returns the labels of the series that holds each
	// instance, as they are now, keyed by UID; a UID the catalog does not
	// hold is not in the map. At most MaxCRCLookup UIDs.
	InstanceSeriesPaths(ctx context.Context, uids []string) (map[string]label.Path, error)
}
