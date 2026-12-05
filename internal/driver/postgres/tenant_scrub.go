// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tenant's scrubs (tenant.Scrubbing), on the tables of
// migrations/tenant/0001_baseline.sql: package sqlkit's one implementation,
// run here in Postgres's transactions at read committed, as the senders'
// and jobs' are. A finding's write locks a unit of work's row (its fence),
// then the job's, then the finding's.

// RecordScrubFinding implements tenant.Scrubbing.
func (t *Tenant) RecordScrubFinding(ctx context.Context, f tenant.ScrubFindingRecord) (tenant.ScrubFinding, bool, error) {
	return t.sending().RecordScrubFinding(ctx, f)
}

// RecordReadDamage implements tenant.Scrubbing.
func (t *Tenant) RecordReadDamage(ctx context.Context, r tenant.ReadDamageRecord) (tenant.ScrubFinding, bool, error) {
	return t.sending().RecordReadDamage(ctx, r)
}

// ClearScrubFinding implements tenant.Scrubbing.
func (t *Tenant) ClearScrubFinding(ctx context.Context, fence tenant.WorkFence, id string, now time.Time) (tenant.ScrubFinding, bool, error) {
	return t.sending().ClearScrubFinding(ctx, fence, id, now)
}

// ClearObjectFindings implements tenant.Scrubbing.
func (t *Tenant) ClearObjectFindings(ctx context.Context, fence tenant.WorkFence, storage, key string, kinds []tenant.ScrubFindingKind,
	now time.Time) (int, error) {
	return t.sending().ClearObjectFindings(ctx, fence, storage, key, kinds, now)
}

// SeriesScrubFindings implements tenant.Scrubbing.
func (t *Tenant) SeriesScrubFindings(ctx context.Context, storage string, path label.Path, afterKey string,
	afterKind tenant.ScrubFindingKind) ([]tenant.ScrubFinding, error) {
	return t.sending().SeriesScrubFindings(ctx, storage, path, afterKey, afterKind)
}

// AddScrubTallies implements tenant.Scrubbing.
func (t *Tenant) AddScrubTallies(ctx context.Context, fence tenant.WorkFence, tallies map[string]int64) error {
	return t.sending().AddScrubTallies(ctx, fence, tallies)
}

// SetScrubTallies implements tenant.Scrubbing.
func (t *Tenant) SetScrubTallies(ctx context.Context, fence tenant.WorkFence, tallies map[string]int64) error {
	return t.sending().SetScrubTallies(ctx, fence, tallies)
}

// LastScrub implements tenant.Scrubbing.
func (t *Tenant) LastScrub(ctx context.Context, storage string) (tenant.Job, bool, error) {
	return t.sending().LastScrub(ctx, storage)
}

// ListScrubFindings implements tenant.Scrubbing.
func (t *Tenant) ListScrubFindings(ctx context.Context, filter tenant.ScrubFindingFilter, page master.Page) ([]tenant.ScrubFinding, string, error) {
	return t.sending().ListScrubFindings(ctx, filter, page)
}

// OpenScrubFindings implements tenant.Scrubbing.
func (t *Tenant) OpenScrubFindings(ctx context.Context) (map[tenant.ScrubFindingKind]int64, error) {
	return t.sending().OpenScrubFindings(ctx)
}

// DamagedInstances implements tenant.Scrubbing.
func (t *Tenant) DamagedInstances(ctx context.Context, uids []string) (map[string]string, error) {
	return t.sending().DamagedInstances(ctx, uids)
}

// RecordSeriesVerified implements tenant.VerificationRecorder.
func (t *Tenant) RecordSeriesVerified(ctx context.Context, v tenant.SeriesVerified) error {
	return t.sending().RecordSeriesVerified(ctx, v)
}

// SeriesVerifications implements tenant.VerificationSource.
func (t *Tenant) SeriesVerifications(ctx context.Context, storage, after string, limit int) ([]tenant.SeriesVerification, string, error) {
	return t.sending().SeriesVerifications(ctx, storage, after, limit)
}

// RecordSidecarRewritten implements tenant.SidecarRewrites.
func (t *Tenant) RecordSidecarRewritten(ctx context.Context, seriesUID, storage string, sidecar tenant.SHA256, now time.Time) (bool, error) {
	return t.sending().RecordSidecarRewritten(ctx, seriesUID, storage, sidecar, now)
}

// RecordSidecarResealed implements tenant.SidecarRewrites.
func (t *Tenant) RecordSidecarResealed(ctx context.Context, seriesUID, storage string, sidecar, was, manifest tenant.SHA256,
	now time.Time) (bool, error) {
	return t.sending().RecordSidecarResealed(ctx, seriesUID, storage, sidecar, was, manifest, now)
}

// ForgetSidecar implements tenant.SidecarRewrites.
func (t *Tenant) ForgetSidecar(ctx context.Context, seriesUID, storage string) (bool, error) {
	return t.sending().ForgetSidecar(ctx, seriesUID, storage)
}

// PassEnded implements tenant.PassMarks.
func (t *Tenant) PassEnded(ctx context.Context, pass string) (bool, error) {
	return t.sending().PassEnded(ctx, pass)
}

// MarkPassEnded implements tenant.PassMarks.
func (t *Tenant) MarkPassEnded(ctx context.Context, pass string, now time.Time) error {
	return t.sending().MarkPassEnded(ctx, pass, now)
}

// SidecarsUnrecorded implements tenant.PassMarks.
func (t *Tenant) SidecarsUnrecorded(ctx context.Context, after string, limit int) ([]tenant.CatalogSeries, error) {
	return t.sending().SidecarsUnrecorded(ctx, after, limit)
}
