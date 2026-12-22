// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tenant's download packages (tenant.Packages), on the tables of
// migrations/tenant/0012_download_packages.sql: package sqlkit's one
// implementation.

// CreatePackage implements tenant.Packages.
func (t *Tenant) CreatePackage(ctx context.Context, p tenant.NewPackage, members []tenant.PackageMember, leftOut []tenant.PackageLeftOut,
	now time.Time, audit master.AuditEntry,
) (tenant.Package, error) {
	return t.sending().CreatePackage(ctx, p, members, leftOut, now, audit)
}

// Package implements tenant.Packages.
func (t *Tenant) Package(ctx context.Context, id string) (tenant.Package, error) {
	return t.sending().Package(ctx, id)
}

// PackageByToken implements tenant.Packages.
func (t *Tenant) PackageByToken(ctx context.Context, tokenSHA256 tenant.SHA256) (tenant.Package, error) {
	return t.sending().PackageByToken(ctx, tokenSHA256)
}

// ListPackages implements tenant.Packages.
func (t *Tenant) ListPackages(ctx context.Context, f tenant.PackageFilter, page master.Page) ([]tenant.Package, string, error) {
	return t.sending().ListPackages(ctx, f, page)
}

// PackageMembers implements tenant.Packages.
func (t *Tenant) PackageMembers(ctx context.Context, id string, part int, page master.Page) ([]tenant.PackageMember, string, error) {
	return t.sending().PackageMembers(ctx, id, part, page)
}

// PackageFiles implements tenant.Packages.
func (t *Tenant) PackageFiles(ctx context.Context, id string, part int) ([]tenant.PackageFile, error) {
	return t.sending().PackageFiles(ctx, id, part)
}

// PackageLeftOut implements tenant.Packages.
func (t *Tenant) PackageLeftOut(ctx context.Context, id string) ([]tenant.PackageLeftOut, error) {
	return t.sending().PackageLeftOut(ctx, id)
}

// RevokePackage implements tenant.Packages.
func (t *Tenant) RevokePackage(ctx context.Context, id string, now time.Time, audit master.AuditEntry) (tenant.Package, error) {
	return t.sending().RevokePackage(ctx, id, now, audit)
}

// SetPackageState implements tenant.Packages.
func (t *Tenant) SetPackageState(ctx context.Context, id string, c tenant.PackageStateChange) (tenant.Package, error) {
	return t.sending().SetPackageState(ctx, id, c)
}

// DeletePackagesEndedBefore implements tenant.Packages.
func (t *Tenant) DeletePackagesEndedBefore(ctx context.Context, before time.Time, limit int) (int, error) {
	return t.sending().DeletePackagesEndedBefore(ctx, before, limit)
}

// PackagesPreparing implements tenant.Packages, on the columns of
// migrations/tenant/0013_prepared_packages.sql.
func (t *Tenant) PackagesPreparing(ctx context.Context, now time.Time, limit int) ([]string, error) {
	return t.sending().PackagesPreparing(ctx, now, limit)
}

// PackageMembersToPrepare implements tenant.Packages.
func (t *Tenant) PackageMembersToPrepare(ctx context.Context, id string, limit int) ([]tenant.PackageMember, error) {
	return t.sending().PackageMembersToPrepare(ctx, id, limit)
}

// RecordPreparedMember implements tenant.Packages.
func (t *Tenant) RecordPreparedMember(ctx context.Context, id string, ord int, m tenant.PreparedMember) error {
	return t.sending().RecordPreparedMember(ctx, id, ord, m)
}

// PreparedBytes implements tenant.Packages.
func (t *Tenant) PreparedBytes(ctx context.Context) (int64, error) {
	return t.sending().PreparedBytes(ctx)
}

// LeavePreparedMemberOut implements tenant.Packages.
func (t *Tenant) LeavePreparedMemberOut(ctx context.Context, id string, ord int, left tenant.PackageLeftOut) (tenant.Package, error) {
	return t.sending().LeavePreparedMemberOut(ctx, id, ord, left)
}

// EndExpiredPackages implements tenant.Packages.
func (t *Tenant) EndExpiredPackages(ctx context.Context, now time.Time, limit int) (int, error) {
	return t.sending().EndExpiredPackages(ctx, now, limit)
}

// PackagesWithPreparedBytes implements tenant.Packages.
func (t *Tenant) PackagesWithPreparedBytes(ctx context.Context, now time.Time, limit int) ([]tenant.PreparedCopy, error) {
	return t.sending().PackagesWithPreparedBytes(ctx, now, limit)
}

// RecordPreparedRemoved implements tenant.Packages.
func (t *Tenant) RecordPreparedRemoved(ctx context.Context, id, storage string, audit master.AuditEntry) error {
	return t.sending().RecordPreparedRemoved(ctx, id, storage, audit)
}
