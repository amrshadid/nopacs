// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"errors"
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
	}}
}
