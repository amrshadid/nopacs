// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The cursor names of the lists of download packages.
const (
	// ListPackages is the packages' list name, the first field of its cursors.
	ListPackages = "tenant-packages"
	// ListPackageMembers is the members' list name.
	ListPackageMembers = "tenant-package-members"
)

// packageBatch is how many member rows one INSERT writes, and how many
// instances one check of the catalog reads: 500 rows of eight columns stay
// under the smallest limit on the parameters of one statement of either
// database.
const packageBatch = 500

// packageColumns are the columns scanPackage reads, in its order.
const packageColumns = `id, owner_key, created, expires, revoked, state, gone_reason, format, layout, path_template, transfer_syntax,
	part_bytes, fixed_time, safe_path_version, token_sha256, etag, files, bytes, parts, masked, description, prepared_storage, metadata`

// scanPackage reads one row of packageColumns.
func scanPackage(r Row) (tenant.Package, error) {
	var p tenant.Package
	var created, expires, revoked, fixed DBTime
	var gone sql.NullString
	var state, format, layout, metadata string
	var token []byte
	err := r.Scan(&p.ID, &p.OwnerKey, &created, &expires, &revoked, &state, &gone, &format, &layout, &p.PathTemplate, &p.TransferSyntax,
		&p.PartBytes, &fixed, &p.SafePathVersion, &token, &p.ETag, &p.Files, &p.Bytes, &p.Parts, &p.Masked, &p.Description, &p.PreparedStorage, &metadata)
	p.Created, p.Expires, p.Revoked, p.FixedTime = created.T, expires.T, revoked.T, fixed.T
	p.State, p.Format, p.Layout = tenant.PackageState(state), tenant.PackageFormat(format), tenant.PackageLayout(layout)
	p.Metadata = tenant.PackageMetadata(metadata)
	p.GoneReason = gone.String
	p.TokenSHA256 = ToSHA256(token)
	return p, err
}

// memberColumns are the columns scanPackageMember reads, in its order.
const memberColumns = `ord, part, sop_instance_uid, path, size, sha256, crc32, prepared`

// scanPackageMember reads one row of memberColumns.
func scanPackageMember(r Row) (tenant.PackageMember, error) {
	var m tenant.PackageMember
	var sum []byte
	var crc sql.NullInt64
	err := r.Scan(&m.Ord, &m.Part, &m.SOPInstanceUID, &m.Path, &m.Size, &sum, &crc, &m.Prepared)
	m.SHA256, m.CRC32 = ToSHA256(sum), crc32FromColumn(crc)
	return m, err
}

// packageInTx reads the package where selects (a constant of this file, with
// one parameter) inside a transaction, the row with the lock given, or
// NotFound.
func packageInTx(ctx context.Context, tx SendingTx, where string, arg any, lock string) (tenant.Package, error) {
	var out tenant.Package
	found := false
	// #nosec G202 -- the columns and where are constants of this file; the value is a parameter.
	err := tx.Query(ctx, `SELECT `+packageColumns+` FROM packages WHERE `+where+lock, []any{arg}, func(r Row) error {
		var err error
		found = true
		out, err = scanPackage(r)
		return err
	})
	if err == nil && !found {
		err = tenant.PackageNotFound()
	}
	return out, err
}

// CreatePackage implements tenant.Packages. The id and token are looked up,
// each member's instance is read with its row held (FOR SHARE where the
// database has row locks), and the rows are written, in one transaction: a
// change that would make a member other than archived waits for the commit,
// then finds the package and ends it.
func (k Sending) CreatePackage(ctx context.Context, p tenant.NewPackage, members []tenant.PackageMember, leftOut []tenant.PackageLeftOut,
	now time.Time, audit master.AuditEntry) (tenant.Package, error) {
	if err := tenant.ValidatePackage(p, members, leftOut, now); err != nil {
		return tenant.Package{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Package{}, err
	}
	out := tenant.Package{ID: p.ID, OwnerKey: p.OwnerKey, Created: now.UTC(), Expires: p.Expires.UTC(), State: p.State, Format: p.Format,
		Layout: p.Layout, PathTemplate: p.PathTemplate, TransferSyntax: p.TransferSyntax, PartBytes: p.PartBytes, FixedTime: p.FixedTime.UTC(),
		SafePathVersion: p.SafePathVersion, TokenSHA256: p.TokenSHA256, ETag: p.ETag, Masked: p.Masked, Description: p.Description,
		PreparedStorage: p.PreparedStorage, Metadata: p.Metadata, Files: int64(len(members)), Parts: members[len(members)-1].Part + 1}
	for _, m := range members {
		out.Bytes += m.Size
	}
	err := k.Host.Write(ctx, "the download package cannot be stored", func(tx SendingTx) error {
		if err := tx.LockOwner(ctx, "packages", p.OwnerKey); err != nil {
			return err
		}
		taken, err := exists(ctx, tx, `SELECT 1 FROM packages WHERE id = ? OR token_sha256 = ?`, p.ID, p.TokenSHA256[:])
		if err != nil {
			return err
		}
		if taken {
			return tenant.PackageTaken()
		}
		if p.MaxPerOwner > 0 {
			var live int64
			err := tx.Query(ctx, `SELECT COUNT(*) FROM packages WHERE owner_key = ? AND revoked IS NULL AND state <> ? AND expires > ?`,
				[]any{p.OwnerKey, string(tenant.PackageGone), k.D.Time(now.UTC())}, func(r Row) error { return r.Scan(&live) })
			if err != nil {
				return err
			}
			if live >= p.MaxPerOwner {
				return tenant.Precondition(tenant.PackagesPerOwnerReason(p.MaxPerOwner))
			}
		}
		if err := k.checkPackageMembersHeld(ctx, tx, p, members); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO packages (`+packageColumns+`) VALUES (?, ?, ?, ?, NULL, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			out.ID, out.OwnerKey, k.D.Time(out.Created), k.D.Time(out.Expires), string(out.State), string(out.Format), string(out.Layout),
			out.PathTemplate, out.TransferSyntax, out.PartBytes, k.D.Time(out.FixedTime), out.SafePathVersion, out.TokenSHA256[:], out.ETag,
			out.Files, out.Bytes, out.Parts, k.D.Bool(out.Masked), out.Description, out.PreparedStorage, string(out.Metadata)); err != nil {
			return err
		}
		if err := insertPackageMembers(ctx, tx, p.ID, members); err != nil {
			return err
		}
		if err := insertPackageLeftOut(ctx, tx, p.ID, leftOut); err != nil {
			return err
		}
		if err := insertPackageFiles(ctx, tx, p.ID, p.Files); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, nil)
	})
	if err != nil {
		return tenant.Package{}, err
	}
	return out, nil
}

// heldRow is what checkPackageMembersHeld reads of one instance row: its
// archived checksum and the labels of its series.
type heldRow struct {
	sum  tenant.SHA256
	path label.Path
}

// checkPackageMembersHeld refuses a package one of whose members' instance
// is not held, or is archived as other bytes than the member's checksum: a
// Precondition failure naming the first such member in order. A package
// served in another transfer syntax holds the checksum of the bytes it will
// serve, which no catalog row has, so only that its instance is held is
// asked of it. When the package names the series labels its paths were made
// from (NewPackage.Series), a member whose series has other labels now (a
// relabel or a move that committed while the package was planned) refuses
// it as Aborted: its paths would name labels the catalog no longer holds.
// The rows read are held, the series' with the instances', so none changes
// before the commit.
func (k Sending) checkPackageMembersHeld(ctx context.Context, tx SendingTx, p tenant.NewPackage, members []tenant.PackageMember) error {
	for start := 0; start < len(members); start += packageBatch {
		chunk := members[start:min(start+packageBatch, len(members))]
		args := make([]any, len(chunk))
		for i, m := range chunk {
			args[i] = m.SOPInstanceUID
		}
		held := make(map[string][]heldRow, len(chunk))
		// The labels are read only when the package names them, with the
		// series rows held as well, so a relabel waits for the commit.
		q := `SELECT sop_instance_uid, coalesce(archived_sha256, sha256), CAST('' AS TEXT), CAST('' AS TEXT), CAST('' AS TEXT)
			FROM instances WHERE sop_instance_uid IN (`
		if len(p.Series) != 0 {
			q = `SELECT i.sop_instance_uid, coalesce(i.archived_sha256, i.sha256), s.patient_label, s.study_label, s.label
				FROM instances i JOIN series s ON s.id = i.series_id WHERE i.sop_instance_uid IN (`
		}
		// #nosec G202 -- the statement is a constant and marks only placeholders; values are parameters.
		err := tx.Query(ctx, q+marks(len(chunk))+`)`+k.D.ShareAll, args, func(r Row) error {
			var uid string
			var sum []byte
			var h heldRow
			if err := r.Scan(&uid, &sum, &h.path.Patient, &h.path.Study, &h.path.Series); err != nil {
				return err
			}
			h.sum = ToSHA256(sum)
			held[uid] = append(held[uid], h)
			return nil
		})
		if err != nil {
			return err
		}
		for i, m := range chunk {
			rows, ok := held[m.SOPInstanceUID]
			if !ok {
				return tenant.Precondition("member " + strconv.Itoa(m.Ord) + " is instance " + m.SOPInstanceUID + ", which the tenant does not hold")
			}
			same, placed := false, false
			for _, h := range rows {
				if p.TransferSyntax != "" || h.sum == m.SHA256 {
					same = true
					placed = placed || len(p.Series) == 0 || h.path == p.Series[start+i]
				}
			}
			switch {
			case !same:
				return tenant.Precondition("member " + strconv.Itoa(m.Ord) + " is instance " + m.SOPInstanceUID +
					", which is archived with another checksum than the package's")
			case !placed:
				return tenant.PackageDataChanged()
			}
		}
	}
	return nil
}

// insertPackageMembers writes the members in batches.
func insertPackageMembers(ctx context.Context, tx SendingTx, id string, members []tenant.PackageMember) error {
	for start := 0; start < len(members); start += packageBatch {
		chunk := members[start:min(start+packageBatch, len(members))]
		args := make([]any, 0, len(chunk)*8)
		for _, m := range chunk {
			args = append(args, id, m.Ord, m.Part, m.SOPInstanceUID, m.Path, m.Size, m.SHA256[:], CRC32Value(m.CRC32))
		}
		row := "(?, ?, ?, ?, ?, ?, ?, ?)"
		q := `INSERT INTO package_members (package_id, ord, part, sop_instance_uid, path, size, sha256, crc32) VALUES ` +
			strings.TrimSuffix(strings.Repeat(row+", ", len(chunk)), ", ")
		if _, err := tx.Exec(ctx, q, args...); err != nil {
			return err
		}
	}
	return nil
}

// insertPackageLeftOut writes the left-out rows in batches, numbered in
// the order given.
func insertPackageLeftOut(ctx context.Context, tx SendingTx, id string, rows []tenant.PackageLeftOut) error {
	for start := 0; start < len(rows); start += packageBatch {
		chunk := rows[start:min(start+packageBatch, len(rows))]
		args := make([]any, 0, len(chunk)*4)
		for i, r := range chunk {
			args = append(args, id, start+i, r.Ref, r.Reason)
		}
		q := `INSERT INTO package_left_out (package_id, ord, ref, reason) VALUES ` +
			strings.TrimSuffix(strings.Repeat("(?, ?, ?, ?), ", len(chunk)), ", ")
		if _, err := tx.Exec(ctx, q, args...); err != nil {
			return err
		}
	}
	return nil
}

// insertPackageFiles writes the files the archive writes itself, one row each.
func insertPackageFiles(ctx context.Context, tx SendingTx, id string, files []tenant.PackageFile) error {
	for _, f := range files {
		if _, err := tx.Exec(ctx, `INSERT INTO package_files (package_id, part, name, content) VALUES (?, ?, ?, ?)`, id, f.Part, f.Name, f.Content); err != nil {
			return err
		}
	}
	return nil
}

// PackageFiles implements tenant.Packages.
func (k Sending) PackageFiles(ctx context.Context, id string, part int) ([]tenant.PackageFile, error) {
	if err := tenant.ValidatePackageID(id); err != nil {
		return nil, err
	}
	if part < 0 {
		return nil, fault.New(fault.Invalid, "a package's part is its number from 0")
	}
	var out []tenant.PackageFile
	err := k.Host.Read(ctx, "the files of the download package cannot be read", func(tx SendingTx) error {
		out = nil
		if found, err := exists(ctx, tx, `SELECT 1 FROM packages WHERE id = ?`, id); err != nil {
			return err
		} else if !found {
			return tenant.PackageNotFound()
		}
		return tx.Query(ctx, `SELECT name, content FROM package_files WHERE package_id = ? AND part = ? ORDER BY name`, []any{id, part}, func(r Row) error {
			f := tenant.PackageFile{Part: part}
			err := r.Scan(&f.Name, &f.Content)
			out = append(out, f)
			return err
		})
	})
	return out, err
}

// Package implements tenant.Packages.
func (k Sending) Package(ctx context.Context, id string) (tenant.Package, error) {
	if err := tenant.ValidatePackageID(id); err != nil {
		return tenant.Package{}, err
	}
	var out tenant.Package
	err := k.Host.Read(ctx, "the download package cannot be read", func(tx SendingTx) error {
		var err error
		out, err = packageInTx(ctx, tx, `id = ?`, id, "")
		return err
	})
	return out, err
}

// PackageByToken implements tenant.Packages.
func (k Sending) PackageByToken(ctx context.Context, token tenant.SHA256) (tenant.Package, error) {
	if token.IsZero() {
		return tenant.Package{}, tenant.PackageNotFound()
	}
	var out tenant.Package
	err := k.Host.Read(ctx, "the download package cannot be read", func(tx SendingTx) error {
		var err error
		out, err = packageInTx(ctx, tx, `token_sha256 = ?`, token[:], "")
		return err
	})
	return out, err
}

// ListPackages implements tenant.Packages: newest first by creation time,
// then by id, resumed by a keyset condition on both.
func (k Sending) ListPackages(ctx context.Context, f tenant.PackageFilter, page master.Page) ([]tenant.Package, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	if err := tenant.ValidatePackageFilter(f); err != nil {
		return nil, "", err
	}
	// The cursor is bound to the filter, not to the time expiry is judged
	// at, which moves between pages.
	binding := k.Host.Binding("owner="+f.OwnerKey, "state="+string(f.State), "expired="+strconv.FormatBool(f.IncludeExpired))
	where, args := `1 = 1`, []any{}
	if page.Cursor != "" {
		fields, err := DecodeCursor(page.Cursor, ListPackages, binding, 2)
		if err != nil {
			return nil, "", err
		}
		micros, err := DecodeCursorInt(fields[0])
		if err != nil {
			return nil, "", err
		}
		at := k.D.Time(time.UnixMicro(micros).UTC())
		where += ` AND (created < ? OR (created = ? AND id < ?))`
		args = append(args, at, at, fields[1])
	}
	if f.OwnerKey != "" {
		where += ` AND owner_key = ?`
		args = append(args, f.OwnerKey)
	}
	if f.State != "" {
		where += ` AND state = ?`
		args = append(args, string(f.State))
	}
	if !f.IncludeExpired {
		where += ` AND expires > ?`
		args = append(args, k.D.Time(f.Now.UTC()))
	}
	args = append(args, page.Limit+1)
	var out []tenant.Package
	err := k.Host.Read(ctx, "the download packages cannot be listed", func(tx SendingTx) error {
		out = nil
		// #nosec G202 -- the columns and where are constants of this file; values are parameters.
		return tx.Query(ctx, `SELECT `+packageColumns+` FROM packages WHERE `+where+` ORDER BY created DESC, id DESC LIMIT ?`, args, func(r Row) error {
			p, err := scanPackage(r)
			out = append(out, p)
			return err
		})
	})
	if err != nil {
		return nil, "", err
	}
	out, last, more := Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, EncodeCursor(ListPackages, binding, strconv.FormatInt(last.Created.UnixMicro(), 10), last.ID), nil
}

// PackageMembers implements tenant.Packages: a range of the table's primary
// key, kept to one part when asked.
func (k Sending) PackageMembers(ctx context.Context, id string, part int, page master.Page) ([]tenant.PackageMember, string, error) {
	if err := tenant.ValidatePackageID(id); err != nil {
		return nil, "", err
	}
	if part < -1 {
		return nil, "", fault.New(fault.Invalid, "a package's part is its number from 0, or -1 for every part")
	}
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	binding := k.Host.Binding(id, strconv.Itoa(part))
	after := int64(-1)
	if page.Cursor != "" {
		fields, err := DecodeCursor(page.Cursor, ListPackageMembers, binding, 1)
		if err != nil {
			return nil, "", err
		}
		if after, err = DecodeCursorInt(fields[0]); err != nil {
			return nil, "", err
		}
	}
	where, args := `package_id = ? AND ord > ?`, []any{id, after}
	if part >= 0 {
		where += ` AND part = ?`
		args = append(args, part)
	}
	args = append(args, page.Limit+1)
	var out []tenant.PackageMember
	err := k.Host.Read(ctx, "the members of the download package cannot be read", func(tx SendingTx) error {
		out = nil
		if found, err := exists(ctx, tx, `SELECT 1 FROM packages WHERE id = ?`, id); err != nil {
			return err
		} else if !found {
			return tenant.PackageNotFound()
		}
		// #nosec G202 -- where is a constant of this file; values are parameters.
		return tx.Query(ctx, `SELECT `+memberColumns+` FROM package_members WHERE `+where+
			` ORDER BY ord LIMIT ?`, args, func(r Row) error {
			m, err := scanPackageMember(r)
			out = append(out, m)
			return err
		})
	})
	if err != nil {
		return nil, "", err
	}
	out, last, more := Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, EncodeCursor(ListPackageMembers, binding, strconv.Itoa(last.Ord)), nil
}

// PackageLeftOut implements tenant.Packages.
func (k Sending) PackageLeftOut(ctx context.Context, id string) ([]tenant.PackageLeftOut, error) {
	if err := tenant.ValidatePackageID(id); err != nil {
		return nil, err
	}
	var out []tenant.PackageLeftOut
	err := k.Host.Read(ctx, "the references the download package left out cannot be read", func(tx SendingTx) error {
		out = nil
		if found, err := exists(ctx, tx, `SELECT 1 FROM packages WHERE id = ?`, id); err != nil {
			return err
		} else if !found {
			return tenant.PackageNotFound()
		}
		return tx.Query(ctx, `SELECT ref, reason FROM package_left_out WHERE package_id = ? ORDER BY ord`, []any{id}, func(r Row) error {
			var l tenant.PackageLeftOut
			err := r.Scan(&l.Ref, &l.Reason)
			out = append(out, l)
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RevokePackage implements tenant.Packages: the row is read locked and
// revoked in one transaction; a package already revoked is returned as it
// is and no entry is written.
func (k Sending) RevokePackage(ctx context.Context, id string, now time.Time, audit master.AuditEntry) (tenant.Package, error) {
	if err := tenant.ValidatePackageID(id); err != nil {
		return tenant.Package{}, err
	}
	if err := master.ValidateTime("revocation time", now); err != nil {
		return tenant.Package{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Package{}, err
	}
	var out tenant.Package
	err := k.Host.Write(ctx, "the download package cannot be revoked", func(tx SendingTx) error {
		var err error
		if out, err = packageInTx(ctx, tx, `id = ?`, id, k.D.Lock); err != nil {
			return err
		}
		if !out.Revoked.IsZero() {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE packages SET revoked = ? WHERE id = ?`, k.D.Time(now.UTC()), id); err != nil {
			return err
		}
		out.Revoked = now.UTC()
		e, err := tenant.NewDownloadEvent(tenant.EventDownloadRevoked, out, now.UTC())
		if err != nil {
			return err
		}
		if err := tx.WriteEvents(ctx, e); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, nil)
	})
	if err != nil {
		return tenant.Package{}, err
	}
	return out, nil
}

// SetPackageState implements tenant.Packages.
func (k Sending) SetPackageState(ctx context.Context, id string, c tenant.PackageStateChange) (tenant.Package, error) {
	if err := tenant.ValidatePackageID(id); err != nil {
		return tenant.Package{}, err
	}
	if err := c.Validate(); err != nil {
		return tenant.Package{}, err
	}
	var out tenant.Package
	err := k.Host.Write(ctx, "the state of the download package cannot be changed", func(tx SendingTx) error {
		var err error
		if out, err = packageInTx(ctx, tx, `id = ?`, id, k.D.Lock); err != nil {
			return err
		}
		switch {
		case out.State == c.State:
			return nil
		case out.State == tenant.PackageGone:
			return tenant.Precondition("the package is gone; a package that is gone never serves again")
		case c.State == tenant.PackageReady && out.State != tenant.PackagePreparing:
			return tenant.Precondition("the package is " + string(out.State) + ", not preparing")
		}
		at := c.At
		if at.IsZero() {
			at = time.Now()
		}
		at = at.UTC().Truncate(time.Microsecond)
		if c.State == tenant.PackageGone {
			if _, err := tx.Exec(ctx, `UPDATE packages SET state = 'gone', gone_reason = ? WHERE id = ?`, c.Reason, id); err != nil {
				return err
			}
			out.State, out.GoneReason = tenant.PackageGone, c.Reason
			return writeDownloadEvent(ctx, tx, tenant.EventDownloadGone, out, at)
		}
		if out.TransferSyntax != "" {
			var unprepared int64
			err := tx.Query(ctx, `SELECT COUNT(*) FROM package_members WHERE package_id = ? AND prepared = ?`,
				[]any{id, k.D.Bool(false)}, func(r Row) error { return r.Scan(&unprepared) })
			if err != nil {
				return err
			}
			if unprepared > 0 {
				return tenant.Precondition("the package is not ready: " + strconv.FormatInt(unprepared, 10) + " of its members are not prepared")
			}
		}
		bytes := out.Bytes
		if c.Bytes > 0 {
			bytes = c.Bytes
		}
		if err := tenant.ValidatePackageFiles(c.Files, out.Parts); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE packages SET state = 'ready', etag = ?, bytes = ? WHERE id = ?`, c.ETag, bytes, id); err != nil {
			return err
		}
		if len(c.Files) > 0 {
			if _, err := tx.Exec(ctx, `DELETE FROM package_files WHERE package_id = ?`, id); err != nil {
				return err
			}
			if err := insertPackageFiles(ctx, tx, id, c.Files); err != nil {
				return err
			}
		}
		out.State, out.ETag, out.Bytes = tenant.PackageReady, c.ETag, bytes
		return writeDownloadEvent(ctx, tx, tenant.EventDownloadReady, out, at)
	})
	if err != nil {
		return tenant.Package{}, err
	}
	return out, nil
}

// DeletePackagesEndedBefore implements tenant.Packages.
func (k Sending) DeletePackagesEndedBefore(ctx context.Context, before time.Time, limit int) (int, error) {
	if err := master.ValidateTime("time packages ended before", before); err != nil {
		return 0, err
	}
	if limit < 1 || limit > tenant.MaxPackageSweep {
		return 0, fault.New(fault.Invalid, "a sweep of packages removes 1 to "+strconv.Itoa(tenant.MaxPackageSweep))
	}
	var n int
	err := k.Host.Write(ctx, "the ended download packages cannot be removed", func(tx SendingTx) error {
		var ids []any
		t := k.D.Time(before.UTC())
		// A package whose prepared bytes are still on a storage stays: its row is
		// what names them, and removing them is the clean-up's.
		err := tx.Query(ctx, `SELECT id FROM packages WHERE (expires < ? OR (revoked IS NOT NULL AND revoked < ?))
			AND (prepared_storage = '' OR prepared_removed = ?) ORDER BY id LIMIT ?`,
			[]any{t, t, k.D.Bool(true), limit}, func(r Row) error {
				var id string
				err := r.Scan(&id)
				ids = append(ids, id)
				return err
			})
		if err != nil {
			return err
		}
		n = len(ids)
		if n == 0 {
			return nil
		}
		// #nosec G202 -- the statements are constants and mark only placeholders; values are parameters.
		for _, table := range []string{"package_members", "package_left_out", "package_files"} {
			if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE package_id IN (`+marks(n)+`)`, ids...); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `DELETE FROM packages WHERE id IN (`+marks(n)+`)`, ids...) // #nosec G202 -- as above.
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}
