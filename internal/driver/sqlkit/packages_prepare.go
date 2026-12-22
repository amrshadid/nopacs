// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The preparation of a download package served in another transfer syntax:
// each member is converted once and its bytes written to the storage the
// package names, then the package is made ready; and when the package ends,
// those bytes are removed. What a pass has done is in these rows, never in
// memory, so a restart goes on where it stopped.

// writeDownloadEvent writes the event of type t about pk, at the time given,
// in the transaction of the change it reports.
func writeDownloadEvent(ctx context.Context, tx SendingTx, t tenant.EventType, pk tenant.Package, at time.Time) error {
	e, err := tenant.NewDownloadEvent(t, pk, at)
	if err != nil {
		return err
	}
	return tx.WriteEvents(ctx, e)
}

// checkWorkLimit returns an Invalid error unless limit is 1 to MaxPackageWork.
func checkWorkLimit(limit int) error {
	if limit < 1 || limit > tenant.MaxPackageWork {
		return fault.New(fault.Invalid, "a read of the work on download packages returns 1 to "+strconv.Itoa(tenant.MaxPackageWork))
	}
	return nil
}

// PackagesPreparing implements tenant.Packages: the packages still being
// written that are neither revoked nor expired, oldest first.
func (k Sending) PackagesPreparing(ctx context.Context, now time.Time, limit int) ([]string, error) {
	if err := master.ValidateTime("time packages are prepared at", now); err != nil {
		return nil, err
	}
	if err := checkWorkLimit(limit); err != nil {
		return nil, err
	}
	var out []string
	err := k.Host.Read(ctx, "the download packages being prepared cannot be listed", func(tx SendingTx) error {
		out = nil
		return tx.Query(ctx, `SELECT id FROM packages WHERE state = 'preparing' AND revoked IS NULL AND expires > ? ORDER BY created, id LIMIT ?`,
			[]any{k.D.Time(now.UTC()), limit}, func(r Row) error {
				var id string
				err := r.Scan(&id)
				out = append(out, id)
				return err
			})
	})
	return out, err
}

// PackageMembersToPrepare implements tenant.Packages.
func (k Sending) PackageMembersToPrepare(ctx context.Context, id string, limit int) ([]tenant.PackageMember, error) {
	if err := tenant.ValidatePackageID(id); err != nil {
		return nil, err
	}
	if err := checkWorkLimit(limit); err != nil {
		return nil, err
	}
	var out []tenant.PackageMember
	err := k.Host.Read(ctx, "the members of the download package to prepare cannot be read", func(tx SendingTx) error {
		out = nil
		p, err := packageInTx(ctx, tx, `id = ?`, id, "")
		if err != nil || p.State != tenant.PackagePreparing {
			return err
		}
		return tx.Query(ctx, `SELECT `+memberColumns+` FROM package_members WHERE package_id = ? AND prepared = ? ORDER BY ord LIMIT ?`,
			[]any{id, k.D.Bool(false), limit}, func(r Row) error {
				m, err := scanPackageMember(r)
				out = append(out, m)
				return err
			})
	})
	return out, err
}

// RecordPreparedMember implements tenant.Packages: the package's row is
// read locked, so the move to ready and a member's record never interleave.
func (k Sending) RecordPreparedMember(ctx context.Context, id string, ord int, m tenant.PreparedMember) error {
	if err := tenant.ValidatePackageID(id); err != nil {
		return err
	}
	if ord < 0 || m.Size < 0 || m.SHA256.IsZero() {
		return fault.New(fault.Invalid, "a prepared member has its number, its size and its SHA-256")
	}
	return k.Host.Write(ctx, "the prepared member of the download package cannot be recorded", func(tx SendingTx) error {
		p, err := packageInTx(ctx, tx, `id = ?`, id, k.D.Lock)
		if err != nil {
			return err
		}
		var done bool
		found, err := tx.QueryRow(ctx, `SELECT prepared FROM package_members WHERE package_id = ? AND ord = ?`, []any{id, ord}, &done)
		if err != nil {
			return err
		}
		switch {
		case !found:
			return fault.New(fault.NotFound, "the download package has no such member")
		case done:
			return nil
		case p.State != tenant.PackagePreparing:
			return tenant.Precondition("the package is " + string(p.State) + ", not preparing")
		case m.Storage != "" && m.Storage != p.PreparedStorage:
			return tenant.Precondition("the package's prepared bytes are now on the storage named " + p.PreparedStorage + ", not " + m.Storage + " (a storage switch): the member is prepared again")
		}
		_, err = tx.Exec(ctx, `UPDATE package_members SET size = ?, sha256 = ?, crc32 = ?, prepared = ? WHERE package_id = ? AND ord = ?`,
			m.Size, m.SHA256[:], CRC32Value(tenant.KnownCRC32(m.CRC32)), k.D.Bool(true), id, ord)
		return err
	})
}

// PreparedBytes implements tenant.Packages.
func (k Sending) PreparedBytes(ctx context.Context) (int64, error) {
	var n int64
	err := k.Host.Read(ctx, "the prepared bytes of the download packages cannot be counted", func(tx SendingTx) error {
		_, err := tx.QueryRow(ctx, `SELECT COALESCE(SUM(m.size), 0) FROM package_members m JOIN packages p ON p.id = m.package_id
			WHERE p.prepared_storage <> '' AND p.prepared_removed = ? AND m.prepared = ?`, []any{k.D.Bool(false), k.D.Bool(true)}, &n)
		return err
	})
	return n, err
}

// renumberShift lifts the later members of a package above every number a
// member holds (a package has at most tenant.MaxPackageMembers), on the way
// to being numbered again.
const renumberShift = 2 * tenant.MaxPackageMembers

// LeavePreparedMemberOut implements tenant.Packages. The later members are
// numbered again in two statements, through numbers no member holds, since a
// primary key is checked row by row: a single "ord = ord - 1" would meet the
// member it is about to move onto.
func (k Sending) LeavePreparedMemberOut(ctx context.Context, id string, ord int, left tenant.PackageLeftOut) (tenant.Package, error) {
	if err := tenant.ValidatePackageID(id); err != nil {
		return tenant.Package{}, err
	}
	if ord < 0 {
		return tenant.Package{}, fault.New(fault.Invalid, "a member's number is not negative")
	}
	if err := tenant.ValidatePackageLeftOut([]tenant.PackageLeftOut{left}); err != nil {
		return tenant.Package{}, err
	}
	var out tenant.Package
	err := k.Host.Write(ctx, "the download package's member cannot be left out", func(tx SendingTx) error {
		var err error
		if out, err = packageInTx(ctx, tx, `id = ?`, id, k.D.Lock); err != nil {
			return err
		}
		if out.State != tenant.PackagePreparing {
			return tenant.Precondition("the package is " + string(out.State) + ", not preparing: no member leaves it")
		}
		var size int64
		found, err := tx.QueryRow(ctx, `SELECT size FROM package_members WHERE package_id = ? AND ord = ?`, []any{id, ord}, &size)
		if err != nil {
			return err
		}
		if !found {
			return fault.New(fault.NotFound, "the download package has no such member")
		}
		if out.Files <= 1 {
			return tenant.Precondition("the package's last member cannot be left out: the package ends instead")
		}
		var lefts int64
		if _, err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM package_left_out WHERE package_id = ?`, []any{id}, &lefts); err != nil {
			return err
		}
		if lefts >= tenant.MaxPackageLeftOut {
			return tenant.Precondition("the package names the most references it may as left out")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM package_members WHERE package_id = ? AND ord = ?`, id, ord); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE package_members SET ord = ord + ? WHERE package_id = ? AND ord > ?`, renumberShift, id, ord); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE package_members SET ord = ord - ? WHERE package_id = ? AND ord >= ?`, renumberShift+1, id, renumberShift); err != nil {
			return err
		}
		out.Files--
		out.Bytes -= size
		out.Parts = int((out.Files-1)/tenant.MaxPartMembers) + 1
		// Without a part size a part is full before the next begins.
		if _, err := tx.Exec(ctx, `UPDATE package_members SET part = ord / ? WHERE package_id = ?`, tenant.MaxPartMembers, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE packages SET files = ?, bytes = ?, parts = ? WHERE id = ?`, out.Files, out.Bytes, out.Parts, id); err != nil {
			return err
		}
		return insertPackageLeftOutFrom(ctx, tx, id, int(lefts), left)
	})
	if err != nil {
		return tenant.Package{}, err
	}
	return out, nil
}

// insertPackageLeftOutFrom writes one left-out row numbered after the n there
// are.
func insertPackageLeftOutFrom(ctx context.Context, tx SendingTx, id string, n int, row tenant.PackageLeftOut) error {
	_, err := tx.Exec(ctx, `INSERT INTO package_left_out (package_id, ord, ref, reason) VALUES (?, ?, ?, ?)`, id, n, row.Ref, row.Reason)
	return err
}

// EndExpiredPackages implements tenant.Packages: the packages that expired
// and were not told are marked told and their events written in one
// transaction, so a package is told once however often the loop runs.
func (k Sending) EndExpiredPackages(ctx context.Context, now time.Time, limit int) (int, error) {
	if err := master.ValidateTime("time packages expire at", now); err != nil {
		return 0, err
	}
	if err := checkWorkLimit(limit); err != nil {
		return 0, err
	}
	// The look comes first, in a read: the loop that calls this asks every
	// few seconds, and a write that finds nothing would take the tenant's
	// write lock each time.
	due, err := k.packagesExpiryUntold(ctx, now)
	if err != nil || !due {
		return 0, err
	}
	var n int
	err = k.Host.Write(ctx, "the expired download packages cannot be told", func(tx SendingTx) error {
		n = 0
		var due []tenant.Package
		err := tx.Query(ctx, `SELECT `+packageColumns+` FROM packages WHERE expires <= ? AND revoked IS NULL AND state <> 'gone' AND expiry_noted = ?
			ORDER BY expires, id LIMIT ?`, []any{k.D.Time(now.UTC()), k.D.Bool(false), limit}, func(r Row) error {
			p, err := scanPackage(r)
			due = append(due, p)
			return err
		})
		if err != nil || len(due) == 0 {
			return err
		}
		ids := make([]any, len(due))
		events := make([]tenant.EventRecord, len(due))
		for i, p := range due {
			ids[i] = p.ID
			if events[i], err = tenant.NewDownloadEvent(tenant.EventDownloadExpired, p, now.UTC()); err != nil {
				return err
			}
		}
		// #nosec G202 -- the statement is a constant and marks only placeholders; values are parameters.
		if _, err := tx.Exec(ctx, `UPDATE packages SET expiry_noted = ? WHERE id IN (`+marks(len(ids))+`)`, append([]any{k.D.Bool(true)}, ids...)...); err != nil {
			return err
		}
		n = len(due)
		return tx.WriteEvents(ctx, events...)
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// PackagesWithPreparedBytes implements tenant.Packages.
func (k Sending) PackagesWithPreparedBytes(ctx context.Context, now time.Time, limit int) ([]tenant.PreparedCopy, error) {
	if err := master.ValidateTime("time packages ended by", now); err != nil {
		return nil, err
	}
	if err := checkWorkLimit(limit); err != nil {
		return nil, err
	}
	var out []tenant.PreparedCopy
	err := k.Host.Read(ctx, "the download packages with prepared bytes cannot be listed", func(tx SendingTx) error {
		out = nil
		return tx.Query(ctx, `SELECT id, prepared_storage, files, revoked, state FROM packages WHERE prepared_storage <> '' AND prepared_removed = ?
			AND (revoked IS NOT NULL OR state = 'gone' OR expires <= ?) ORDER BY created, id LIMIT ?`,
			[]any{k.D.Bool(false), k.D.Time(now.UTC()), limit}, func(r Row) error {
				var c tenant.PreparedCopy
				var revoked DBTime
				var state string
				if err := r.Scan(&c.ID, &c.Storage, &c.Files, &revoked, &state); err != nil {
					return err
				}
				switch {
				case !revoked.T.IsZero():
					c.Why = tenant.PreparedEndRevoked
				case state == string(tenant.PackageGone):
					c.Why = tenant.PreparedEndGone
				default:
					c.Why = tenant.PreparedEndExpired
				}
				out = append(out, c)
				return nil
			})
	})
	return out, err
}

// RecordPreparedRemoved implements tenant.Packages: a package whose bytes
// are already recorded removed changes nothing and writes no second entry.
func (k Sending) RecordPreparedRemoved(ctx context.Context, id, storage string, audit master.AuditEntry) error {
	if err := tenant.ValidatePackageID(id); err != nil {
		return err
	}
	if err := audit.Validate(); err != nil {
		return err
	}
	return k.Host.Write(ctx, "the removal of the download package's prepared bytes cannot be recorded", func(tx SendingTx) error {
		p, err := packageInTx(ctx, tx, `id = ?`, id, k.D.Lock)
		if err != nil {
			return err
		}
		if p.PreparedStorage == "" {
			return tenant.Precondition("the package has no prepared bytes")
		}
		if storage != p.PreparedStorage {
			return tenant.Precondition("the package's prepared bytes are now on the storage named " + p.PreparedStorage + ", not " + storage + " (a storage switch): they are removed from there")
		}
		var removed bool
		if _, err := tx.QueryRow(ctx, `SELECT prepared_removed FROM packages WHERE id = ?`, []any{id}, &removed); err != nil {
			return err
		}
		if removed {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE packages SET prepared_removed = ? WHERE id = ?`, k.D.Bool(true), id); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, nil)
	})
}

// packagesExpiryUntold reports whether a package expired at or before now
// without its expiry told.
func (k Sending) packagesExpiryUntold(ctx context.Context, now time.Time) (bool, error) {
	var found bool
	err := k.Host.Read(ctx, "the expired download packages cannot be looked for", func(tx SendingTx) error {
		var id string
		var err error
		found, err = tx.QueryRow(ctx, `SELECT id FROM packages WHERE expires <= ? AND revoked IS NULL AND state <> 'gone' AND expiry_noted = ? LIMIT 1`,
			[]any{k.D.Time(now.UTC()), k.D.Bool(false)}, &id)
		return err
	})
	return found, err
}
