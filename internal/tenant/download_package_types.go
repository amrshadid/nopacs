// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
)

// PackageFile is a file the archive writes itself, made when the package's
// bytes are fixed and kept so they are the same on every request.
type PackageFile struct {
	// Part is the part the file is in, from 0.
	Part int
	// Name is the file's name at the archive's root: one of the
	// PackageFile names.
	Name string
	// Content is its bytes.
	Content []byte
}

// NewPackage is a package as its maker gives it: what the caller decides,
// before the port adds the totals, the time and the member rows.
type NewPackage struct {
	// ID names the package, made by the caller (master.ValidateID).
	ID string
	// OwnerKey is the id of the key that made it.
	OwnerKey string
	// Expires is when the package stops being served; after the time it is
	// made.
	Expires time.Time
	// State is PackageReady, or PackagePreparing for one whose bytes are
	// written first.
	State PackageState
	// Format and Layout are the container and how the members sit in it.
	Format PackageFormat
	Layout PackageLayout
	// PathTemplate is the template the members' paths were made from, kept
	// to show what was asked.
	PathTemplate string
	// TransferSyntax is the transfer syntax UID the members are served in,
	// empty for as stored.
	TransferSyntax string
	// PartBytes is the bound of one part's bytes; zero for one part.
	PartBytes int64
	// FixedTime is the time written into every header of the archive, so
	// two builds of one package give one byte string.
	FixedTime time.Time
	// SafePathVersion is the version of the rule that made the members'
	// paths safe, so a later change of the rule never changes a package's
	// bytes.
	SafePathVersion int
	// TokenSHA256 is the SHA-256 of the link's token. The token itself is
	// never stored: the link is found by this hash, and only the person
	// who was shown the token can make it.
	TokenSHA256 SHA256
	// ETag is the package's entity tag; empty while it is preparing.
	ETag string
	// Masked says a masked key made it, so it is read as a masked key
	// reads.
	Masked bool
	// Description says in a person's words what the package is for.
	Description string
	// PreparedStorage names the storage the package's prepared bytes are
	// written to (PreparedKey); required exactly when TransferSyntax is not
	// empty, since only a package served in another transfer syntax has
	// bytes of its own.
	PreparedStorage string
	// Metadata is the table of instances the package carries beside its files.
	Metadata PackageMetadata
	// Files are the files the archive writes itself (PackageFile), when the
	// package is ready as it is made; a preparing package's are given when it
	// is made ready (PackageStateChange).
	Files []PackageFile
	// Series holds, for each member in order, the labels of the series its
	// path was made from, as they were read when the package was planned;
	// empty for none. The port compares them with the labels the catalog
	// holds in the transaction that stores the package, and refuses it
	// (PackageDataChanged) when one differs: a relabel or a move that
	// committed meanwhile would leave the paths naming labels that are no
	// longer the instances'.
	Series []label.Path
	// MaxPerOwner, when positive, is the most packages the owner may hold
	// live (not revoked, not gone, not expired) once this one is made; the
	// port counts them in the transaction that makes it, so two requests
	// racing cannot both pass. Zero is no bound.
	MaxPerOwner int64
}

// PackagesPerOwnerReason is the Precondition message of a package refused
// because its owner holds the most it may.
func PackagesPerOwnerReason(limit int64) string {
	return "the key holds " + strconv.FormatInt(limit, 10) + " download packages, the most the tenant's download.packages-per-key allows: revoke one or wait for one to end"
}

// Package is a download package as the tenant keeps it: a frozen, ordered
// set of instances a platform fetches later by one link as one archive.
type Package struct {
	// ID, OwnerKey, Expires, State, Format, Layout, PathTemplate,
	// TransferSyntax, PartBytes, FixedTime, SafePathVersion, TokenSHA256,
	// ETag, Masked, Description and PreparedStorage are what NewPackage
	// gave. State moves from preparing to ready, and to gone, and never
	// back.
	ID, OwnerKey                 string
	Expires                      time.Time
	State                        PackageState
	Format                       PackageFormat
	Layout                       PackageLayout
	PathTemplate, TransferSyntax string
	PartBytes                    int64
	FixedTime                    time.Time
	SafePathVersion              int
	TokenSHA256                  SHA256
	ETag                         string
	Masked                       bool
	Description                  string
	PreparedStorage              string
	Metadata                     PackageMetadata
	// Created is when it was made.
	Created time.Time
	// Revoked is when it was revoked, the zero time while it is not.
	Revoked time.Time
	// GoneReason says why the package is gone; empty unless it is.
	GoneReason string
	// Files is the number of members and Bytes their total size (a prepared
	// package's, the size it was written at); Parts is the number of parts.
	Files, Bytes int64
	Parts        int
}

// Usable reports whether the package can be served at now: ready, not
// revoked and not yet expired. The caller gives the time, so one request
// decides everything at one instant.
func (p Package) Usable(now time.Time) bool {
	return p.State == PackageReady && p.Revoked.IsZero() && now.Before(p.Expires)
}

// PackageMember is one instance of a package, as it was when the package
// was made.
type PackageMember struct {
	// Ord is the member's place in the archive, 0 to Files-1.
	Ord int
	// Part is the part the member is in, from 0; parts are cut at member
	// boundaries, so a part's members are contiguous.
	Part int
	// SOPInstanceUID names the instance.
	SOPInstanceUID string
	// Path is the member's path inside the archive, already safe.
	Path string
	// Size is the member's bytes in the archive.
	Size int64
	// SHA256 is the checksum of those bytes: the archived instance's, or
	// the prepared one's.
	SHA256 SHA256
	// CRC32 is the checksum a ZIP header carries, when known.
	CRC32 CRC32
	// Prepared says the member's prepared bytes are written and Size,
	// SHA256 and CRC32 are theirs. It is false for every member of a
	// package served as archived, and, in a package still preparing, for a
	// member not yet converted, whose Size and SHA256 are then those of the
	// archived instance it is converted from.
	Prepared bool
}

// PreparedMember is what the prepared bytes of one member came to.
type PreparedMember struct {
	// Size and SHA256 are the length and checksum of the bytes written.
	Size   int64
	SHA256 SHA256
	// CRC32 is their CRC-32 (IEEE), which a ZIP's header carries.
	CRC32 uint32
	// Storage is the name of the storage the bytes were written to. When it
	// is not the package's PreparedStorage now (a storage switch changed
	// which storage the name stands for since the pass opened it) the record
	// is a Precondition failure and the pass goes on at the next one, at the
	// right place. Empty is not checked.
	Storage string
}

// PreparedCopy is a package that ended with prepared bytes still on a
// storage, which its clean-up removes.
type PreparedCopy struct {
	// ID is the package, Storage where its bytes are, and Files how many
	// members it had.
	ID, Storage string
	Files       int64
	// Why says why it ended, as the audit entry of the removal records it:
	// PreparedEndRevoked, PreparedEndExpired or PreparedEndGone.
	Why string
}

// Why a package's prepared bytes are removed: the package ended.
const (
	// PreparedEndRevoked is a package whose link was revoked.
	PreparedEndRevoked = "revoked"
	// PreparedEndExpired is a package past its expiry.
	PreparedEndExpired = "expired"
	// PreparedEndGone is a package that is gone.
	PreparedEndGone = "gone"
)

// PackageLeftOut is a reference that was asked for and is not in a package,
// as the package's manifest names it.
type PackageLeftOut struct {
	// Ref is what was asked (a SOP Instance UID with its revision, say).
	Ref string
	// Reason says why it is not included (deleted, replaced by a revision).
	Reason string
}

// PackageFilter is which packages a list answers.
type PackageFilter struct {
	// OwnerKey lists only the packages this key made; empty lists all.
	OwnerKey string
	// State lists only packages in this state; empty lists every state.
	State PackageState
	// IncludeExpired lists packages past their expiry too. Without it a
	// package whose Expires is not after Now is left out (a revoked one that
	// has not expired stays, with its Revoked time).
	IncludeExpired bool
	// Now is the time expiry is judged at; required without IncludeExpired.
	Now time.Time
}

// PackageStateChange moves a package to a state.
type PackageStateChange struct {
	// State is PackageReady (from preparing) or PackageGone (from ready or
	// preparing).
	State PackageState
	// Reason is why the package is gone; required for PackageGone, refused
	// otherwise.
	Reason string
	// ETag is the etag of the prepared package, required to make a
	// preparing package ready; refused otherwise.
	ETag string
	// Files are the files the archive writes itself, made now that its
	// members are as they will be served (ValidatePackageFiles); they
	// replace any the package holds. Only a package becoming ready takes
	// them.
	Files []PackageFile
	// Bytes, when positive, replaces the package's total with the size its
	// prepared bytes came to; only a preparing package becoming ready takes
	// it.
	Bytes int64
	// At is when the change happened, the time of its event; zero is now.
	At time.Time
}
