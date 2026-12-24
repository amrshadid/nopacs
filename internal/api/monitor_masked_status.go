// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// maskJobsInProgress replaces, for a masked key, the counts of a tenant's
// jobs in progress in ts with those of the jobs it may read: a change of
// topics by search an unmasked key made is no job for it (jobHidden), so a
// count that held it would tell it the job exists. The jobs are counted
// from the job list as that key's ListJobs reads it
// (tenant.JobFilter.HideUnmaskedTopicsBatch), page after page, a read
// after the status's snapshot rather than in it. A list that fails, or
// does not end in maxWholeListPages pages, leaves the counts out, as a
// status leaves out any part it cannot read: the rule fails closed. A
// snapshot with no job in progress has nothing to hide and is kept as it
// is, with no read.
func (c *core) maskJobsInProgress(ctx context.Context, st tenant.Store, ts *v1.TenantStatus) {
	if ts.GetCounts() == nil || len(ts.Counts.JobsInProgress) == 0 {
		return
	}
	ts.Counts.JobsInProgress = nil
	p, ok := st.(tenant.Pipeline)
	if !ok {
		return
	}
	counts := map[tenant.JobState]int64{}
	page := master.Page{Limit: master.MaxPageLimit}
	for i := 0; ; i++ {
		if i == maxWholeListPages {
			return
		}
		jobs, next, err := p.ListJobs(ctx, tenant.JobFilter{InProgress: true, HideUnmaskedTopicsBatch: true}, page)
		if err != nil {
			return
		}
		for _, j := range jobs {
			counts[j.State]++
		}
		if next == "" {
			break
		}
		page.Cursor = next
	}
	for _, s := range tenant.JobStates() {
		if n := counts[s]; n > 0 {
			ts.Counts.JobsInProgress = append(ts.Counts.JobsInProgress,
				&v1.JobStateCount{State: enumOf[v1.JobState](v1.JobState_value, "JOB_STATE_", string(s)), Jobs: n})
		}
	}
}

// countsWithheld reports whether a masked key is withheld the totals of
// what the tenant whose store is st holds: while its mask is off, as the
// key's catalog reads then leave out whole what was archived as received
// (withholdSeries), and a total beside the catalog's would tell it by the
// difference how much is there. While the mask is on the totals are given,
// as the catalog's are. The rule fails closed: a mask that cannot be read,
// or a tenant with no store to read it from, withholds them. It is the one
// rule for every answer that carries such totals: a status
// (withholdStatusCounts), a tenant's quota (namedTenantQuota) and the
// events of space and quota (maskedTotals).
func (c *core) countsWithheld(ctx context.Context, st tenant.Store) bool {
	if st == nil {
		return true
	}
	on, err := c.values().OnTenant(st).Mask(ctx)
	return err != nil || !on
}

// withholdQuota clears q's use, marking it counts_withheld; the bounds and
// state are kept, since they are the tenant's settings and what a sender
// meets.
func withholdQuota(q *v1.TenantQuota) {
	if q == nil {
		return
	}
	q.UsedBytes, q.UsedInstances, q.PurgeBytes, q.PurgeInstances = 0, 0, 0, 0
	q.CountsWithheld = true
}

// withholdStatusCounts answers, for a masked key the tenant's totals are
// withheld from (countsWithheld), every total of ts of what the tenant
// holds as 0, each part marked counts_withheld:
//
//   - the counts of patients, studies, series and instances;
//   - each storage's used bytes, with its free bytes and scrub coverage,
//     which are worked out from them or count the same objects;
//   - each replica's series and objects, whose series in step, pending and
//     copying add up to every series on its primary, and its recalls;
//   - the recalls, the studies due to retention, and the throughput, which
//     count the files of every receiver;
//   - the quota's use;
//   - the deletes pending, the corrections unresolved and the findings of
//     scrub, marked by the status's own flag.
//
// What says how the tenant is set up or how late it is (bounds, states,
// times of passes, a replica's lag) is kept, and so are the quarantine and
// the receptions and jobs in progress, which a masked key's other reads
// already answer by their own rules.
func (c *core) withholdStatusCounts(ctx context.Context, st tenant.Store, ts *v1.TenantStatus) {
	if ts == nil || !c.countsWithheld(ctx, st) {
		return
	}
	ts.CountsWithheld = true
	ts.PendingDeletions, ts.PendingDeletionBytes, ts.UnresolvedCorrections = 0, 0, 0
	for _, f := range ts.GetOpenFindings() {
		f.Findings = 0
	}
	for _, f := range ts.GetLastScrub().GetFindings() {
		f.Findings = 0
	}
	if n := ts.GetCounts(); n != nil {
		n.Patients, n.Studies, n.Series, n.Instances = 0, 0, 0, 0
		n.CountsWithheld = true
	}
	if t := ts.GetThroughput(); t != nil {
		t.FilesReceivedPerSecond, t.BytesReceivedPerSecond, t.FilesArchivedPerSecond, t.BytesArchivedPerSecond = 0, 0, 0, 0
		t.CountsWithheld = true
	}
	for _, s := range ts.GetStorages() {
		s.UsedBytes, s.FreeBytes, s.Coverage = 0, nil, nil
		s.CountsWithheld = true
	}
	for _, r := range ts.GetReplicas() {
		withholdReplica(r)
	}
	if r := ts.GetRecalls(); r != nil {
		r.Requested, r.InProgress, r.Online, r.Failed, r.UnitsWaiting = 0, 0, 0, 0, 0
		r.CountsWithheld = true
	}
	if r := ts.GetRetention(); r != nil {
		r.StudiesDue, r.StudiesDueReview, r.StudiesDueHeld, r.NextDueTime = 0, 0, 0, nil
		r.CountsWithheld = true
	}
	withholdQuota(ts.GetQuota())
}

// jobCountsReadable reports whether every count of the job j is of rows a
// masked key may read, so they are never withheld from one: a change of
// topics by search, the only kind a masked key is shown only when a masked
// key made it (judgeJob), whose search then reads de-identified rows alone
// (tenant.TopicsBatchJob.Masked). Any other job, a masked key's own among
// them, may count what was archived as received: a scrub, a rebuild or a
// coverage pass reads the whole tenant whoever asked, and a send job's
// target may name a study archived as received, whose instances its sender
// refuses and counts. Its counts would tell by the difference how much of
// that there is.
func jobCountsReadable(j tenant.Job) bool {
	return j.Kind == tenant.JobTopicsBatch
}

// withholdJobCounts clears every count of the job m and of its kind (the
// files, series and studies of a deid coverage, a search backfill, an
// import, a disposal, a retrieve, a batch of deletes or a QR job), each
// tally's count and the failures not listed, marking the counts
// counts_withheld, for a masked key the tenant's totals are withheld from
// (countsWithheld) when the job's counts are not of rows that key may read
// (jobCountsReadable). The count of targets listed and what says which
// version of a profile a job ran are kept.
func withholdJobCounts(m *v1.Job) {
	if m.Counts == nil {
		m.Counts = &v1.JobCounts{}
	}
	listed := m.Counts.GetListed()
	clearCounts(m.Counts.ProtoReflect())
	m.Counts.Listed, m.Counts.CountsWithheld = listed, true
	if k := m.ProtoReflect().WhichOneof(m.ProtoReflect().Descriptor().Oneofs().ByName("kind")); k != nil {
		clearCounts(m.ProtoReflect().Get(k).Message())
	}
	m.FailuresNotListed = 0
	for _, t := range m.GetTallies() {
		t.Count = 0
	}
}

// clearCounts clears every number of m and of the messages under it but a
// version and a time: what is cleared is a count, read in withholdJobCounts.
func clearCounts(m protoreflect.Message) {
	var numbers []protoreflect.FieldDescriptor
	m.Range(func(f protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case f.IsMap():
		case f.IsList() && f.Kind() == protoreflect.MessageKind:
			for i := range v.List().Len() {
				clearCounts(v.List().Get(i).Message())
			}
		case f.Kind() == protoreflect.MessageKind && !timeMessage(f.Message()):
			clearCounts(v.Message())
		case numberField(f) && !strings.HasSuffix(string(f.Name()), "version"):
			numbers = append(numbers, f)
		}
		return true
	})
	for _, f := range numbers {
		m.Clear(f)
	}
}

// timeMessage reports whether m is a time or a duration, which says when or
// how late, never how much.
func timeMessage(m protoreflect.MessageDescriptor) bool {
	return m.FullName() == "google.protobuf.Timestamp" || m.FullName() == "google.protobuf.Duration"
}

// numberField reports whether f holds a number.
func numberField(f protoreflect.FieldDescriptor) bool {
	switch f.Kind() {
	case protoreflect.Int32Kind, protoreflect.Int64Kind, protoreflect.Uint32Kind, protoreflect.Uint64Kind,
		protoreflect.Sint32Kind, protoreflect.Sint64Kind, protoreflect.Fixed32Kind, protoreflect.Fixed64Kind,
		protoreflect.Sfixed32Kind, protoreflect.Sfixed64Kind, protoreflect.FloatKind, protoreflect.DoubleKind:
		return true
	}
	return false
}

// withholdReplica clears r's counts of series and objects, which add up to
// every series on its primary, and of its recalls, marking it
// counts_withheld; its lag and the rest are kept. A status
// (withholdStatusCounts) and ListReplicas clear them alike.
func withholdReplica(r *v1.ReplicaStatus) {
	r.SeriesInStep, r.SeriesPending, r.SeriesCopying, r.SeriesDamaged, r.ObjectsDamaged, r.RecallsInProgress = 0, 0, 0, 0, 0, 0
	r.CountsWithheld = true
}

// maskedTotals reports whether the answer of d, for the tenant whose store
// is st, withholds the tenant's totals: a masked key's, while they are
// withheld from it (countsWithheld).
func (c *core) maskedTotals(ctx context.Context, d access.Decision, st tenant.Store) bool {
	return d.Masked() && c.countsWithheld(ctx, st)
}
