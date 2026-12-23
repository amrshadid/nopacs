// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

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
