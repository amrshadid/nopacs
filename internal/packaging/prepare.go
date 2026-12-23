// SPDX-License-Identifier: Apache-2.0

package packaging

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash/crc32"
	"log/slog"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/transcode"
)

// Why a member is left out of a prepared package: what the manifest says
// of it, as a member left out at creation says why it was.
const (
	// LeftTooLarge is an instance past transcode.max-bytes, stored or
	// decoded.
	LeftTooLarge = "too large to convert in the requested transfer syntax (transcode.max-bytes)"
	// LeftNotConvertible is an instance that no lossless coder can write in
	// the requested transfer syntax.
	LeftNotConvertible = "cannot be converted without loss into the requested transfer syntax"
)

// goneNoMember and goneTooLarge are the reasons a package being prepared
// ends: every member left out, or the converted bytes past the tenant's
// download.package-bytes.
const (
	goneNoMember = "no instance of the package could be converted into the requested transfer syntax"
	goneTooLarge = "the converted instances hold more bytes than the tenant's download.package-bytes allows"
	// goneTooManyPrepared: the converted copies of the tenant's packages
	// would hold more than download.prepared-bytes.
	goneTooManyPrepared = "the converted copies of the tenant's packages would hold more bytes than its download.prepared-bytes allows"
	// goneOverQuota: the converted copies are written to the tenant's
	// storage, so they count against quota.bytes as every file there does.
	goneOverQuota = tenant.PackageGoneOverQuota
)

// prepareBatch is how many members one look at the database takes up.
const prepareBatch = 64

// PrepareDB is what the preparation of a package reads and writes of the
// tenant's database.
type PrepareDB interface {
	Package(ctx context.Context, id string) (tenant.Package, error)
	PackageMembers(ctx context.Context, id string, part int, page master.Page) ([]tenant.PackageMember, string, error)
	PackageMembersToPrepare(ctx context.Context, id string, limit int) ([]tenant.PackageMember, error)
	PackageLeftOut(ctx context.Context, id string) ([]tenant.PackageLeftOut, error)
	RecordPreparedMember(ctx context.Context, id string, ord int, m tenant.PreparedMember) error
	PreparedBytes(ctx context.Context) (int64, error)
	LeavePreparedMemberOut(ctx context.Context, id string, ord int, left tenant.PackageLeftOut) (tenant.Package, error)
	SetPackageState(ctx context.Context, id string, c tenant.PackageStateChange) (tenant.Package, error)
	InstanceSeriesPaths(ctx context.Context, uids []string) (map[string]label.Path, error)
	HeldInstance(ctx context.Context, path label.Path, sopInstanceUID string) (tenant.SeriesInstance, error)
}

// Source opens archived objects for reading, checked and failing over to a
// replica as every other read does (checkedread.Stores).
type Source interface {
	Open(ctx context.Context, obj checkedread.Object, offset, length int64) (checkedread.Opened, error)
}

// Decoder bounds the transcodes the server makes at once and what one holds
// (checkedread.Slots), the same bounds DICOMweb and the senders keep.
type Decoder interface {
	TakeDecode(ctx context.Context) (func(), error)
	DecodeBounds() (maxBytes int64, concurrent int)
}

// PrepareConfig is what a Preparer works with.
type PrepareConfig struct {
	// DB is the tenant's database; its writes may be fenced.
	DB PrepareDB
	// Source reads the archived instances and the series' metadata files.
	Source Source
	// Catalog is what the files the archive writes itself are made from
	// (Computed).
	Catalog CatalogReads
	// Headers and HeaderLimit read the header of a member whose metadata line
	// omitted its data set (Computed); both may be nil.
	Headers     HeaderSource
	HeaderLimit func(ctx context.Context) (int64, error)
	// Decode bounds the transcodes.
	Decode Decoder
	// Open opens the storage a package's converted bytes are written to,
	// by name; the preparer closes it.
	Open func(ctx context.Context, storage string) (blob.Store, error)
	// MaxBytes returns the tenant's download.package-bytes.
	MaxBytes func(ctx context.Context) (int64, error)
	// Quota returns the tenant's quota bounds; nil, or a quota.bytes of 0,
	// sets none.
	Quota func(ctx context.Context) (tenant.QuotaBounds, error)
	// Use returns what the tenant holds against its quota (tenant.Quotas);
	// it is read when Quota names a bound.
	Use func(ctx context.Context) (tenant.QuotaUse, error)
	// MaxPrepared returns the tenant's download.prepared-bytes.
	MaxPrepared func(ctx context.Context) (int64, error)
	// Reserve returns the installation's storage.reserve, the free space a
	// write leaves on a storage, as reception keeps it.
	Reserve func(ctx context.Context) (settings.Reserve, error)
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Log is where a member left out is said; nil logs nothing.
	Log *slog.Logger
}

// Preparer converts the members of a package that asked for another
// transfer syntax, once, and writes the result to the package's own place
// on the tenant's storage, so the link serves bytes whose size and checksum
// were fixed before the first request (a ZIP's headers and a manifest need
// them in advance). Its state is the database's: a member is prepared or it
// is not, so a pass that ends anywhere, a restart included, is taken up
// where it stopped.
type Preparer struct{ cfg PrepareConfig }

// NewPreparer returns a Preparer over cfg, or an Invalid error when a part
// of cfg is missing.
func NewPreparer(cfg PrepareConfig) (*Preparer, error) {
	if cfg.DB == nil || cfg.Source == nil || cfg.Catalog == nil || cfg.Decode == nil || cfg.Open == nil || cfg.MaxBytes == nil ||
		cfg.MaxPrepared == nil || cfg.Reserve == nil {
		return nil, fault.New(fault.Invalid, "a preparer needs a database, a source, the catalog, the decode bounds, a storage opener, the package and prepared size bounds and the storage reserve")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Preparer{cfg: cfg}, nil
}

// Prepare takes the package id as far as it goes: it converts each member
// not yet converted, leaves out the ones that cannot be, and, when every one
// is written, fixes the package's bytes and makes it ready. A package that
// is not preparing is left alone. An error is a pass that could not finish
// (a storage or a database that did not answer); the next pass goes on.
func (p *Preparer) Prepare(ctx context.Context, id string) error {
	pk, err := p.cfg.DB.Package(ctx, id)
	if err != nil {
		return err
	}
	if pk.State != tenant.PackagePreparing || pk.TransferSyntax == "" {
		return nil
	}
	store, err := p.cfg.Open(ctx, pk.PreparedStorage)
	if err != nil {
		return err
	}
	defer store.Close()
	// One tenant's packages are prepared one at a time, so the total read
	// here, with what this pass writes added, is the total at each write.
	b := budget{}
	if b.used, err = p.cfg.DB.PreparedBytes(ctx); err != nil {
		return err
	}
	if b.most, err = p.cfg.MaxPrepared(ctx); err != nil {
		return err
	}
	if b.reserve, err = p.cfg.Reserve(ctx); err != nil {
		return err
	}
	if p.cfg.Quota != nil {
		bounds, err := p.cfg.Quota(ctx)
		if err != nil {
			return err
		}
		if bounds.Bytes > 0 && p.cfg.Use != nil {
			use, err := p.cfg.Use(ctx)
			if err != nil {
				return err
			}
			b.quota, b.elsewhere = bounds.Bytes, use.Bytes()-use.PreparedBytes
		}
	}
	for {
		todo, err := p.cfg.DB.PackageMembersToPrepare(ctx, id, prepareBatch)
		if err != nil {
			return err
		}
		if len(todo) == 0 {
			break
		}
		for _, m := range todo {
			if err := ctx.Err(); err != nil {
				return err
			}
			step, err := p.member(ctx, pk, m, store, &b)
			if err != nil {
				return err
			}
			if step == stepEnded {
				return nil
			}
			if step == stepLeftOut {
				// The later members were numbered again: look again.
				break
			}
		}
	}
	return p.finish(ctx, pk)
}

// step is what a member's turn did to the pass.
type step int

const (
	// stepDone: the member is written and recorded.
	stepDone step = iota
	// stepLeftOut: the member was left out, which numbers the later ones
	// again, so the pass looks at the database again.
	stepLeftOut
	// stepEnded: the package ended (every member left out).
	stepEnded
)

// budget is what a pass may still write: the bytes the tenant's prepared
// copies hold, the most they may (download.prepared-bytes), and the free
// space every write leaves on the storage (storage.reserve).
type budget struct {
	used, most int64
	reserve    settings.Reserve
	// quota is the tenant's quota.bytes, 0 for none, and elsewhere what the
	// quota counts besides the prepared copies (the catalog's files, what
	// corrections have not purged, what receptions hold).
	quota, elsewhere int64
}

// room refuses a write of n bytes: the reason the package ends when it
// would carry the prepared copies past their bound, or an Exhausted error,
// which leaves the package to the next pass, when the storage is below its
// reserve, as reception refuses a file then. A storage that cannot say its
// space is not called full, as reception does not call it.
func (b *budget) room(ctx context.Context, store blob.Store, storage string, n int64) (string, error) {
	if b.used+n > b.most {
		return goneTooManyPrepared, nil
	}
	// A package whose copies would pass the quota is ended, as a file a
	// reception receives is refused then; the copies already written stay
	// counted in the use, so the check is the whole use plus this write.
	if b.quota > 0 && b.elsewhere+b.used+n > b.quota {
		return goneOverQuota, nil
	}
	u, err := store.Usage(ctx)
	if err == nil && u.Known && u.Free-n < b.reserve.Of(u.Total) {
		return "", fault.New(fault.Exhausted, "the storage "+storage+" holds less free space than storage.reserve keeps; the package is prepared once space is freed")
	}
	return "", nil
}

// member prepares one member.
func (p *Preparer) member(ctx context.Context, pk tenant.Package, m tenant.PackageMember, store blob.Store, b *budget) (step, error) {
	out, why, path, err := p.convert(ctx, pk, m)
	if err != nil {
		return stepDone, err
	}
	if why != "" {
		// Named as every other reference a package left out is: by the
		// archive's labels, down to the instance.
		ref := path.Patient + "/" + path.Study + "/" + path.Series + "/" + m.SOPInstanceUID
		_, err := p.cfg.DB.LeavePreparedMemberOut(ctx, pk.ID, m.Ord, tenant.PackageLeftOut{Ref: ref, Reason: why})
		switch {
		case err == nil:
			if p.cfg.Log != nil {
				p.cfg.Log.Info("package preparation: an instance was left out", "package", pk.ID, "ord", m.Ord, "reason", why)
			}
			return stepLeftOut, nil
		case fault.KindOf(err) == fault.Precondition:
			// The package's last member: nothing is left to serve.
			return stepEnded, p.end(ctx, pk, goneNoMember)
		}
		return stepDone, err
	}
	why, err = b.room(ctx, store, pk.PreparedStorage, int64(len(out)))
	switch {
	case err != nil:
		return stepDone, err
	case why != "":
		// The bytes this package wrote so far are removed with it, as those
		// of every package that ends.
		return stepEnded, p.end(ctx, pk, why)
	}
	w, err := store.Put(ctx, tenant.PreparedKey(pk.ID, m.Ord), bytes.NewReader(out))
	if err != nil {
		return stepDone, err
	}
	b.used += w.Size
	err = p.cfg.DB.RecordPreparedMember(ctx, pk.ID, m.Ord, tenant.PreparedMember{
		Size: w.Size, SHA256: tenant.SHA256(w.SHA256), CRC32: crc32.ChecksumIEEE(out), Storage: pk.PreparedStorage})
	if fault.KindOf(err) == fault.Precondition {
		// The record was refused (the package ended, or a storage switch
		// changed which storage its name stands for): the object just written
		// is a converted copy no row names, so it is removed now, not left
		// for a clean-up that looks only where the row says.
		if _, perr := store.Purge(ctx, tenant.PreparedKey(pk.ID, m.Ord)); perr != nil {
			return stepDone, fmt.Errorf("%w; and the converted copy just written could not be removed: %s", err, perr.Error())
		}
	}
	return stepDone, err
}

// convert returns the bytes of member m in the package's transfer syntax, or
// the reason it is left out, with the labels of its series. It reads the
// archived instance whole under one of the server's decode places, checks it
// against what the package recorded, and copies it unchanged when it is
// stored in the syntax asked for.
func (p *Preparer) convert(ctx context.Context, pk tenant.Package, m tenant.PackageMember) ([]byte, string, label.Path, error) {
	paths, err := p.cfg.DB.InstanceSeriesPaths(ctx, []string{m.SOPInstanceUID})
	if err != nil {
		return nil, "", label.Path{}, err
	}
	path, ok := paths[m.SOPInstanceUID]
	if !ok {
		return nil, "", path, fault.New(fault.DataLoss, "an instance of the package is no longer in the catalog")
	}
	out, why, err := p.convertAt(ctx, pk, m, path)
	return out, why, path, err
}

// convertAt is convert for an instance of the series at path.
func (p *Preparer) convertAt(ctx context.Context, pk tenant.Package, m tenant.PackageMember, path label.Path) ([]byte, string, error) {
	in, err := p.cfg.DB.HeldInstance(ctx, path, m.SOPInstanceUID)
	if err != nil {
		return nil, "", err
	}
	if in.ArchivedSHA256 != m.SHA256 || in.Length != m.Size {
		return nil, "", fault.New(fault.DataLoss, "an instance of the package is no longer as it was archived")
	}
	maxBytes, _ := p.cfg.Decode.DecodeBounds()
	if in.Length > maxBytes {
		return nil, LeftTooLarge, nil
	}
	give, err := p.cfg.Decode.TakeDecode(ctx)
	if err != nil {
		return nil, "", err
	}
	defer give()
	opened, err := p.cfg.Source.Open(ctx, checkedread.InstanceObject(in, "", path), in.Offset, in.Length)
	if err != nil {
		return nil, "", err
	}
	file, err := transcode.Whole(nil, opened.Body, in.Length, maxBytes)
	_ = opened.Body.Close()
	switch {
	case errors.Is(err, transcode.ErrTooLarge):
		return nil, LeftTooLarge, nil
	case err != nil:
		return nil, "", err
	case int64(len(file)) != in.Length || sha256.Sum256(file) != [32]byte(m.SHA256):
		return nil, "", fault.New(fault.DataLoss, "an instance of the package is not what was archived")
	}
	stored, err := header.ReadTransferSyntax(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		return nil, LeftNotConvertible, nil
	}
	if stored == pk.TransferSyntax {
		return file, "", nil
	}
	info, err := transcode.Inspect(file)
	switch {
	case err != nil:
		return nil, LeftNotConvertible, nil
	case info.Decoded > maxBytes:
		return nil, LeftTooLarge, nil
	case !transcode.CanCode(stored, info, pk.TransferSyntax):
		return nil, LeftNotConvertible, nil
	}
	conv, _, err := transcode.ConvertFile(file, pk.TransferSyntax)
	if err != nil {
		// A conversion that fails on this instance's own content fails
		// again: it is left out, as DICOMweb leaves it out.
		return nil, LeftNotConvertible, nil
	}
	return conv, "", nil
}

// finish fixes a package whose every member is prepared: the entity tag over
// its members as they now are, its total size, and the move to ready. A
// package whose converted bytes pass download.package-bytes ends instead.
func (p *Preparer) finish(ctx context.Context, pk tenant.Package) error {
	cur, err := p.cfg.DB.Package(ctx, pk.ID)
	if err != nil {
		return err
	}
	if cur.State != tenant.PackagePreparing {
		return nil
	}
	var members []tenant.PackageMember
	var total int64
	for part := range cur.Parts {
		page := master.Page{Limit: master.MaxPageLimit}
		for {
			got, next, err := p.cfg.DB.PackageMembers(ctx, cur.ID, part, page)
			if err != nil {
				return err
			}
			members = append(members, got...)
			if next == "" {
				break
			}
			page.Cursor = next
		}
	}
	for _, m := range members {
		if !m.Prepared {
			return fault.New(fault.Internal, "a member of package "+cur.ID+" is not prepared at its end")
		}
		total += m.Size
	}
	limit, err := p.cfg.MaxBytes(ctx)
	if err != nil {
		return err
	}
	if total > limit {
		return p.end(ctx, cur, goneTooLarge)
	}
	left, err := p.cfg.DB.PackageLeftOut(ctx, cur.ID)
	if err != nil {
		return err
	}
	files, err := Computed{DB: p.cfg.Catalog, Source: p.cfg.Source, Headers: p.cfg.Headers, HeaderLimit: p.cfg.HeaderLimit}.Files(ctx, cur, members, left)
	switch {
	case fault.KindOf(err) == fault.Precondition || fault.KindOf(err) == fault.Invalid:
		// An instance that cannot be indexed stays so: the package ends with
		// the reason, and its maker asks for another layout.
		return p.end(ctx, cur, fault.Message(err))
	case err != nil:
		return err
	}
	shape := Shape{ID: cur.ID, Format: cur.Format, Layout: cur.Layout, Metadata: cur.Metadata, PartBytes: cur.PartBytes, FixedTime: cur.FixedTime, SafePathVersion: cur.SafePathVersion}
	_, err = p.cfg.DB.SetPackageState(ctx, cur.ID, tenant.PackageStateChange{
		State: tenant.PackageReady, ETag: shape.ETag(members, cur.Parts, files), Bytes: total, Files: files, At: p.cfg.Now()})
	return err
}

// end makes the package gone with the reason; a package that ended some
// other way meanwhile (revoked, expired) is left as it is.
func (p *Preparer) end(ctx context.Context, pk tenant.Package, reason string) error {
	_, err := p.cfg.DB.SetPackageState(ctx, pk.ID, tenant.PackageStateChange{State: tenant.PackageGone, Reason: reason, At: p.cfg.Now()})
	return err
}

// RemovePrepared removes every converted object of the package from its
// storage and returns how many it removed. Only keys under the package's own
// prefix are touched, never an archived instance's.
func RemovePrepared(ctx context.Context, store blob.Store, id string) (int, error) {
	prefix := tenant.PreparedPrefix(id)
	removed := 0
	for {
		// Each look starts over: what was listed is deleted, so the first
		// page is the next one.
		page, err := store.List(ctx, blob.ListOptions{Prefix: prefix, Limit: 1000})
		if err != nil {
			return removed, err
		}
		for _, k := range page.Keys {
			if !strings.HasPrefix(k, prefix) {
				return removed, fault.New(fault.Internal, "a listing under a package's prefix returned a key outside it")
			}
			// Purge, not Delete: a converted instance is a copy of a patient's
			// file, and on a versioned bucket a delete leaves the bytes behind
			// as a noncurrent version.
			if _, err := store.Purge(ctx, k); err != nil {
				return removed, err
			}
			removed++
		}
		if len(page.Keys) == 0 {
			break
		}
	}
	if d, ok := store.(blob.DirPruner); ok {
		if err := d.RemoveEmptyDirs(ctx, strings.TrimSuffix(prefix, "/")); err != nil {
			return removed, err
		}
	}
	return removed, nil
}
