// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ReviseItem is one instance's new revision within a ReviseSeriesRequest:
// the fields of a ReviseRequest that belong to one file.
type ReviseItem struct {
	// Instance is the instance's SOP Instance UID; OldSHA256 the archived
	// checksum of the revision File was made from.
	Instance  string
	OldSHA256 tenant.SHA256
	// File is the new revision's bytes, already de-identified and checked.
	File []byte
	// Profile, ProfileSHA256, Base, Unnamed, UnnamedOver and KeepLine are
	// as ReviseRequest's.
	Profile             tenant.ProfileRef
	ProfileSHA256, Base string
	Unnamed             []sidecar.UnnamedElement
	UnnamedOver         int
	KeepLine            bool
}

// ReviseSeriesRequest is the new revisions of some instances of one series,
// which a profile re-run asks the engine to publish as one correction.
type ReviseSeriesRequest struct {
	// Target names the series by its labels and Series Instance UID.
	Target tenant.CorrectionTarget
	// Items are the instances' new revisions, each instance once.
	Items []ReviseItem
	// Values, Reason, KeyID, Audit and Guard are as ReviseRequest's.
	Values        []EditChange
	Reason, KeyID string
	Audit         master.AuditEntry
	Guard         tenant.Guard
}

// ReviseSeries publishes each item's File as the next revision of its
// instance, as Revise does for one, in one correction: one row, one
// rewrite of the series' manifest and metadata, one publish, one undo.
// It is how a profile re-run publishes a series whose newer version
// changes many instances: an instance at a time rewrote the series'
// metadata once per instance, so a series of n changed instances cost
// about n² line reads. The series' other instances are left as they are.
// Any item changed since its file was made, a hold, or another correction
// over the series refuses the whole batch and publishes nothing; the
// caller may then publish its items one by one.
func (e *Engine) ReviseSeries(ctx context.Context, r ReviseSeriesRequest) (tenant.Correction, error) {
	if err := e.fence(ctx); err != nil {
		return tenant.Correction{}, err
	}
	if r.Target.Series == "" || r.Target.Instance != "" || len(r.Items) == 0 || len(r.Items) > tenant.MaxEditInstances {
		return tenant.Correction{}, fault.New(fault.Invalid, "a batch of revisions names one series and 1 to "+
			strconv.Itoa(tenant.MaxEditInstances)+" of its instances")
	}
	if err := r.Target.Validate(); err != nil {
		return tenant.Correction{}, err
	}
	for _, c := range r.Values {
		if !seriesValueTags[c.Tag] {
			return tenant.Correction{}, fault.New(fault.Invalid, "a revision names catalog values of the series only")
		}
	}
	items := make(map[string]ReviseItem, len(r.Items))
	for _, it := range r.Items {
		if it.Instance == "" || len(it.File) == 0 || it.Profile.IsZero() {
			return tenant.Correction{}, fault.New(fault.Invalid, "a revision names an instance, its bytes and the profile version that made them")
		}
		if _, ok := items[it.Instance]; ok {
			return tenant.Correction{}, fault.New(fault.Invalid, "a batch of revisions names each instance once")
		}
		items[it.Instance] = it
	}
	uids := make([]string, 0, len(items))
	for uid := range items {
		uids = append(uids, uid)
	}
	// The order the store reads a series' instances in, so the targets of
	// one series stay together for writeEdit and the confirm token is the
	// same for the same batch.
	slices.Sort(uids)
	targets := make([]tenant.EditTarget, 0, len(uids))
	for _, uid := range uids {
		t := r.Target
		t.Instance = uid
		got, err := e.editTargets(ctx, t)
		if err != nil {
			return tenant.Correction{}, err
		}
		if len(got) != 1 || got[0].SHA256 != items[uid].OldSHA256 {
			return tenant.Correction{}, fault.Wrap(fault.Precondition, tenant.ErrTargetChanged, "an instance changed since its new revision was made")
		}
		targets = append(targets, got[0])
	}
	lines, err := e.seriesLines(ctx, targets)
	if err != nil {
		return tenant.Correction{}, err
	}
	edits := make([]tenant.EditPrepared, len(targets))
	confirm := sha256.New()
	confirm.Write([]byte("nopacs-revise-series-1"))
	files := make(map[string]editWith, len(targets))
	for i, t := range targets {
		edits[i] = tenant.EditPrepared{UID: t.UID, SeriesUID: t.SeriesUID, OldRevision: t.Revision, OldSHA256: t.SHA256, RestoreLine: lines[t.UID]}
		confirm.Write([]byte("\x00" + t.UID + "\x00" + strconv.Itoa(t.Revision) + "\x00" + t.SHA256.String()))
		it := items[t.UID]
		files[t.UID] = editWith{file: it.File, profile: it.Profile.String(), profileSHA256: it.ProfileSHA256, base: it.Base,
			unnamed: it.Unnamed, unnamedOver: it.UnnamedOver, keepLine: it.KeepLine}
	}
	now := e.now()
	id, err := tenant.NewCorrectionID(now)
	if err != nil {
		return tenant.Correction{}, err
	}
	issued := strconv.FormatInt(now.UnixMicro(), 10)
	c, made, err := e.cfg.Store.PrepareCorrection(ctx, tenant.CorrectionPrepare{ID: id, Kind: record.KindEdit, Target: r.Target,
		Confirm: "c1." + issued + "." + hex.EncodeToString(confirm.Sum(nil)), Reason: r.Reason, KeyID: r.KeyID, Edits: edits,
		EditSubset: true, Now: now}, r.Audit, r.Guard)
	if err != nil || !made {
		return c, err
	}
	ctx, cancel := detached(ctx)
	defer cancel()
	if err := e.reached(c, "prepared"); err != nil {
		return c, err
	}
	if err := e.writeRecords(ctx, c); err != nil {
		return e.abandon(ctx, c, reasonStorage, err)
	}
	if err := e.reached(c, "records"); err != nil {
		return c, err
	}
	return e.writeEdit(ctx, c, targets, editWith{changes: r.Values, files: files})
}
