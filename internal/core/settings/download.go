// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"errors"
	"strconv"
	"time"
)

// The settings of download links (data.proto, DataService.MakeLinks).
const (
	// DownloadLinkLifetime is the longest a download link of the tenant
	// may live, and the life of one made without a lifetime of its own
	// (ParseDownloadLinkLifetime). Ordinary: a tenant's admin may shorten
	// its links, never lengthen them past fifteen minutes, which bound
	// every link whatever is set.
	DownloadLinkLifetime = "download.link-lifetime"
	// DownloadDirect is "true" when a fetch of a download link of the
	// tenant may be redirected to a signed URL of the instance's storage
	// itself (ParseBool), for an instance archived de-identified on a
	// storage that can sign one. Such a fetch loses the server's check of
	// the bytes as they are sent, the turn to a replica, the bound of open
	// reads and the end of the transfer when the key is revoked, so it is
	// set on a tenant by the installation's admin only, and "false" by
	// default.
	DownloadDirect = "download.direct"
)

// The settings of download packages (download.proto, DownloadService).
const (
	// DownloadPackageLifetime is the longest a download package of the
	// tenant lives, and the life of one made without a lifetime of its own
	// (ParseDownloadPackageLifetime). A package's link is revocable and
	// checked in the database at every request, so it may live for days, not
	// minutes; a tenant's admin may shorten it, never lengthen it past 30
	// days.
	DownloadPackageLifetime = "download.package-lifetime"
	// DownloadPackageBytes is the most bytes of instances one package of the
	// tenant may hold (ParseDownloadPackageBytes).
	DownloadPackageBytes = "download.package-bytes"
	// DownloadPackagesPerKey is the most packages one key may hold at once,
	// ended ones not counted (ParseDownloadPackagesPerKey).
	DownloadPackagesPerKey = "download.packages-per-key"
	// DownloadPreparedBytes is the most bytes the converted copies of the
	// tenant's packages served in another transfer syntax may hold on its
	// storages at once, those of ended packages not yet removed counted
	// (ParseDownloadPreparedBytes); zero allows none.
	DownloadPreparedBytes = "download.prepared-bytes"
)

// The bounds of the settings of download packages.
const (
	MinDownloadPackageLifetime = time.Minute
	MaxDownloadPackageLifetime = 30 * 24 * time.Hour
	MinDownloadPackageBytes    = int64(1) << 20
	MaxDownloadPackageBytes    = int64(1) << 50
	MinDownloadPackagesPerKey  = 1
	MaxDownloadPackagesPerKey  = 10_000
	MaxDownloadPreparedBytes   = int64(1) << 50
)

// The bounds of download.link-lifetime: a minute, long enough to paste a
// link and start its fetch, to fifteen minutes, the most any link lives.
const (
	MinDownloadLinkLifetime = time.Minute
	MaxDownloadLinkLifetime = 15 * time.Minute
)

// ParseDownloadLinkLifetime reads download.link-lifetime: a duration
// (ParseDuration) from 1m to 15m.
func ParseDownloadLinkLifetime(v string) (time.Duration, error) {
	d, err := ParseDuration(v)
	if err != nil {
		return 0, err
	}
	if d < MinDownloadLinkLifetime || d > MaxDownloadLinkLifetime {
		return 0, errors.New("is a duration from 1m to 15m")
	}
	return d, nil
}

// ParseDownloadPackageLifetime reads download.package-lifetime: a duration
// (ParseDuration) from 1m to 30d.
func ParseDownloadPackageLifetime(v string) (time.Duration, error) {
	d, err := ParseDuration(v)
	if err != nil {
		return 0, err
	}
	if d < MinDownloadPackageLifetime || d > MaxDownloadPackageLifetime {
		return 0, errors.New("is a duration from 1m to 30d")
	}
	return d, nil
}

// ParseDownloadPackageBytes reads download.package-bytes: a size
// (ParseSize) from 1MiB to 1PiB.
func ParseDownloadPackageBytes(v string) (int64, error) {
	n, err := ParseSize(v)
	if err != nil {
		return 0, err
	}
	if n < MinDownloadPackageBytes || n > MaxDownloadPackageBytes {
		return 0, errors.New("is a size from 1MiB to 1PiB")
	}
	return n, nil
}

// ParseDownloadPreparedBytes reads download.prepared-bytes: a size
// (ParseSize) from 0 to 1PiB.
func ParseDownloadPreparedBytes(v string) (int64, error) {
	n, err := ParseSize(v)
	if err != nil {
		return 0, err
	}
	if n > MaxDownloadPreparedBytes {
		return 0, errors.New("is a size from 0 to 1PiB")
	}
	return n, nil
}

// ParseDownloadPackagesPerKey reads download.packages-per-key: a whole
// number from 1 to 10000.
func ParseDownloadPackagesPerKey(v string) (int64, error) {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < MinDownloadPackagesPerKey || n > MaxDownloadPackagesPerKey {
		return 0, errors.New("is a whole number from 1 to 10000")
	}
	return n, nil
}

// downloadDefinitions are the settings of download links.
func downloadDefinitions() []Definition {
	return []Definition{{
		// Fifteen minutes, the most: long enough for a pipeline's node to
		// be handed a link and start its fetch.
		Name:           DownloadLinkLifetime,
		Default:        "15m",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseDownloadLinkLifetime(v); return err },
	}, {
		// Off: every fetch goes through the server, with every check.
		Name:                    DownloadDirect,
		Default:                 "false",
		TenantOverride:          true,
		TenantSetByInstallation: true,
		Validate:                func(v string) error { _, err := ParseBool(v); return err },
	}, {
		// A week: long enough for a platform to hand a link to a person
		// who downloads on another day.
		Name:           DownloadPackageLifetime,
		Default:        "7d",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseDownloadPackageLifetime(v); return err },
	}, {
		// A tebibyte: a whole large study many times over, and a bound a
		// platform's mistake cannot pass by accident.
		Name:           DownloadPackageBytes,
		Default:        "1TiB",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseDownloadPackageBytes(v); return err },
	}, {
		Name:           DownloadPackagesPerKey,
		Default:        "100",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseDownloadPackagesPerKey(v); return err },
	}, {
		// Many converted studies at once, and far below what fills the
		// storage a tenant's archive is on: each copy is a second copy of
		// its instances, held until the package ends.
		Name:           DownloadPreparedBytes,
		Default:        "100GiB",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseDownloadPreparedBytes(v); return err },
	}}
}
