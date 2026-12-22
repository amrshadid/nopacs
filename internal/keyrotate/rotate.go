// SPDX-License-Identifier: Apache-2.0

package keyrotate

import (
	"context"
	"crypto/subtle"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/interrupt"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/sealedplace"
	"github.com/amrshadid/nopacs/internal/secret"
)

// Method is the audit method of a rotation's entries, and auditUser who they
// name: the command runs on the server's own machine, with no key.
const (
	Method    = "nopacs-server key rotate"
	auditUser = "key-rotate"
)

// namedValues is how many values that do not open a refusal names.
const namedValues = 10

// Result is what a rotation did.
type Result struct {
	// Added reports that the key file got a new version; false when the
	// rotation finished an earlier one.
	Added bool
	// Version is the key version that seals now.
	Version uint32
	// Resealed is how many values this run sealed again.
	Resealed int64
	// After is what every value is sealed under after it. A tenant left is
	// named in it with the reason. After a refusal, which changed nothing,
	// it is what was found, with each value that does not open.
	After Report
}

// Rotate adds a version to the key file and seals every value again under
// it; or, when values are left under an older version than the file's
// newest, seals those and adds no version. Nothing is changed unless every
// value of every database that answers opens. A tenant whose database does
// not answer is left as it is and named in the result, whose values open as
// before.
//
// An error after the key file was replaced leaves an installation that
// starts; rotating again goes on, and adds no version while a value is left
// under an older one.
func Rotate(ctx context.Context, cfg Config) (Result, error) {
	keys, err := secret.LoadKeyFile(cfg.KeyFile)
	if err != nil {
		return Result{}, err
	}
	before, err := survey(ctx, cfg, keys)
	if err != nil {
		return Result{}, err
	}
	if err := refuse(before); err != nil {
		return Result{After: before}, err
	}
	res := Result{Added: before.Older() == 0, Version: before.SealVersion()}
	if res.Added {
		from := res.Version
		res.Version++
		// Written before the file is, so a version of the key file never
		// exists that the log does not name.
		if err := cfg.Master.AppendAudit(ctx, entry("a new version is being added to the key file").
			WithDetails("from_version", version(from), "to_version", version(res.Version))); err != nil {
			return Result{}, err
		}
		next, err := secret.AddKeyVersion(cfg.KeyFile)
		if err != nil {
			failed := entry("the key file could not be given its new version")
			failed.Outcome = master.OutcomeFailed
			_ = cfg.Master.AppendAudit(ctx, failed.WithDetails("to_version", version(res.Version))) // The error below is what matters.
			return Result{}, err
		}
		keys = next
	} else if err := cfg.syncKeyFile(); err != nil {
		return Result{}, err
	}
	interrupt.At("keyfile", "rotate", "added")
	left := map[string]string{}
	if err := resealAll(ctx, cfg, keys, &res, left); err != nil {
		return res, unfinished(err)
	}
	if res.After, err = survey(ctx, cfg, keys); err != nil {
		return res, unfinished(err)
	}
	for i, db := range res.After.Databases {
		if why := left[db.Tenant]; why != "" && db.Left == "" {
			res.After.Databases[i].Left = why
		}
	}
	names := res.After.Left()
	done := entry("the values sealed with the installation key were sealed again")
	done = done.WithDetails("to_version", version(res.Version), master.DetailResealed, strconv.FormatInt(res.Resealed, 10),
		"values_older", strconv.FormatInt(res.After.Older(), 10), "tenants_left", strconv.Itoa(len(names)))
	if len(names) > 0 {
		done.Outcome = master.OutcomeFailed
		done.Reason = "some tenants were left under an older version of the key"
	}
	if err := cfg.Master.AppendAudit(ctx, done); err != nil {
		return res, unfinished(err)
	}
	return res, nil
}

// syncKeyFile flushes the key file's directory, before a rotation that adds
// no version seals anything: the one that added it may have been stopped
// between the rename and its own sync, and a power loss would take back a
// version values are sealed under.
func (cfg Config) syncKeyFile() error {
	if cfg.seams.syncKeyFile != nil {
		return cfg.seams.syncKeyFile(cfg.KeyFile)
	}
	return secret.SyncKeyFile(cfg.KeyFile)
}

// refuse returns why a rotation must not start, with nothing changed.
func refuse(r Report) error {
	if n := len(r.Unopened); n > 0 {
		named := r.Unopened[:min(n, namedValues)]
		more := ""
		if n > len(named) {
			more = fmt.Sprintf(" and %d more", n-len(named))
		}
		return fault.New(fault.Precondition, "the key file does not open "+strconv.Itoa(n)+" sealed value(s): "+strings.Join(named, "; ")+more+
			". Nothing was changed")
	}
	// With one version in the file, a tenant that does not answer is known
	// to be under it. With more, its values may be the ones an earlier
	// rotation left: a version added now would count as finished what is
	// not.
	if left := r.Left(); len(left) > 0 && len(r.Versions) > 1 && r.Older() == 0 {
		return fault.New(fault.Precondition, "the database of tenant "+strings.Join(left, ", ")+" cannot be read, so it cannot be told whether the last rotation reached it. "+
			"Nothing was changed. Bring it back, or remove the tenant, then rotate")
	}
	return nil
}

// resealAll seals the master's values again, then the key check, then each
// tenant's, in a transaction of their own. A tenant that fails is put in
// left with the reason, and the next one is taken.
func resealAll(ctx context.Context, cfg Config, keys *secret.Keys, res *Result, left map[string]string) error {
	sealed, err := sealedStore(ctx, cfg.Master)
	if err != nil {
		return err
	}
	again := entry("sealed again under another version of the installation key").WithDetails("to_version", version(res.Version))
	n, err := sealed.ResealValues(ctx, func(v master.SealedValue) ([]byte, error) { return cfg.reseal(keys, "", v) }, again)
	if err != nil {
		return err
	}
	res.Resealed += n
	interrupt.At("keyfile", "rotate", "master")
	if n, err = resealKeyCheck(ctx, cfg, keys); err != nil {
		return err
	}
	res.Resealed += n
	return eachTenant(ctx, cfg.Master, func(row master.Tenant) error {
		audit := again
		audit.ID, audit.TenantName = randid.ID(), row.Name
		err := withTenant(ctx, cfg, keys, row, func(st master.SealedStore) error {
			n, err := st.ResealValues(ctx, func(v master.SealedValue) ([]byte, error) {
				b, err := cfg.reseal(keys, row.ID, v)
				if b != nil {
					interrupt.At("keyfile", "rotate", "resealing")
				}
				return b, err
			}, audit)
			res.Resealed += n
			return err
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			left[row.Name] = fault.Message(err)
			return nil
		}
		interrupt.At("keyfile", "rotate", "tenant")
		return nil
	})
}

// resealKeyCheck seals the installation's key check again, and returns how
// many values it replaced: one, or none when it is under the version that
// seals.
func resealKeyCheck(ctx context.Context, cfg Config, keys *secret.Keys) (int64, error) {
	current, err := keyCheckVersion(ctx, cfg, keys)
	if err != nil || current == keys.SealVersion() {
		return 0, err
	}
	check, err := installation.SealKeyCheck(keys, cfg.InstallationID)
	if err != nil {
		return 0, err
	}
	if err := installation.CheckKeyFile(keys, cfg.InstallationID, check); err != nil {
		return 0, err
	}
	e := entry("the key check sealed again under another version of the installation key").WithDetails("to_version", version(keys.SealVersion()))
	e.Object = installation.KeyCheckSetting
	if err := cfg.Master.SetSetting(ctx, installation.KeyCheckSetting, check, e, master.LocalOperator()); err != nil {
		return 0, err
	}
	return 1, nil
}

// reseal returns v's value sealed under the version that seals now, nil when
// it is already, after opening what it made and comparing it: what replaces
// a value in a database is never trusted unread.
func (cfg Config) reseal(keys *secret.Keys, tenantID string, v master.SealedValue) ([]byte, error) {
	if current, ok := secret.SealedVersion(v.Sealed); ok && current == keys.SealVersion() {
		return nil, nil
	}
	plain, err := open(keys, tenantID, v)
	if err != nil {
		return nil, fault.Wrap(fault.Precondition, err, "the key file does not open its "+sealedplace.Name(v.Kind, v.Row))
	}
	defer clear(plain)
	sealedUnder, err := sealedplace.Context(tenantID, v.Kind, v.Row)
	if err != nil {
		return nil, err
	}
	again, err := keys.Seal(sealedUnder, plain)
	if err != nil {
		return nil, err
	}
	if cfg.seams.sealed != nil {
		again = cfg.seams.sealed(keys, sealedUnder, plain, again)
	}
	back, err := keys.Open(sealedUnder, again)
	if err != nil || subtle.ConstantTimeCompare(back, plain) != 1 {
		return nil, fault.New(fault.Internal, "its "+sealedplace.Name(v.Kind, v.Row)+" sealed again does not open as it was")
	}
	clear(back)
	return again, nil
}

// unfinished says, of an error after the key file was replaced, what state
// the installation is in.
func unfinished(err error) error {
	return fault.Wrap(fault.KindOf(err), err, "the rotation did not finish: "+fault.Message(err)+
		". The installation still starts with its key file as it is now; run nopacs-server key rotate again to finish")
}

// entry returns an audit entry of a rotation, done, with its reason.
func entry(reason string) master.AuditEntry {
	return master.AuditEntry{ID: randid.ID(), Time: time.Now().UTC().Truncate(time.Microsecond), LocalUser: auditUser, Method: Method,
		Object: "key-file", Outcome: master.OutcomeDone, Reason: reason}
}

// version writes a key version for an audit detail.
func version(v uint32) string { return strconv.FormatUint(uint64(v), 10) }

// versionsOf returns the versions of counts, lowest first.
func versionsOf(counts map[uint32]int64) []uint32 {
	out := make([]uint32, 0, len(counts))
	for v := range counts {
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

// Text says in a line which versions seal how many values of the database:
// "version 1: 4, version 2: 1".
func (d Database) Text() string {
	if d.Left != "" {
		return "not read: " + d.Left
	}
	parts := make([]string, 0, len(d.Values))
	for _, v := range versionsOf(d.Values) {
		parts = append(parts, fmt.Sprintf("version %d: %d", v, d.Values[v]))
	}
	if len(parts) == 0 {
		return "no sealed values"
	}
	return strings.Join(parts, ", ")
}
