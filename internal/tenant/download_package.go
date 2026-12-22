// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// The bounds of a download package.
const (
	// MaxPackageMembers is the most instances one package holds. The bound
	// is of the rows one package writes and of the manifest a platform
	// reads, not of the bytes.
	MaxPackageMembers = 1_000_000
	// MaxPartMembers is the most members one part holds, whatever its bytes:
	// a request for a part lays out every member of it in memory (about 3 KB
	// each), so the bound keeps one request, and the several a download
	// manager makes at once, to a size a server can hold. A package of more
	// members is several parts even when it has no byte bound.
	MaxPartMembers = 50000
	// MaxPackageLeftOut is the most references a package names as left
	// out: asked for and not included.
	MaxPackageLeftOut = 100_000
	// MaxPackageDescription is the longest description, in bytes.
	MaxPackageDescription = 256
	// MaxPackagePath is the longest path of a member inside the archive, in
	// bytes (a tar header's PAX record and a ZIP's name field both carry
	// more; the bound keeps a manifest line short).
	MaxPackagePath = 1024
	// MaxPackagePathTemplate is the longest path template a package keeps.
	MaxPackagePathTemplate = 512
	// MaxPackageRef is the longest reference of a left-out row, in bytes:
	// patient/study/series/instance, three labels of 128 bytes, a SOP
	// Instance UID of 64 (PS3.5 9.1) and the slashes.
	MaxPackageRef = 3*128 + 64 + 3
	// MaxPackageReason is the longest reason of a left-out row, in bytes.
	MaxPackageReason = 256
	// MaxPackageETag is the longest etag a package keeps.
	MaxPackageETag = 128
	// MaxPackageSweep is the most packages one DeletePackagesEndedBefore
	// removes: each removal deletes the package's members too.
	MaxPackageSweep = 1000
	// MaxPackageWork is the most packages, and the most members of one
	// package, one read of the work a package's preparation or clean-up has
	// to do returns.
	MaxPackageWork = 1000
)

// PreparedKey returns the key, on the storage a package names, of the
// prepared bytes of its member number ord: under a prefix of its own, which
// no series' tree, correction record or hold record shares, so a scrub, a
// rebuild or a replica never takes one for a file of the archive.
func PreparedKey(id string, ord int) string {
	return PreparedPrefix(id) + strconv.Itoa(ord) + ".dcm"
}

// PreparedPrefix returns the prefix, with its trailing slash, of every key a
// package's prepared bytes are under.
func PreparedPrefix(id string) string { return "packages/" + id + "/" }

// Why a package is gone, as GoneReason says it. A package's bytes are fixed
// before the first is sent: leaving one member out would shift every later
// offset a client may already hold, and sending it would send what was
// meant to be gone, so a package whose member stops being what it was
// archived as ends whole.
const (
	// PackageGoneDeleted is the reason when an instance a package holds was
	// deleted (a delete of its instance, series, study or patient, a
	// rejection, a batch, a retention rule or a move to another tenant).
	PackageGoneDeleted = "an instance it holds was deleted"
	// PackageGoneReplaced is the reason when an instance it holds was
	// replaced by a new revision.
	PackageGoneReplaced = "an instance it holds was replaced by a new revision"
	// PackageGoneEdited is the reason when an instance it holds was edited.
	PackageGoneEdited = "an instance it holds was edited"
	// PackageGoneEditUndone is the reason when an edit of an instance it
	// holds was undone, which puts back the bytes the edit replaced.
	PackageGoneEditUndone = "an edit of an instance it holds was undone"
	// PackageGoneRelabeled is the reason when a label of an instance it
	// holds changed (a relabel or a move): its paths and manifest carry the
	// old label, which may have been changed because it named a person.
	PackageGoneRelabeled = "a label of an instance it holds changed"
	// PackageGoneRebuilt is the reason when a rebuilt catalog no longer
	// holds an instance it holds as it was archived.
	PackageGoneRebuilt = "an instance it holds is not as archived in the rebuilt catalog"
	// PackageGoneStorageSwitched is the reason when the storage that holds a
	// package's converted copies was switched to its replica: the copies are
	// not written to a replica, so the package can be served no more.
	PackageGoneStorageSwitched = "the storage was switched"
	// PackageGoneOverQuota is the reason when the converted copies of a
	// package would take the tenant past quota.bytes.
	PackageGoneOverQuota = "the converted copies would take the tenant past its storage quota"
)

// PackageState is where a package is in its life.
type PackageState string

// The states of a package.
const (
	// PackageReady says the package can be served now (until it expires or
	// is revoked).
	PackageReady PackageState = "ready"
	// PackagePreparing says the package's bytes are being written (a
	// transfer syntax was asked) and it is not served yet.
	PackagePreparing PackageState = "preparing"
	// PackageGone says a member stopped being what was archived: the
	// package is never served, and answers as gone, with its reason.
	PackageGone PackageState = "gone"
)

// Valid reports whether s is one of the three states.
func (s PackageState) Valid() bool {
	return s == PackageReady || s == PackagePreparing || s == PackageGone
}

// PackageFormat is the container a package is served as.
type PackageFormat string

// The formats of a package.
const (
	// PackageTar is a tar archive.
	PackageTar PackageFormat = "tar"
	// PackageZip is a ZIP archive of stored (not deflated) members.
	PackageZip PackageFormat = "zip"
)

// PackageLayout is how the members sit in the archive.
type PackageLayout string

// The layouts of a package.
const (
	// PackagePlain puts the members at their paths and nothing else.
	PackagePlain PackageLayout = "plain"
	// PackageBagIt wraps the members as a BagIt bag (RFC 8493).
	PackageBagIt PackageLayout = "bagit"
	// PackageMedia lays the members out as a DICOM file-set (PS3.10 8 and 9)
	// with a DICOMDIR at its root.
	PackageMedia PackageLayout = "media"
)

// PackageMetadata is the table of instances a package carries beside its
// files.
type PackageMetadata string

// The tables a package may carry.
const (
	// PackageMetaNone is no table.
	PackageMetaNone PackageMetadata = ""
	// PackageMetaCSV is metadata.csv (RFC 4180).
	PackageMetaCSV PackageMetadata = "csv"
	// PackageMetaJSONL is metadata.jsonl (JSON Lines).
	PackageMetaJSONL PackageMetadata = "jsonl"
)

// Valid reports whether m is one of the three.
func (m PackageMetadata) Valid() bool {
	return m == PackageMetaNone || m == PackageMetaCSV || m == PackageMetaJSONL
}

// The names of the files a package computes when its bytes are fixed, and the
// bound of one.
const (
	// PackageFileDICOMDIR is the file-set's index (layout media).
	PackageFileDICOMDIR = "DICOMDIR"
	// PackageFileMetadataCSV and PackageFileMetadataJSONL are the table of
	// instances.
	PackageFileMetadataCSV   = "metadata.csv"
	PackageFileMetadataJSONL = "metadata.jsonl"
	// PackageFileLeftOut lists what was asked for and is not in the package.
	PackageFileLeftOut = "left-out.txt"
	// PackageFileDataset is the list of the members of the dataset snapshot
	// the package was made of (DatasetMember.Line), in its first part.
	PackageFileDataset = "dataset-members.txt"
	// MaxPackageFileBytes is the longest a computed file may be: a DICOMDIR
	// or a table of MaxPartMembers instances is far below it.
	MaxPackageFileBytes = 256 << 20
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

// Packages keeps a tenant's download packages. A package belongs to the
// tenant's data: it is in the tenant's database and its backup, in no
// storage, so a rebuild from storage does not bring one back; a rebuilt
// catalog ends every package whose member it no longer holds as archived.
type Packages interface {
	// CreatePackage stores p with its members and left-out rows, and the
	// audit entry, in one transaction (ValidatePackage lists what is
	// refused as Invalid). A token or id the tenant holds is a Conflict.
	// Every member's instance must be held at the moment and archived with
	// the member's SHA-256: otherwise a Precondition failure names the
	// first member, in order, that differs. The instances are held steady
	// until the commit, so a delete that follows finds the package. It
	// returns the package as stored (Created is now).
	CreatePackage(ctx context.Context, p NewPackage, members []PackageMember, leftOut []PackageLeftOut, now time.Time, audit master.AuditEntry) (Package, error)
	// Package returns the package of the id; NotFound when there is none.
	Package(ctx context.Context, id string) (Package, error)
	// PackageByToken returns the package whose token has this SHA-256;
	// NotFound when there is none.
	PackageByToken(ctx context.Context, tokenSHA256 SHA256) (Package, error)
	// ListPackages returns a page of the packages f keeps, newest first,
	// and the cursor of the next page, empty after the last.
	ListPackages(ctx context.Context, f PackageFilter, page master.Page) ([]Package, string, error)
	// PackageMembers returns a page of the members of a package, in order
	// of Ord, and the cursor of the next page. part is the part to list, or
	// -1 for every part. NotFound when there is no such package.
	PackageMembers(ctx context.Context, id string, part int, page master.Page) ([]PackageMember, string, error)
	// PackageFiles returns the files the archive of part (from 0) writes
	// itself, in order of name. NotFound when there is no such package.
	PackageFiles(ctx context.Context, id string, part int) ([]PackageFile, error)
	// PackageLeftOut returns the references a package left out, in the
	// order they were given. NotFound when there is no such package.
	PackageLeftOut(ctx context.Context, id string) ([]PackageLeftOut, error)
	// RevokePackage ends the package's link at now, with the audit entry in
	// the same transaction. Revoking a revoked package is not an error: it
	// returns the package as it is, keeps its first Revoked time, and writes
	// no second entry, since nothing changed. NotFound when there is none.
	RevokePackage(ctx context.Context, id string, now time.Time, audit master.AuditEntry) (Package, error)
	// SetPackageState moves a package: a preparing one to ready with its
	// etag, or a ready or preparing one to gone with a reason. The same
	// state again changes nothing and returns the package (a gone package
	// keeps its first reason); any other move, out of gone included, is a
	// Precondition failure. A package served in another transfer syntax is
	// made ready only when every member is prepared (a Precondition failure
	// otherwise). Making a package ready writes its download_ready event,
	// and ending it its download_gone event, in the same transaction.
	// NotFound when there is none.
	SetPackageState(ctx context.Context, id string, c PackageStateChange) (Package, error)
	// DeletePackagesEndedBefore removes, with their members and left-out
	// rows, at most limit packages (1 to MaxPackageSweep) that expired, or
	// were revoked, before the time, and returns how many. It writes no
	// audit entry: it removes nothing a person decided on, only what ended.
	// A package whose prepared bytes are still on a storage is kept until
	// RecordPreparedRemoved says they are gone.
	DeletePackagesEndedBefore(ctx context.Context, before time.Time, limit int) (int, error)

	// PackagesPreparing returns the ids of at most limit (1 to
	// MaxPackageWork) packages that are preparing and neither revoked nor
	// expired at now, oldest first: the work the preparing loop takes up
	// again after a restart.
	PackagesPreparing(ctx context.Context, now time.Time, limit int) ([]string, error)
	// PackageMembersToPrepare returns at most limit (1 to MaxPackageWork)
	// members of the package not yet prepared, in order of Ord, with the
	// archived Size and SHA256 they are converted from. NotFound when there
	// is no such package; none when it is not preparing.
	PackageMembersToPrepare(ctx context.Context, id string, limit int) ([]PackageMember, error)
	// RecordPreparedMember records what the prepared bytes of member ord
	// came to: its Size, SHA256 and CRC32 replace the archived ones and the
	// member is marked prepared. A member already prepared is left as it is
	// (a pass that went on after a restart records the same bytes twice).
	// A package that is not preparing, or whose prepared storage is not the
	// one in m.Storage, is a Precondition failure; NotFound when the package
	// or the member does not exist.
	RecordPreparedMember(ctx context.Context, id string, ord int, m PreparedMember) error
	// PreparedBytes returns the bytes of every prepared member of the
	// packages whose prepared bytes are still on a storage (not recorded
	// removed), whether the package ended or not: what the tenant's prepared
	// copies hold on its storages now.
	PreparedBytes(ctx context.Context) (int64, error)
	// LeavePreparedMemberOut takes member ord, which cannot be converted,
	// out of a preparing package and names it as left out: the later members
	// are numbered again, the package's files and parts follow, and the
	// row is added to its left-out rows. The package's last member cannot be
	// left out (a Precondition failure: the package is ended instead).
	// Nothing was served of a package that is preparing, so no offset a
	// client holds moves.
	LeavePreparedMemberOut(ctx context.Context, id string, ord int, left PackageLeftOut) (Package, error)
	// EndExpiredPackages tells, once for each, the packages that expired at
	// or before now without being revoked or gone: it writes their
	// download_expired events, in the transaction that marks them told, and
	// returns how many it told, at most limit (1 to MaxPackageWork).
	EndExpiredPackages(ctx context.Context, now time.Time, limit int) (int, error)
	// PackagesWithPreparedBytes returns at most limit (1 to MaxPackageWork)
	// packages that ended (revoked, gone, or expired at or before now) and
	// whose prepared bytes are still on their storage, oldest first.
	PackagesWithPreparedBytes(ctx context.Context, now time.Time, limit int) ([]PreparedCopy, error)
	// RecordPreparedRemoved says the prepared bytes of the package were
	// removed from its storage, with the audit entry that records why, in
	// one transaction. A package whose bytes are recorded removed is not
	// returned again; until then DeletePackagesEndedBefore keeps its row,
	// which is what names the bytes to remove. storage is where the pass
	// removed them from; when it is not the package's prepared storage now
	// (a storage switch changed what the name stands for meanwhile) the
	// record is a Precondition failure and the removal is done again at the
	// right place.
	RecordPreparedRemoved(ctx context.Context, id string, storage string, audit master.AuditEntry) error
}

// ValidatePackageID returns an Invalid error unless id can name a package.
func ValidatePackageID(id string) error { return master.ValidateID("package id", id) }

// validatePackageText checks a short free text of a package: UTF-8 without
// NUL or control characters, at most max bytes.
func validatePackageText(what, s string, min, max int) error {
	if err := validateText(what, s, min, max); err != nil {
		return err
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7F {
			return invalid("a " + what + " holds no control characters")
		}
	}
	return nil
}

// ValidatePackagePath returns an Invalid error unless p can be a member's
// path inside an archive: relative, of segments that are neither empty nor
// "." nor "..", with no backslash, NUL or control character. The rule that
// makes a path safe is the caller's; this is the check that a stored path
// could never leave the directory an archive is extracted to.
func ValidatePackagePath(p string) error {
	if err := validatePackageText("package member path", p, 1, MaxPackagePath); err != nil {
		return err
	}
	if strings.ContainsRune(p, '\\') {
		return invalid("a package member path has no backslash")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return invalid("a package member path is relative, of segments that are neither empty nor \".\" nor \"..\"")
		}
	}
	return nil
}

// ValidateNewPackage returns an Invalid error unless p, made at now, is a
// package that can be stored.
func ValidateNewPackage(p NewPackage, now time.Time) error {
	if err := ValidatePackageID(p.ID); err != nil {
		return err
	}
	if !validKeyID(p.OwnerKey) {
		return invalid("a package's owner is a key's id")
	}
	if err := master.ValidateTime("package creation time", now); err != nil {
		return err
	}
	if err := master.ValidateTime("package expiry", p.Expires); err != nil {
		return err
	}
	if !p.Expires.After(now) {
		return invalid("a package expires after it is made")
	}
	if p.State != PackageReady && p.State != PackagePreparing {
		return invalid("a new package is ready or preparing")
	}
	if p.MaxPerOwner < 0 {
		return invalid("a package's bound per owner is not negative")
	}
	if p.Format != PackageTar && p.Format != PackageZip {
		return invalid("a package's format is tar or zip")
	}
	if p.Layout != PackagePlain && p.Layout != PackageBagIt && p.Layout != PackageMedia {
		return invalid("a package's layout is plain, bagit or media")
	}
	if !p.Metadata.Valid() {
		return invalid("a package's metadata table is csv, jsonl or none")
	}
	if p.Layout == PackageMedia && p.PathTemplate != "" {
		return invalid("a package laid out as a file-set has no path template: the File IDs are its paths")
	}
	if err := validatePackageText("package path template", p.PathTemplate, 0, MaxPackagePathTemplate); err != nil {
		return err
	}
	if p.TransferSyntax != "" {
		if err := validateUID("package transfer syntax", p.TransferSyntax); err != nil {
			return err
		}
		if p.State != PackagePreparing {
			return invalid("a package served in another transfer syntax is made preparing: its bytes are written before it is ready")
		}
		if err := ValidateName("package prepared storage", p.PreparedStorage); err != nil {
			return err
		}
		if p.PartBytes != 0 {
			return invalid("a package served in another transfer syntax is not cut by a part size: its sizes are known only once it is prepared")
		}
	} else if p.PreparedStorage != "" {
		return invalid("a package served as archived has no prepared storage")
	}
	if p.PartBytes < 0 {
		return invalid("a package's part size is not negative; zero is one part")
	}
	if err := master.ValidateTime("package archive time", p.FixedTime); err != nil {
		return err
	}
	if p.SafePathVersion < 1 {
		return invalid("a package names the version of the path rule that made its paths")
	}
	if p.TokenSHA256.IsZero() {
		return invalid("a package carries the SHA-256 of its link's token")
	}
	if p.State == PackageReady && p.ETag == "" {
		return invalid("a ready package has an etag")
	}
	if err := validatePackageText("package etag", p.ETag, 0, MaxPackageETag); err != nil {
		return err
	}
	return validatePackageText("package description", p.Description, 0, MaxPackageDescription)
}

// ValidatePackageMembers returns an Invalid error unless members are the
// members of a package of the part bound given: one to MaxPackageMembers,
// Ord dense from 0 in the order given, Part from 0, never going back and
// never skipping one, at most MaxPartMembers in a part (and a later part
// without a part bound only after a full one), paths and instances
// each once, sizes not negative, a checksum each.
func ValidatePackageMembers(members []PackageMember, partBytes int64) error {
	if len(members) == 0 || len(members) > MaxPackageMembers {
		return invalid("a package holds 1 to " + strconv.Itoa(MaxPackageMembers) + " instances")
	}
	paths := make(map[string]struct{}, len(members))
	uids := make(map[string]struct{}, len(members))
	part, inPart := 0, 0
	for i, m := range members {
		if m.Ord != i {
			return invalid("the members of a package are numbered from 0 in order: member " + strconv.Itoa(i) +
				" is numbered " + strconv.Itoa(m.Ord))
		}
		if m.Part != part && m.Part != part+1 {
			return invalid("the parts of a package run from 0, each after the one before: member " + strconv.Itoa(i) +
				" is in part " + strconv.Itoa(m.Part))
		}
		if m.Part != part {
			// Without a byte bound a part ends only when it is full.
			if partBytes == 0 && inPart != MaxPartMembers {
				return invalid("a package with no part bound has a later part only after a part of " + strconv.Itoa(MaxPartMembers) + " members")
			}
			inPart = 0
		}
		if inPart++; inPart > MaxPartMembers {
			return invalid("a part holds at most " + strconv.Itoa(MaxPartMembers) + " members")
		}
		part = m.Part
		if err := ValidateInstanceUID(m.SOPInstanceUID); err != nil {
			return err
		}
		if err := ValidatePackagePath(m.Path); err != nil {
			return err
		}
		if m.Size < 0 {
			return invalid("a package member's size is not negative")
		}
		if m.SHA256.IsZero() {
			return invalid("a package member carries its SHA-256")
		}
		if _, dup := paths[m.Path]; dup {
			return invalid("a path is the archive's once: " + m.Path)
		}
		paths[m.Path] = struct{}{}
		if _, dup := uids[m.SOPInstanceUID]; dup {
			return invalid("an instance is a package's member once: " + m.SOPInstanceUID)
		}
		uids[m.SOPInstanceUID] = struct{}{}
	}
	return nil
}

// ValidatePackageLeftOut returns an Invalid error unless rows can be the
// left-out rows of a package.
func ValidatePackageLeftOut(rows []PackageLeftOut) error {
	if len(rows) > MaxPackageLeftOut {
		return invalid("a package names at most " + strconv.Itoa(MaxPackageLeftOut) + " references it left out")
	}
	for _, r := range rows {
		if err := validatePackageText("left-out reference", r.Ref, 1, MaxPackageRef); err != nil {
			return err
		}
		if err := validatePackageText("left-out reason", r.Reason, 1, MaxPackageReason); err != nil {
			return err
		}
	}
	return nil
}

// ValidatePackageFiles returns an Invalid error unless files can be the
// computed files of a package of parts parts: a known name, a part of the
// package, not empty, within MaxPackageFileBytes, each name once in a part.
func ValidatePackageFiles(files []PackageFile, parts int) error {
	seen := map[string]struct{}{}
	for _, f := range files {
		switch f.Name {
		case PackageFileDICOMDIR, PackageFileMetadataCSV, PackageFileMetadataJSONL, PackageFileLeftOut, PackageFileDataset:
		default:
			return invalid("a package's computed file is a DICOMDIR, metadata.csv, metadata.jsonl, left-out.txt or dataset-members.txt")
		}
		if f.Part < 0 || f.Part >= parts {
			return invalid("a package's computed file is in one of its parts")
		}
		if len(f.Content) == 0 || len(f.Content) > MaxPackageFileBytes {
			return invalid("a package's computed file is 1 to " + strconv.Itoa(MaxPackageFileBytes) + " bytes")
		}
		k := strconv.Itoa(f.Part) + "/" + f.Name
		if _, dup := seen[k]; dup {
			return invalid("a package's computed file is in a part once: " + f.Name)
		}
		seen[k] = struct{}{}
	}
	return nil
}

// ValidatePackage returns an Invalid error unless p, its members and its
// left-out rows, made at now, can be stored.
func ValidatePackage(p NewPackage, members []PackageMember, leftOut []PackageLeftOut, now time.Time) error {
	if err := ValidateNewPackage(p, now); err != nil {
		return err
	}
	if err := ValidatePackageMembers(members, p.PartBytes); err != nil {
		return err
	}
	if len(p.Series) != 0 && len(p.Series) != len(members) {
		return invalid("a package names the series of every member, or of none")
	}
	if err := ValidatePackageFiles(p.Files, members[len(members)-1].Part+1); err != nil {
		return err
	}
	return ValidatePackageLeftOut(leftOut)
}

// ValidatePackageFilter returns an Invalid error unless f can filter a list.
func ValidatePackageFilter(f PackageFilter) error {
	if f.OwnerKey != "" && !validKeyID(f.OwnerKey) {
		return invalid("a package's owner is a key's id")
	}
	if f.State != "" && !f.State.Valid() {
		return invalid("a package's state is ready, preparing or gone")
	}
	if !f.IncludeExpired {
		return master.ValidateTime("time expiry is judged at", f.Now)
	}
	return nil
}

// Validate returns an Invalid error unless c is a move a package can make.
func (c PackageStateChange) Validate() error {
	switch c.State {
	case PackageReady:
		if c.Reason != "" {
			return invalid("only a package that is gone has a reason")
		}
		if c.ETag == "" {
			return invalid("a package made ready has its etag")
		}
	case PackageGone:
		if c.ETag != "" || c.Bytes != 0 || len(c.Files) != 0 {
			return invalid("a package that is gone takes no etag, size or files")
		}
		if err := validatePackageText("reason a package is gone", c.Reason, 1, MaxPackageReason); err != nil {
			return err
		}
		return nil
	default:
		return invalid("a package moves to ready or to gone")
	}
	if c.Bytes < 0 {
		return invalid("a package's size is not negative")
	}
	return validatePackageText("package etag", c.ETag, 1, MaxPackageETag)
}

// PackageDataChanged is the answer for a package whose instances' series
// changed labels between its plan and its storing (NewPackage.Series): an
// Aborted failure, since asking again plans it on the labels as they are.
func PackageDataChanged() error {
	return fault.New(fault.Aborted, "the data changed while the package was made (a series it holds was relabeled or moved); ask again")
}

// PackageNotFound is the answer for a package the tenant does not hold.
func PackageNotFound() error {
	return fault.New(fault.NotFound, "the tenant has no download package with that id or link")
}

// PackageTaken is the answer for a package whose id or token the tenant
// already holds.
func PackageTaken() error {
	return fault.New(fault.Conflict, "the tenant already has a download package with that id or token")
}
