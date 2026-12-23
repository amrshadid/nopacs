// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/packaging"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// packageInterval is how often a tenant's download packages are looked at
// while there is one to prepare or whose converted bytes are to be removed:
// a package made rings the tenant's bell and is taken up at once.
const packageInterval = 2 * time.Second

// removePreparedMethod is the audit method of the removal of the converted
// bytes of a package that ended.
const removePreparedMethod = "download.remove_prepared"

// tenantPackages runs one tenant's download packages that need the server:
// each pass tells the packages and the study links that expired (their
// event), removes the converted bytes of the packages that ended, and
// prepares the packages that asked for another transfer syntax. A package's
// state is the database's, so a restart goes on where the last pass stopped.
type tenantPackages struct {
	w    *tenantWork
	name string
	// st is the tenant's database as the background work writes it, each
	// write fenced.
	st  tenantDB
	log *slog.Logger
	// open opens a storage to write, fenced by the tenant's state.
	open func(ctx context.Context, storage string) (blob.Store, error)
	// wake rings when a package is made (tenantWork.WakeJobs).
	wake *bell
}

// run works the packages every packageInterval while there is work, less
// often while there is none (idleLoop), until ctx ends.
func (t *tenantPackages) run(ctx context.Context) {
	idleLoop{first: packageInterval, max: maxJobPoll, wake: t.wake}.run(ctx, t.once, func(err error) {
		t.log.Warn("packages: a pass could not finish; it goes on at the next", "kind", fault.KindOf(err).String(), "reason", fault.Message(err))
	})
}

// once is one pass; it reports whether there was work. Until the server has
// handed the work what the reads use, it reports some, so the loop looks
// again soon.
func (t *tenantPackages) once(ctx context.Context) (bool, error) {
	deps := t.w.transfers.Load()
	if deps == nil {
		return true, nil
	}
	now := t.w.now()
	told, err := t.st.EndExpiredPackages(ctx, now, tenant.MaxPackageWork)
	if err != nil {
		return false, err
	}
	links, err := t.st.EndExpiredStudyLinks(ctx, now, tenant.MaxStudyLinkSweep)
	if err != nil {
		return true, err
	}
	told += links
	removed, err := t.removePrepared(ctx, now)
	if err != nil {
		return true, err
	}
	ids, err := t.st.PackagesPreparing(ctx, now, tenant.MaxPackageWork)
	if err != nil {
		return true, err
	}
	if len(ids) > 0 {
		if err := t.prepare(ctx, deps, ids); err != nil {
			return true, err
		}
	}
	return told+removed+len(ids) > 0, nil
}

// prepare takes each package a step as far as it goes. A package that fails
// does not hold the others: its error is logged and the pass reports the
// first.
func (t *tenantPackages) prepare(ctx context.Context, deps *transferDeps, ids []string) error {
	opener := place.Opener{Values: deps.values, Keys: deps.d.Keys, StaleUploadAge: -1}
	tenantID := func(ctx context.Context, name string) (string, error) { return t.w.tenantID(ctx, name) }
	stores := checkedread.NewStores(opener, tenantID, t.st, t.name).WithCounts(deps.counts)
	defer stores.Close()
	values := deps.values.OnTenant(t.st)
	p, err := packaging.NewPreparer(packaging.PrepareConfig{
		DB: t.st, Source: stores, Catalog: t.st, Headers: packaging.StoresHeaders(stores), HeaderLimit: deps.values.HeaderLimit, Decode: deps.reads, Open: t.open,
		Quota: values.QuotaBounds, Use: t.quotaUse, MaxBytes: values.DownloadPackageBytes, MaxPrepared: values.DownloadPreparedBytes, Reserve: deps.values.Reserve, Now: t.w.now, Log: t.log,
	})
	if err != nil {
		return err
	}
	var first error
	for _, pid := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := p.Prepare(ctx, pid); err != nil {
			t.log.Warn("packages: a package could not be prepared; it goes on at the next pass", "package", pid,
				"kind", fault.KindOf(err).String(), "reason", fault.Message(err))
			if first == nil {
				first = err
			}
		}
	}
	return first
}

// removePrepared removes the converted bytes of the packages that ended
// (revoked, gone or expired), and records the removal and why with an audit
// entry; the package's row stays until then (the sweep of ended packages).
// It returns how many packages it cleaned.
func (t *tenantPackages) removePrepared(ctx context.Context, now time.Time) (int, error) {
	copies, err := t.st.PackagesWithPreparedBytes(ctx, now, tenant.MaxPackageWork)
	if err != nil {
		return 0, err
	}
	cleaned := 0
	for _, c := range copies {
		if ctx.Err() != nil {
			return cleaned, ctx.Err()
		}
		if err := t.removeOne(ctx, c, now); err != nil {
			t.log.Warn("packages: converted bytes could not be removed; they go at the next pass", "package", c.ID,
				"kind", fault.KindOf(err).String(), "reason", fault.Message(err))
			continue
		}
		cleaned++
	}
	return cleaned, nil
}

// removeOne removes one package's converted bytes and records it.
func (t *tenantPackages) removeOne(ctx context.Context, c tenant.PreparedCopy, now time.Time) error {
	store, err := t.open(ctx, c.Storage)
	if err != nil {
		return err
	}
	defer store.Close()
	n, err := packaging.RemovePrepared(ctx, store, c.ID)
	if err != nil {
		return err
	}
	audit := serverAudit(t.name, removePreparedMethod, c.ID, now)
	audit.Details = map[string]string{"why": c.Why, "storage": c.Storage, "files": strconv.Itoa(n)}
	return t.st.RecordPreparedRemoved(ctx, c.ID, c.Storage, audit)
}

// RecordPreparedMember asks the fence, then records.
func (d fencedDB) RecordPreparedMember(ctx context.Context, id string, ord int, m tenant.PreparedMember) error {
	if err := d.fence(); err != nil {
		return err
	}
	return d.tenantDB.RecordPreparedMember(ctx, id, ord, m)
}

// LeavePreparedMemberOut asks the fence, then leaves the member out.
func (d fencedDB) LeavePreparedMemberOut(ctx context.Context, id string, ord int, left tenant.PackageLeftOut) (tenant.Package, error) {
	if err := d.fence(); err != nil {
		return tenant.Package{}, err
	}
	return d.tenantDB.LeavePreparedMemberOut(ctx, id, ord, left)
}

// SetPackageState asks the fence, then moves the package.
func (d fencedDB) SetPackageState(ctx context.Context, id string, c tenant.PackageStateChange) (tenant.Package, error) {
	if err := d.fence(); err != nil {
		return tenant.Package{}, err
	}
	return d.tenantDB.SetPackageState(ctx, id, c)
}

// EndExpiredPackages asks the fence, then tells the packages that expired.
func (d fencedDB) EndExpiredPackages(ctx context.Context, now time.Time, limit int) (int, error) {
	if err := d.fence(); err != nil {
		return 0, err
	}
	return d.tenantDB.EndExpiredPackages(ctx, now, limit)
}

// EndExpiredStudyLinks asks the fence, then tells the study links that
// expired.
func (d fencedDB) EndExpiredStudyLinks(ctx context.Context, now time.Time, limit int) (int, error) {
	if err := d.fence(); err != nil {
		return 0, err
	}
	return d.tenantDB.EndExpiredStudyLinks(ctx, now, limit)
}

// RecordPreparedRemoved asks the fence, then records the removal.
func (d fencedDB) RecordPreparedRemoved(ctx context.Context, id, storage string, audit master.AuditEntry) error {
	if err := d.fence(); err != nil {
		return err
	}
	return d.tenantDB.RecordPreparedRemoved(ctx, id, storage, audit)
}

// quotaUse reads what the tenant holds against its quota, from its database's
// own running totals.
func (t *tenantPackages) quotaUse(ctx context.Context) (tenant.QuotaUse, error) {
	q, ok := t.st.(tenant.Quotas)
	if !ok {
		return tenant.QuotaUse{}, fault.New(fault.Internal, "the tenant's database keeps no counts of its use")
	}
	return q.QuotaUse(ctx)
}
