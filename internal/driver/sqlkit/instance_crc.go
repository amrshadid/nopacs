// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"database/sql"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// CRC32Value returns a CRC-32 as the instances table's crc32 column keeps
// it: NULL when unknown, else the unsigned sum as an int64 (SQLite's
// INTEGER and Postgres' bigint both hold 0 to 4294967295 whole, so no
// sign folding is done or undone).
func CRC32Value(c tenant.CRC32) any {
	if !c.Known {
		return nil
	}
	return int64(c.Sum)
}

// crc32FromColumn is CRC32Value's inverse.
func crc32FromColumn(v sql.NullInt64) tenant.CRC32 {
	if !v.Valid {
		return tenant.CRC32{}
	}
	return tenant.KnownCRC32(uint32(v.Int64)) // #nosec G115 -- the column's CHECK keeps it within 0 to 4294967295.
}

// InstanceChecksums implements tenant.InstanceCRCs.
func (k Sending) InstanceChecksums(ctx context.Context, uids []string) (map[string]tenant.InstanceChecksums, error) {
	if err := tenant.ValidateCRCLookup(uids); err != nil {
		return nil, err
	}
	out := make(map[string]tenant.InstanceChecksums, len(uids))
	if len(uids) == 0 {
		return out, nil
	}
	args := make([]any, len(uids))
	for i, u := range uids {
		args[i] = u
	}
	err := k.Host.Read(ctx, "the checksums of instances cannot be read", func(tx SendingTx) error {
		clear(out)
		// #nosec G202 -- the statement is a constant and marks only placeholders; values are parameters.
		return tx.Query(ctx, `SELECT sop_instance_uid, coalesce(archived_sha256, sha256), crc32 FROM instances
			WHERE sop_instance_uid IN (`+marks(len(uids))+`)`, args, func(r Row) error {
			var uid string
			var sum []byte
			var crc sql.NullInt64
			if err := r.Scan(&uid, &sum, &crc); err != nil {
				return err
			}
			out[uid] = tenant.InstanceChecksums{ArchivedSHA256: ToSHA256(sum), CRC32: crc32FromColumn(crc)}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// FillInstanceCRC32 implements tenant.InstanceCRCs. One statement sets the
// value only where none is known and the archived checksum is the one the
// caller read, so a fill racing a correction that replaced the bytes
// changes nothing; when it changed nothing a read in the same transaction
// tells the three reasons apart.
func (k Sending) FillInstanceCRC32(ctx context.Context, uid string, archived tenant.SHA256, sum uint32) (bool, error) {
	if err := tenant.ValidateFillCRC32(uid, archived); err != nil {
		return false, err
	}
	var filled bool
	err := k.Host.Write(ctx, "the CRC-32 of an instance cannot be recorded", func(tx SendingTx) error {
		filled = false
		n, err := tx.Exec(ctx, `UPDATE instances SET crc32 = ? WHERE sop_instance_uid = ? AND crc32 IS NULL
			AND coalesce(archived_sha256, sha256) = ?`, int64(sum), uid, archived[:])
		if err != nil {
			return err
		}
		if n > 0 {
			filled = true
			return nil
		}
		var current []byte
		var known sql.NullInt64
		found, err := tx.QueryRow(ctx, `SELECT coalesce(archived_sha256, sha256), crc32 FROM instances WHERE sop_instance_uid = ?`,
			[]any{uid}, &current, &known)
		if err != nil {
			return err
		}
		switch {
		case !found:
			return fault.New(fault.NotFound, "the catalog holds no instance with this SOP Instance UID")
		case ToSHA256(current) != archived:
			return tenant.Precondition("the instance's bytes were replaced since its checksum was read; its CRC-32 is not recorded")
		}
		return nil // already known: never overwritten
	})
	if err != nil {
		return false, err
	}
	return filled, nil
}

// InstanceSeriesPaths implements tenant.InstanceSeriesPaths: the series row
// keeps its patient's and study's labels beside its own, so one join of the
// instance's primary key and the series' answers all three.
func (k Sending) InstanceSeriesPaths(ctx context.Context, uids []string) (map[string]label.Path, error) {
	if err := tenant.ValidateCRCLookup(uids); err != nil {
		return nil, err
	}
	out := make(map[string]label.Path, len(uids))
	if len(uids) == 0 {
		return out, nil
	}
	args := make([]any, len(uids))
	for i, u := range uids {
		args[i] = u
	}
	err := k.Host.Read(ctx, "the series of instances cannot be read", func(tx SendingTx) error {
		clear(out)
		// #nosec G202 -- the statement is a constant and marks only placeholders; values are parameters.
		return tx.Query(ctx, `SELECT i.sop_instance_uid, s.patient_label, s.study_label, s.label FROM instances AS i
			JOIN series AS s ON s.id = i.series_id WHERE i.sop_instance_uid IN (`+marks(len(uids))+`)`, args, func(r Row) error {
			var uid string
			var p label.Path
			if err := r.Scan(&uid, &p.Patient, &p.Study, &p.Series); err != nil {
				return err
			}
			out[uid] = p
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
