// SPDX-License-Identifier: Apache-2.0

package api

import (
	"cmp"
	"context"
	"slices"
	"strconv"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/correct"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The contract's values of what the store keeps of a correction, and back.
var (
	correctionKinds = map[record.Kind]v1.CorrectionKind{
		record.KindDelete:  v1.CorrectionKind_CORRECTION_KIND_DELETE,
		record.KindRelabel: v1.CorrectionKind_CORRECTION_KIND_RELABEL,
		record.KindReplace: v1.CorrectionKind_CORRECTION_KIND_REPLACE,
		record.KindEdit:    v1.CorrectionKind_CORRECTION_KIND_EDIT,
		record.KindMove:    v1.CorrectionKind_CORRECTION_KIND_MOVE,
	}
	correctionStates = map[record.State]v1.CorrectionState{
		record.StatePrepared:  v1.CorrectionState_CORRECTION_STATE_PREPARED,
		record.StateCommitted: v1.CorrectionState_CORRECTION_STATE_COMMITTED,
		record.StatePurging:   v1.CorrectionState_CORRECTION_STATE_PURGING,
		record.StatePurged:    v1.CorrectionState_CORRECTION_STATE_PURGED,
		record.StateUndone:    v1.CorrectionState_CORRECTION_STATE_UNDONE,
		record.StateAbandoned: v1.CorrectionState_CORRECTION_STATE_ABANDONED,
	}
	heldKinds = map[string]v1.HeldValueKind{
		tenant.HeldPatient:  v1.HeldValueKind_HELD_VALUE_KIND_PATIENT,
		tenant.HeldStudy:    v1.HeldValueKind_HELD_VALUE_KIND_STUDY,
		tenant.HeldSeries:   v1.HeldValueKind_HELD_VALUE_KIND_SERIES,
		tenant.HeldInstance: v1.HeldValueKind_HELD_VALUE_KIND_INSTANCE,
	}
	objectDispositions = map[blob.Disposition]v1.ObjectDisposition{
		blob.Removed:  v1.ObjectDisposition_OBJECT_DISPOSITION_REMOVED,
		blob.Hidden:   v1.ObjectDisposition_OBJECT_DISPOSITION_HIDDEN,
		blob.Retained: v1.ObjectDisposition_OBJECT_DISPOSITION_RETAINED,
		blob.Unknown:  v1.ObjectDisposition_OBJECT_DISPOSITION_UNKNOWN,
	}
	resolvedDispositions = map[string]v1.InstanceDisposition{
		tenant.ResolvedCurrent:    v1.InstanceDisposition_INSTANCE_DISPOSITION_CURRENT,
		tenant.ResolvedSuperseded: v1.InstanceDisposition_INSTANCE_DISPOSITION_SUPERSEDED,
		tenant.ResolvedDeleted:    v1.InstanceDisposition_INSTANCE_DISPOSITION_DELETED,
		tenant.ResolvedUnknown:    v1.InstanceDisposition_INSTANCE_DISPOSITION_UNKNOWN,
	}
	findingKinds = map[tenant.ScrubFindingKind]v1.ScrubFindingKind{
		tenant.FindingMissing:               v1.ScrubFindingKind_SCRUB_FINDING_KIND_MISSING,
		tenant.FindingOrphan:                v1.ScrubFindingKind_SCRUB_FINDING_KIND_ORPHAN,
		tenant.FindingDamaged:               v1.ScrubFindingKind_SCRUB_FINDING_KIND_DAMAGED,
		tenant.FindingDisagreeing:           v1.ScrubFindingKind_SCRUB_FINDING_KIND_DISAGREEING,
		tenant.FindingManifestDamaged:       v1.ScrubFindingKind_SCRUB_FINDING_KIND_MANIFEST_DAMAGED,
		tenant.FindingRecordUnauthenticated: v1.ScrubFindingKind_SCRUB_FINDING_KIND_RECORD_UNAUTHENTICATED,
	}
)

// mapKey returns the key of m whose value is v, and whether there is one.
func mapKey[K comparable, V comparable](m map[K]V, v V) (K, bool) {
	for k, x := range m {
		if x == v {
			return k, true
		}
	}
	var zero K
	return zero, false
}

// targetOf returns the target a request names, as the store takes it.
func targetOf(t *v1.CorrectionTarget) tenant.CorrectionTarget {
	return tenant.CorrectionTarget{Patient: t.GetPatientLabel(), Study: t.GetStudyLabel(), Series: t.GetSeriesLabel(), Instance: t.GetInstanceId()}
}

// targetByID returns the target a request names, its id (when it gives one
// instead of labels) turned into the labels the catalog gives that row now
// (byID): a series' id with an instance, any level's without.
func targetByID(ctx context.Context, r tenant.CatalogIDReads, t *v1.CorrectionTarget) (tenant.CorrectionTarget, error) {
	out := targetOf(t)
	if t.GetId() == "" {
		return out, nil
	}
	levels := anyLevel
	if out.Instance != "" {
		levels = seriesLevel
	}
	path, err := byID(ctx, r, "target.id", t.GetId(), labelsOf(out.Patient, out.Study, out.Series), levels...)
	if err != nil {
		return out, err
	}
	out.Patient, out.Study, out.Series = path.Patient, path.Study, path.Series
	return out, nil
}

// targetMessage returns a target as the contract writes it.
func targetMessage(t tenant.CorrectionTarget) *v1.CorrectionTarget {
	return &v1.CorrectionTarget{PatientLabel: t.Patient, StudyLabel: t.Study, SeriesLabel: t.Series, InstanceId: t.Instance}
}

// correctionCounts returns a correction's counts as the contract writes them.
func correctionCounts(c tenant.CorrectionCounts) *v1.CorrectionCounts {
	return &v1.CorrectionCounts{Patients: c.Patients, Studies: c.Studies, Series: c.Series, Instances: c.Instances, Bytes: c.Bytes,
		ObjectsRemoved: c.ObjectsRemoved, BytesRemoved: c.BytesRemoved, ObjectsCopied: c.ObjectsCopied,
		ObjectsSuperseded: c.ObjectsSuperseded, ObjectsKept: c.ObjectsKept, ObjectsOwned: c.ObjectsOwned}
}

// peersMessage returns the senders a correction's data was sent to.
func peersMessage(peers []tenant.PeerCopy) []*v1.PeerCopy {
	out := make([]*v1.PeerCopy, 0, len(peers))
	for _, p := range peers {
		out = append(out, &v1.PeerCopy{Sender: p.Sender, Instances: p.Instances, LastSendTime: timestamp(p.LastSend)})
	}
	return out
}

// holdsMessage returns the values a delete holds arrivals by, ordered by
// the contract's order of kinds, then value.
func holdsMessage(holds []tenant.HeldValue) []*v1.HeldValue {
	out := make([]*v1.HeldValue, 0, len(holds))
	for _, h := range holds {
		out = append(out, &v1.HeldValue{Kind: heldKinds[h.Kind], Value: h.Value})
	}
	slices.SortFunc(out, func(a, b *v1.HeldValue) int {
		return cmp.Or(cmp.Compare(a.GetKind(), b.GetKind()), cmp.Compare(a.GetValue(), b.GetValue()))
	})
	return out
}

// correctionMessage returns a correction as the contract writes it. Its
// holds are given only when withHolds, as for a read of one correction.
func correctionMessage(c tenant.Correction, withHolds bool) *v1.Correction {
	m := &v1.Correction{
		Id: c.ID, Kind: correctionKinds[c.Kind], State: correctionStates[c.State], Target: targetMessage(c.Target),
		ToLabel: c.ToLabel, QuarantinedFile: c.Quarantine, Reason: c.Reason, CreatedByKeyId: c.KeyID,
		CreateTime: timestamp(c.Created), EndTime: timestamp(c.Ended), Counts: correctionCounts(c.Counts),
		StateReason: c.StateReason, ArrivalsAllowed: c.ArrivalsAllowed, UndoReason: c.UndoReason,
		Unresolved: c.Unresolved, Origin: v1.CorrectionOrigin_CORRECTION_ORIGIN_PERSON, Swept: c.Swept,
		OverrideRetention: c.OverrideRetention, OverrideReason: c.OverrideReason, CopiesAbandoned: c.CopiesAbandoned,
		IdentityRewriteRefused: c.IdentityRefused, SentTo: peersMessage(c.SentTo),
	}
	if c.Origin == tenant.OriginRetention {
		m.Origin, m.RetentionRule, m.RetentionDueTime = v1.CorrectionOrigin_CORRECTION_ORIGIN_RETENTION, c.RetentionRule, timestamp(c.RetentionDue)
	}
	// A purge time is set from the commit on, and said only while the
	// correction can still reach its purge, never for one unresolved.
	// A rejection's delete that only a person purges has no purge time to
	// say (its stored one is a time no clock reaches).
	m.RejectionId = c.RejectionID
	if c.State == record.StateCommitted || c.State == record.StatePurging || c.State == record.StatePurged {
		if !c.Unresolved && (!c.ManualPurge || c.State != record.StateCommitted) {
			m.PurgeTime = timestamp(c.PurgeAfter)
		}
	}
	if c.State != record.StatePrepared && c.State != record.StateAbandoned {
		m.CommitTime = timestamp(c.CommitTime)
	}
	if c.Kind == record.KindReplace {
		m.OldSha256, m.NewSha256 = c.OldSHA256.String(), c.NewSHA256.String()
		m.OldRevision, m.NewRevision = int32(c.OldRevision), int32(c.NewRevision) //nolint:gosec // G115: a revision is at most layout.MaxRevision.
	}
	for _, d := range c.Dispositions {
		m.Dispositions = append(m.Dispositions, &v1.StorageDisposition{Storage: d.Storage, ObjectsRemoved: d.Removed, ObjectsHidden: d.Hidden,
			ObjectsRetained: d.Retained, ObjectsUnknown: d.Unknown, VersionsRemoved: d.VersionsRemoved, RetainUntil: timestamp(d.RetainUntil),
			ReplicaOf: d.ReplicaOf, SwitchGeneration: d.SwitchGeneration})
	}
	if withHolds && c.Kind == record.KindDelete {
		m.Holds = holdsMessage(c.Holds)
	}
	return m
}

// previewMessage returns a delete's preview as the contract writes it.
func previewMessage(p correct.Preview) *v1.DeletePreview {
	m := &v1.DeletePreview{
		Counts: correctionCounts(p.Counts), Storages: p.Storages, SentTo: peersMessage(p.SentTo), Jobs: p.Jobs,
		JobsNotListed: p.JobsNotListed, Confirm: p.Confirm, PurgeTime: timestamp(p.PurgeAfter),
		Quarantined: p.Quarantined, Receptions: p.Receptions, HeldAfterPurge: p.HeldAfterPurge, TenantJobs: p.TenantJobs,
		Holds: p.Holds, StudiesUnderMinimum: p.StudiesUnderMinimum, KeepUntil: timestamp(p.KeepUntil),
		BlockedByCorrections: p.BlockedBy,
	}
	if m.Storages == nil {
		m.Storages = []string{}
	}
	for _, sp := range p.Purges {
		m.StoragePurges = append(m.StoragePurges, &v1.StoragePurge{Storage: sp.Storage, Expected: objectDispositions[sp.Expected],
			Why: clip(sp.Why, tenant.MaxStateReasonLength-3), ReplicaOf: sp.ReplicaOf})
	}
	return m
}

// findingMessage returns a scrub finding as the contract writes it.
func findingMessage(f tenant.ScrubFinding) *v1.ScrubFinding {
	m := &v1.ScrubFinding{
		Id: f.ID, Kind: findingKinds[f.Kind], Storage: f.Storage, Key: f.Key, PatientLabel: f.Path.Patient,
		StudyLabel: f.Path.Study, SeriesLabel: f.Path.Series, InstanceId: f.SOPInstanceUID,
		ExpectedSize: f.ExpectedSize, FoundSize: f.FoundSize, Job: f.Job, FindTime: timestamp(f.Found),
		ClearTime: timestamp(f.Cleared), ClearJob: f.ClearJob, Revision: int32(f.Revision), //nolint:gosec // G115: a finding's revision is at most a million.
		ReplicaOf: f.ReplicaOf,
	}
	if !f.ExpectedSHA256.IsZero() {
		m.ExpectedSha256 = f.ExpectedSHA256.String()
	}
	if !f.FoundSHA256.IsZero() {
		m.FoundSha256 = f.FoundSHA256.String()
	}
	return m
}

// resolvedMessage returns what became of one pair, as the contract writes
// it.
func resolvedMessage(r tenant.ResolvedInstance) *v1.ResolvedInstance {
	m := &v1.ResolvedInstance{
		Member:      &v1.InstanceRef{InstanceId: r.Ref.UID, Revision: int32(r.Ref.Revision)}, //nolint:gosec // G115: checked at most layout.MaxRevision.
		Disposition: resolvedDispositions[r.Disposition],
	}
	switch r.Disposition {
	case tenant.ResolvedCurrent, tenant.ResolvedSuperseded:
		m.CurrentRevision = int32(r.CurrentRevision) //nolint:gosec // G115: a revision is at most layout.MaxRevision.
		if !r.SHA256.IsZero() {
			m.Sha256 = r.SHA256.String()
		}
		m.PatientLabel, m.StudyLabel, m.SeriesLabel = r.Path.Patient, r.Path.Study, r.Path.Series
	}
	switch r.Disposition {
	case tenant.ResolvedSuperseded, tenant.ResolvedDeleted:
		m.Correction, m.BytesKept = r.Correction, r.BytesKept
	}
	return m
}

// countDetails adds what a delete covers to its audit details.
func countDetails(d map[string]string, c tenant.CorrectionCounts) {
	for k, v := range map[string]int64{"patients": c.Patients, "studies": c.Studies, "series": c.Series, "instances": c.Instances, "bytes": c.Bytes} {
		d[k] = strconv.FormatInt(v, 10)
	}
}
