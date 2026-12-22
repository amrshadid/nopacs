// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"time"
)

// The events of a download package (DownloadChanged). Each is written in the
// transaction of the change it reports and carries the package's id and its
// counts only: never the token of its link, a path, a label or the reason a
// package is gone (which GetPackage answers to the keys that may see it), so a
// platform that waits on the feed learns that a package became ready or
// ended without the feed holding anything it could be fetched by.
const (
	// EventDownloadReady is a package that had to be prepared (a transfer
	// syntax was asked) becoming ready: its link serves it from now.
	EventDownloadReady EventType = "download_ready"
	// EventDownloadExpired is a package reaching its expiry, told once.
	EventDownloadExpired EventType = "download_expired"
	// EventDownloadRevoked is a package's link revoked, told once.
	EventDownloadRevoked EventType = "download_revoked"
	// EventDownloadGone is a package that will never serve: a member it
	// holds stopped being what was archived, or its preparation could not
	// finish. Without it a platform waiting for its package's readiness or
	// for its bytes would never learn the package ended.
	EventDownloadGone EventType = "download_gone"
)

// DownloadEventTypes returns the event types of download packages.
func DownloadEventTypes() []EventType {
	return []EventType{EventDownloadReady, EventDownloadExpired, EventDownloadRevoked, EventDownloadGone}
}

// DownloadChanged is an event of a download package, the contract's message
// of that name: its id and its counts.
type DownloadChanged struct {
	// Package is the package's id.
	Package string `json:"package"`
	// Files is how many instances it holds, Bytes the sum of their bytes
	// (those a prepared package was written at) and Parts how many parts its
	// link serves.
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
	Parts int64 `json:"parts"`
	// typ is the event type it is written as.
	typ EventType
	// CountsWithheld is set on the copy told to a key that may not read the
	// totals, whose counts were cleared. It is never stored: the event
	// written holds the counts.
	CountsWithheld bool `json:"-"`
}

// EventType implements EventPayload.
func (p *DownloadChanged) EventType() EventType {
	if p.typ == "" {
		return EventDownloadReady
	}
	return p.typ
}

// validate implements EventPayload.
func (p *DownloadChanged) validate() error {
	if err := ValidatePackageID(p.Package); err != nil {
		return invalid("a download package's event names its id")
	}
	if p.Files < 0 || p.Bytes < 0 || p.Parts < 0 {
		return invalid("a download package's event counts are not negative")
	}
	return nil
}

// NewDownloadEvent returns the event of type t about the package pk, at the
// time given.
func NewDownloadEvent(t EventType, pk Package, at time.Time) (EventRecord, error) {
	return NewEvent(&DownloadChanged{Package: pk.ID, Files: pk.Files, Bytes: pk.Bytes, Parts: int64(pk.Parts), typ: t}, at)
}
