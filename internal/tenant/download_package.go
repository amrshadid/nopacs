// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"strconv"
	"time"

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
