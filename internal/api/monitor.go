// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// monitorService is MonitorService: a tenant's numbers now, read from its
// database in one snapshot and from what the server holds in memory, and
// the stream of its events.
type monitorService struct{ c *core }

var _ nopacsv1connect.MonitorServiceHandler = monitorService{}

// GetStatus answers the status of one tenant, or a page of every tenant's.
// A tenant whose database does not answer is answered with its state and
// what is held in memory rather than refused: that is when its status
// matters most. A fenced tenant, which serves no data, is answered with
// its state alone. The request is recorded in the log of its scope, or for
// a tenant whose database does not answer or is fenced, in the
// installation's log (with the reason, for the first). A masked key's
// counts of jobs in progress leave out the jobs hidden from it
// (maskJobsInProgress), and while the tenant's mask is off its totals of
// what the tenant holds are withheld (withholdStatusCounts).
func (s monitorService) GetStatus(ctx context.Context, req *v1.GetStatusRequest) (*v1.GetStatusResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.MonitorServiceGetStatusProcedure)
	if err != nil {
		return nil, err
	}
	scope, err := scopeOf("scope", req.GetScope())
	if err != nil {
		return nil, c.fail(d, err)
	}
	out := &v1.GetStatusResponse{}
	if scope.IsInstallation() {
		page, err := pageOf(req.GetPageSize(), req.GetPageToken())
		if err != nil {
			return nil, c.fail(d, err)
		}
		rows, next, err := c.master.ListTenants(ctx, page)
		if err != nil {
			return nil, c.fail(d, listError(err, page.Cursor))
		}
		for _, t := range rows {
			// A fenced tenant serves no data: its status is its state alone.
			st, _ := c.reg.DataReader(t.Name)
			ts := c.tenantStatus(ctx, t.Name, st)
			if d.Masked() {
				c.maskJobsInProgress(ctx, st, ts)
				c.withholdStatusCounts(ctx, st, ts)
			}
			out.Tenants = append(out.Tenants, ts)
		}
		out.NextPageToken = next
		out.ExpiringKeys = c.expiringKeys(ctx)
		out.Time = timestamp(c.now())
		c.done(d, nil)
		return out, nil
	}
	if req.GetPageSize() != 0 {
		return nil, c.fail(d, invalid("page_size", "is zero with a tenant"))
	}
	if req.GetPageToken() != "" {
		return nil, c.fail(d, invalid("page_token", "is empty with a tenant"))
	}
	st, err := c.tenantStore(ctx, d, scope.Tenant)
	switch {
	case err == nil:
		ts := c.tenantStatus(ctx, scope.Tenant, st)
		if d.Masked() {
			c.maskJobsInProgress(ctx, st, ts)
			c.withholdStatusCounts(ctx, st, ts)
		}
		out.Tenants = []*v1.TenantStatus{ts}
		out.Time = timestamp(c.now())
		c.done(d, st)
	case fault.KindOf(err) == fault.Unavailable:
		// The tenant is there and its database does not answer: its status
		// is what the server holds, recorded where a log can be written.
		ts := c.tenantStatus(ctx, scope.Tenant, nil)
		if d.Masked() {
			c.withholdStatusCounts(ctx, nil, ts)
		}
		out.Tenants = []*v1.TenantStatus{ts}
		out.Time = timestamp(c.now())
		c.record(d, nil, master.OutcomeDone, "", access.Facts{TenantName: scope.Tenant,
			Details: map[string]string{detailScope: scope.String(), access.DetailRerouted: reroutedValue}})
	case errors.Is(err, master.ErrFencedRead):
		// A fenced tenant serves no data, but its state stays visible: its
		// status is that state alone, recorded in the installation's log.
		out.Tenants = []*v1.TenantStatus{c.tenantStatus(ctx, scope.Tenant, nil)}
		out.Time = timestamp(c.now())
		c.record(d, nil, master.OutcomeDone, "", access.Facts{TenantName: scope.Tenant, Details: map[string]string{detailScope: scope.String()}})
	default:
		return nil, c.failWith(d, nil, access.Facts{TenantName: scope.Tenant}, err)
	}
	return out, nil
}

// tenantStatus returns the status of the tenant named name: its state as
// the registry sees it; from st, when its database answers, the snapshot of
// its counts and feed, its storages and its incoming limit; and from
// memory, its receivers and throughput. A part that cannot be read is left
// out, never answered as an error: the rest still says what can be said.
func (c *core) tenantStatus(ctx context.Context, name string, st tenant.Store) *v1.TenantStatus {
	ts := &v1.TenantStatus{Tenant: name}
	if state, ok := c.reg.State(name); ok {
		ts.DatabaseState = tenantState(state.State)
		ts.DatabaseStateTime = timestamp(state.Since)
	}
	live, _ := c.live.TenantLive(name)
	ts.Throughput = &v1.Throughput{
		FilesReceivedPerSecond: live.Throughput.FilesReceived, BytesReceivedPerSecond: live.Throughput.BytesReceived,
		FilesArchivedPerSecond: live.Throughput.FilesArchived, BytesArchivedPerSecond: live.Throughput.BytesArchived,
	}
	receivers, senders := live.Receivers, live.Senders
	if st != nil {
		var snap tenant.StatusSnapshot
		feed, ok := st.(tenant.Events)
		snapped := false
		if ok {
			if s, err := feed.StatusSnapshot(ctx); err == nil {
				snap, snapped = s, true
				ts.EventCursor, ts.EventHistory = s.EventCursor, s.History
				ts.Counts = countsMessage(s)
			}
		}
		if p, ok := st.(tenant.Pipeline); ok {
			if snapped {
				ts.Storages = c.storageStatuses(ctx, name, st, p, snap, live)
			}
			if receivers == nil {
				// Nothing runs the tenant's receivers yet: they are read
				// from the database, each with the health that says so.
				receivers, _ = allReceivers(ctx, p)
			}
			if senders == nil {
				senders, _ = allSenders(ctx, p)
			}
		}
		if limit, err := c.values().OnTenant(st).IncomingLimit(ctx); err == nil {
			ts.IncomingLimitBytes = limit
		}
		c.copiesStatus(ctx, st, ts)
		c.quarantineStatus(ctx, st, ts)
		ts.Quota = c.tenantQuota(ctx, st)
	}
	for _, r := range receivers {
		rs := &v1.ReceiverStatus{Receiver: r.Name, Health: healthMessage(c.receiverHealth(name, r))}
		if r.Type == tenant.ReceiverDIMSE {
			rs.AnyCaller = r.DIMSE.AnyCaller
		}
		ts.Receivers = append(ts.Receivers, rs)
	}
	for _, sn := range senders {
		h := c.senders.SenderHealth(name, sn)
		ts.Senders = append(ts.Senders, &v1.SenderStatus{
			Sender: sn.Name, Health: senderHealthMessage(h), OpenAssociations: int32(h.OpenAssociations), //nolint:gosec // G115: at most 1024.
		})
	}
	return ts
}

// countsMessage returns the counts of a snapshot as the contract writes
// them.
func countsMessage(s tenant.StatusSnapshot) *v1.TenantCounts {
	m := &v1.TenantCounts{
		Patients: s.Catalog.Patients, Studies: s.Catalog.Studies, Series: s.Catalog.Series, Instances: s.Catalog.Instances,
		QuarantinedFiles: s.QuarantinedFiles, QuarantinedBytes: s.QuarantinedBytes, IncomingBytes: s.IncomingBytes,
	}
	for _, sc := range s.InProgress {
		m.ReceptionsInProgress = append(m.ReceptionsInProgress, &v1.ReceptionStepCount{Step: stepOf(sc.Step), Receptions: sc.Receptions})
	}
	for _, jc := range s.JobsInProgress {
		m.JobsInProgress = append(m.JobsInProgress, &v1.JobStateCount{State: enumOf[v1.JobState](v1.JobState_value, "JOB_STATE_", string(jc.State)), Jobs: jc.Jobs})
	}
	return m
}

// storageStatuses returns each of the tenant's storages, ordered by name:
// its used bytes from the snapshot; its free bytes, the smaller of what was
// last measured and what is left under its capacity, absent when neither
// is known; and whether it is below its reserve, as last measured.
func (c *core) storageStatuses(ctx context.Context, name string, st tenant.Store, p tenant.Pipeline, snap tenant.StatusSnapshot, live TenantLive) []*v1.StorageStatus {
	rows, err := allStorages(ctx, p)
	if err != nil {
		return nil
	}
	out := make([]*v1.StorageStatus, 0, len(rows))
	for _, r := range rows {
		used := snap.StorageBytes[r.Name]
		m := &v1.StorageStatus{Storage: r.Name, UsedBytes: used, CapacityBytes: r.CapacityBytes}
		c.storageFacts(ctx, name, st, r, m)
		measured, known := live.Storages[r.Name]
		var free int64
		switch {
		case known && r.CapacityBytes > 0:
			free = min(measured.FreeBytes, max(r.CapacityBytes-used, 0))
		case known:
			free = measured.FreeBytes
		case r.CapacityBytes > 0:
			free, known = max(r.CapacityBytes-used, 0), true
		}
		if known {
			m.FreeBytes = &free
		}
		m.NearlyFull = measured.NearlyFull
		out = append(out, m)
	}
	return out
}

// copiesStatus fills a tenant's status with its replicas, its recalls and
// where its retention stands. A part that cannot be read is left out.
func (c *core) copiesStatus(ctx context.Context, st tenant.Store, ts *v1.TenantStatus) {
	now := c.now()
	ts.Replicas = replicaStatuses(ctx, st, now)
	if rc, ok := st.(tenant.Recalls); ok {
		if n, err := rc.RecallCounts(ctx, now); err == nil {
			ts.Recalls = &v1.RecallCounts{Requested: n.Requested, InProgress: n.InProgress, Online: n.Online, Failed: n.Failed}
		}
	}
	if rs, ok := st.(tenant.Retention); ok {
		if clock, err := rs.RetentionClock(ctx); err == nil {
			ts.Retention = retentionStatusMessage(clock)
			c.retentionCounts(ctx, st, rs, clock, now, ts.Retention)
		}
	}
}

// maxStatusDueStudies bounds how many studies a status reads to count the
// studies due: a status is polled, and a tenant with more due than this has
// no use for the exact count in it (ListDueStudies pages through them).
const maxStatusDueStudies = 5000

// retentionCounts fills a tenant's retention status with its rules, the
// studies due and when the next one becomes due, and its holds. A count that
// cannot be read is left at zero, as the rest of a status is. The studies due
// are counted over at most maxStatusDueStudies studies, oldest due first, so
// the next due time is known only when it comes within them.
func (c *core) retentionCounts(ctx context.Context, st tenant.Store, rs tenant.Retention, clock tenant.RetentionClock, now time.Time, m *v1.RetentionStatus) {
	if rules, err := wholeList(ctx, "retention rules", func(ctx context.Context, p master.Page) ([]tenant.RetentionRule, string, error) {
		return rs.ListRetentionRules(ctx, now, p)
	}); err == nil {
		m.Rules = int64(len(rules))
	}
	effective := clock.Effective(now)
	page := master.Page{Limit: master.MaxPageLimit}
	// A forecast to the end of time lists the studies due and those to come in
	// one order, so one pass counts the first and finds the first of the
	// second.
	f := tenant.DueFilter{IncludeHeld: true, Now: effective, Before: effective.AddDate(100, 0, 0)}
	seen := 0
	for seen < maxStatusDueStudies {
		items, next, err := rs.DueStudies(ctx, f, page)
		if err != nil {
			break
		}
		for _, it := range items {
			seen++
			switch {
			case it.Due.After(effective):
				m.NextDueTime = timestamp(it.Due)
				seen = maxStatusDueStudies
			case it.Held:
				m.StudiesDueHeld++
			case it.Action == tenant.RetentionReview:
				m.StudiesDue++
				m.StudiesDueReview++
			default:
				m.StudiesDue++
			}
			if seen == maxStatusDueStudies {
				break
			}
		}
		if next == "" {
			break
		}
		page.Cursor = next
	}
	hs, ok := st.(tenant.Holds)
	if !ok {
		return
	}
	if holds, err := wholeList(ctx, "holds", func(ctx context.Context, p master.Page) ([]tenant.Hold, string, error) {
		return hs.ListHolds(ctx, tenant.HoldFilter{States: []tenant.HoldState{tenant.HoldActive}}, p)
	}); err == nil {
		m.ActiveHolds = int64(len(holds))
	}
	if owed, err := hs.HoldRecordsOwed(ctx, tenant.HoldOwedPage{Limit: tenant.MaxHoldList}); err == nil {
		m.HoldRecordsOwed = int64(len(owed))
	}
}

// allStorages reads every storage of the tenant, page after page.
func allStorages(ctx context.Context, p tenant.Pipeline) ([]tenant.Storage, error) {
	return wholeList(ctx, "storages", p.ListStorages)
}

// allReceivers reads every receiver of the tenant, page after page.
func allReceivers(ctx context.Context, p tenant.Pipeline) ([]tenant.Receiver, error) {
	return wholeList(ctx, "receivers", p.ListReceivers)
}

// allSenders reads every sender of the tenant, page after page, ordered by
// name.
func allSenders(ctx context.Context, p tenant.Pipeline) ([]tenant.Sender, error) {
	return wholeList(ctx, "senders", p.ListSenders)
}
