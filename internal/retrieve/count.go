// SPDX-License-Identifier: Apache-2.0

package retrieve

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/remote"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// finishArrived counts what arrived of each study arriving whose
// receptions have all ended, and ends it done.
func (u *unitRun) finishArrived(ctx context.Context, studyUIDs []tenant.RetrieveStudy) error {
	for _, s := range studyUIDs {
		if s.State != tenant.RetrieveArriving {
			continue
		}
		if err := u.finishOne(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

// errStillArriving says a study's receptions have not all ended.
var errStillArriving = errors.New("retrieve: the study's receptions have not ended")

// finishOne counts one study's arrivals, by its archived UID: every
// reception at the job's receiver of that study that opened at or after
// the study's retrieve began, which the archived UID finds without any map
// of originals, since the receiver archives the study under the keyed
// remapping the job computed. It waits while one has not ended (the
// receiver's quiet period after the last file), and while none opened and
// the node said it sent files, up to ArrivalWait after the node's answer.
func (u *unitRun) finishOne(ctx context.Context, s tenant.RetrieveStudy) error {
	cfg := u.r.cfg
	archived, err := u.archivedOf(ctx, s.Unit)
	if err != nil {
		return err
	}
	a := tenant.RetrieveArrival{JobID: u.job.Job.ID, Unit: s.Unit, QuarantinedByReason: map[tenant.QuarantineReason]int64{}}
	// Past MaxArriving after the node answered, a reception that has not
	// ended is counted as it stands, so a reception held open (a sender
	// that never stops, a pipeline stuck) never holds the job for ever.
	overdue := !s.Answered.IsZero() && u.r.now().Sub(s.Answered) > cfg.MaxArriving
	stillOpen := false
	err = u.receptions(ctx, s, archived, func(rc tenant.Reception) error {
		if !rc.State.Ended() {
			if !overdue {
				return errStillArriving
			}
			stillOpen = true
		}
		a.Receptions++
		a.Received += rc.Counts.FilesReceived
		a.Archived += rc.Counts.FilesArchived
		a.Duplicate += rc.Counts.FilesDuplicate
		a.Quarantined += rc.Counts.FilesQuarantined
		if a.PatientLabel == "" && rc.PatientLabel != "" {
			a.PatientLabel, a.StudyLabel = rc.PatientLabel, rc.StudyLabel
		}
		if rc.Counts.FilesQuarantined > 0 {
			return u.quarantined(ctx, rc.ID, a.QuarantinedByReason)
		}
		return nil
	})
	switch {
	case errors.Is(err, errStillArriving):
		return nil
	case err != nil:
		return err
	}
	if a.Dropped, err = u.dropped(ctx, s, archived); err != nil {
		return err
	}
	if a.Receptions == 0 && s.NodeCompleted+s.NodeWarning > a.Dropped && u.r.now().Sub(s.Answered) < cfg.ArrivalWait {
		return nil
	}
	if a.Receptions > 0 {
		a.ArchivedStudyUID = archived
	}
	switch {
	case u.job.Verify && (u.noVerify || u.client == nil):
		a.Detail, a.Differs = tenant.RetrieveDetailVerifyFailed, true
	case u.job.Verify:
		missing, notListed, verr := u.verify(ctx, s)
		if verr != nil {
			if ctx.Err() != nil {
				return nil
			}
			u.r.log.Info("retrieve: a study's instances could not be asked of the node", "job", u.job.Job.ID, "unit", s.Unit,
				"reason", fault.Message(remote.AsFault(verr)))
			a.Detail = tenant.RetrieveDetailVerifyFailed
			a.Differs = true
		}
		a.Missing, a.MissingNotListed = missingBut(missing, notListed, a.Dropped)
	}
	if stillOpen && a.Detail == "" {
		a.Detail = tenant.RetrieveDetailWaitedTooLong
	}
	if stillOpen {
		a.Differs = true
	}
	judge(s, &a)
	a.Now = u.r.now()
	return cfg.Store.FinishRetrieveStudy(ctx, a)
}

// judge says whether a study differs from what was expected, and why: the
// first of nothing arrived though the node sent files, fewer archived or
// found held than the node said the study holds, those a discard rule of the
// receiver dropped not missed among them, failures the node
// reported, files quarantined, and instances missing from the catalog.
func judge(s tenant.RetrieveStudy, a *tenant.RetrieveArrival) {
	reasons := []struct {
		holds  bool
		detail string
	}{
		{s.Detail != "", s.Detail},
		{a.Receptions == 0 && s.NodeCompleted+s.NodeWarning > a.Dropped, tenant.RetrieveDetailNothing},
		{s.Expected >= 0 && a.Archived+a.Duplicate+a.Dropped < s.Expected, tenant.RetrieveDetailFewer},
		{s.NodeFailed > 0 || s.NodeFailedUIDs > 0, tenant.RetrieveDetailNodeFailed},
		{a.Quarantined > 0, tenant.RetrieveDetailQuarantined},
		{len(a.Missing) > 0 || a.MissingNotListed > 0, tenant.RetrieveDetailMissing},
		{s.Foreign > 0, tenant.RetrieveDetailForeign},
	}
	for _, r := range reasons {
		if r.holds {
			a.Differs = true
			if a.Detail == "" {
				a.Detail = r.detail
			}
		}
	}
}

// missingBut returns the instances missing of a study of which a discard rule
// dropped that many files. Which instances were dropped is not kept, only how
// many: as many missing as were dropped, or fewer, are taken for those, and
// with more, all are listed, since nothing says which were lost.
func missingBut(missing []string, notListed, dropped int64) ([]string, int64) {
	if int64(len(missing))+notListed <= dropped {
		return nil, 0
	}
	return missing, notListed
}

// dropped returns how many files the receiver's discard rules dropped of the
// study since the node was last asked for it.
func (u *unitRun) dropped(ctx context.Context, s tenant.RetrieveStudy, archived string) (int64, error) {
	if archived == "" || s.Started.IsZero() {
		return 0, nil
	}
	hits, err := u.r.cfg.Store.StudyDiscards(ctx, u.job.Receiver, archived)
	if err != nil {
		return 0, err
	}
	n := -s.DroppedBefore
	for _, h := range hits {
		n += h.Files
	}
	return max(n, 0), nil
}

// receptions calls fn with each reception of the study at the job's
// receiver that took a file at or after its retrieve first began: one that
// opened since, and one already receiving then whose last file came after
// (a reception open for the study when the node's files came takes them);
// an error from fn stops the walk and is returned.
func (u *unitRun) receptions(ctx context.Context, s tenant.RetrieveStudy, archived string, fn func(tenant.Reception) error) error {
	if archived == "" || s.Started.IsZero() {
		return nil
	}
	filter := tenant.ReceptionFilter{Receiver: u.job.Receiver, StudyUID: archived}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		rcs, next, err := u.r.cfg.Store.ListReceptions(ctx, filter, page)
		if err != nil {
			return err
		}
		for _, rc := range rcs {
			if !takesFrom(rc, s.Started) {
				continue
			}
			if err := fn(rc); err != nil {
				return err
			}
		}
		if next == "" {
			return nil
		}
		page.Cursor = next
	}
}

// takesFrom reports whether a reception took files of a retrieve that first
// began at started: it opened since, or it was receiving then and its last
// file came after.
func takesFrom(rc tenant.Reception, started time.Time) bool {
	return !rc.Started.Before(started) || !rc.LastFile.Before(started)
}

// quarantined adds the quarantined files of a reception to counts by
// reason, released and rejected ones included: each was held when it
// arrived.
func (u *unitRun) quarantined(ctx context.Context, receptionID string, counts map[tenant.QuarantineReason]int64) error {
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		qs, next, err := u.r.cfg.Store.ListQuarantined(ctx, tenant.QuarantineFilter{ReceptionID: receptionID}, page)
		if err != nil {
			return err
		}
		for _, q := range qs {
			counts[q.Reason]++
		}
		if next == "" {
			return nil
		}
		page.Cursor = next
	}
}

// verify asks the node for the study's instances, series by series (an
// IMAGE query names its series, PS3.4 C.4.1.2.2), maps each SOP Instance
// UID to the UID the receiver archives it as, and answers, in order, those
// the catalog does not hold, at most tenant.MaxRetrieveMissing, and how
// many more there were. Only archived UIDs leave this function.
func (u *unitRun) verify(ctx context.Context, s tenant.RetrieveStudy) ([]string, int64, error) {
	cfg := u.r.cfg
	original := u.originals[s.Unit]
	var seriesUID []string
	if _, err := u.client.Find(ctx, remote.SeriesOfStudy(original), maxVerifyInstances, func(m remote.Match) error {
		// A series UID that is not one is left out: it would name nothing
		// in an IMAGE query, and is no instance the catalog could hold.
		if v := m.Value(0x0020000E); uid.Valid(v) && !slices.Contains(seriesUID, v) {
			seriesUID = append(seriesUID, v)
		}
		return nil
	}); err != nil {
		return nil, 0, err
	}
	var archived []string
	for _, se := range seriesUID {
		req := remote.InstancesOfSeries(original, se)
		var mapErr error
		if _, err := u.client.Find(ctx, req, maxVerifyInstances, func(m remote.Match) error {
			inst := m.Value(0x00080018)
			if !uid.Valid(inst) {
				return nil
			}
			a, err := cfg.ArchivedUID(ctx, u.job.Receiver, inst)
			if err != nil {
				mapErr = err
				return err
			}
			archived = append(archived, a)
			return nil
		}); err != nil {
			if mapErr != nil {
				return nil, 0, mapErr
			}
			return nil, 0, err
		}
	}
	var missing []string
	var notListed int64
	for start := 0; start < len(archived); start += tenant.MaxTransferFound {
		batch := archived[start:min(start+tenant.MaxTransferFound, len(archived))]
		held, err := cfg.Store.FindTransferred(ctx, batch)
		if err != nil {
			return nil, 0, err
		}
		for _, uid := range batch {
			if _, ok := held[uid]; ok {
				continue
			}
			if len(missing) < tenant.MaxRetrieveMissing {
				missing = append(missing, uid)
			} else {
				notListed++
			}
		}
	}
	slices.Sort(missing)
	return missing, notListed, nil
}
