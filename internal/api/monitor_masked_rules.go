// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// maskedRule is what a masked key's stream does with the events of one type.
type maskedRule int

// The rules. The zero value is the closed one: a type without a rule, one a
// later version wrote included, is never carried.
const (
	// maskedNever leaves the event out, whatever it names.
	maskedNever maskedRule = iota
	// maskedPlain carries the event as to anyone: it names no row of the
	// catalog, no reception and no job.
	maskedPlain
	// maskedJudged carries the event only when everything it names
	// (maskedNamesOf) is something the key may read.
	maskedJudged
	// maskedTotals carries the event, its totals of what the tenant holds
	// cleared and marked while the tenant's mask is off (withheldTotals):
	// they count what was archived as received too, which the key's
	// catalog reads withhold, as a status does (withholdStatusCounts).
	maskedTotals
)

// maskedRules is the rule of every event type.
var maskedRules = map[tenant.EventType]maskedRule{
	// What names a row of the catalog.
	tenant.EventTopicsChanged:    maskedJudged,
	tenant.EventFramesAdded:      maskedJudged,
	tenant.EventScrubFinding:     maskedJudged,
	tenant.EventCatalogChanged:   maskedJudged,
	tenant.EventStudyMoved:       maskedJudged,
	tenant.EventPatientMerged:    maskedJudged,
	tenant.EventRetentionDue:     maskedJudged,
	tenant.EventStudyCompleted:   maskedJudged,
	tenant.EventMPPSInProgress:   maskedJudged,
	tenant.EventMPPSCompleted:    maskedJudged,
	tenant.EventMPPSDiscontinued: maskedJudged,
	tenant.EventMPPSExpired:      maskedJudged,

	// What names a reception, or a file held of one; a step and a study
	// settled may name a row too.
	tenant.EventReceptionStep:     maskedJudged,
	tenant.EventReceptionProgress: maskedJudged,
	tenant.EventStudySettled:      maskedJudged,
	tenant.EventFileQuarantined:   maskedJudged,
	tenant.EventQuarantineDecided: maskedJudged,

	// What names a job.
	tenant.EventJobStep:     maskedJudged,
	tenant.EventJobProgress: maskedJudged,

	// A rejection's counts and labels cover rows the key may not see.
	tenant.EventRejectionReceived:  maskedNever,
	tenant.EventRejectionApplied:   maskedNever,
	tenant.EventRejectionIgnored:   maskedNever,
	tenant.EventRejectionWithdrawn: maskedNever,
	tenant.EventRejectionExpired:   maskedNever,

	// The files a rule dropped are of no row, and nothing in the event says
	// whether the receiver archives as received, whose counts such a key's
	// reads leave out: it reads them by GetRouteHits, which does.
	tenant.EventFilesDropped: maskedNever,

	// A hold names what it covers by labels alone, which cannot be judged.
	tenant.EventHoldChanged: maskedNever,

	// A masked key is refused the backups' methods, and their size says how
	// much the whole installation holds.
	tenant.EventBackupEnded: maskedNever,

	// The tenant's own state: names of its configuration, words and totals.
	tenant.EventAssociationFailed:     maskedPlain,
	tenant.EventReceiverHealth:        maskedPlain,
	tenant.EventSenderHealth:          maskedPlain,
	tenant.EventWebhookHealth:         maskedPlain,
	tenant.EventStorageSpace:          maskedTotals,
	tenant.EventStorageSwitched:       maskedTotals,
	tenant.EventReplicaBehind:         maskedTotals,
	tenant.EventQuarantineAging:       maskedPlain,
	tenant.EventRetentionClock:        maskedPlain,
	tenant.EventQuota:                 maskedTotals,
	tenant.EventSenderAllowIdentified: maskedPlain,
	tenant.EventCatalogRebuilt:        maskedTotals,
	tenant.EventQRRefused:             maskedPlain,
	tenant.EventWorklistRefused:       maskedPlain,
	tenant.EventCommitmentRefused:     maskedPlain,
	tenant.EventKeyChanged:            maskedPlain,
	tenant.EventGrantChanged:          maskedPlain,
	tenant.EventTenantChanged:         maskedPlain,
	tenant.EventConfigChanged:         maskedPlain,

	// What names a record of its own, by its id, with counts or words: a
	// storage commitment, a worklist step, a download package, a study
	// link. None says which rows the record is of.
	tenant.EventCommitmentRequested:  maskedTotals,
	tenant.EventCommitmentAnswered:   maskedTotals,
	tenant.EventWorklistStepCreated:  maskedPlain,
	tenant.EventWorklistStepUpdated:  maskedPlain,
	tenant.EventWorklistStepCanceled: maskedPlain,
	tenant.EventWorklistStepRemoved:  maskedPlain,
	tenant.EventDownloadReady:        maskedTotals,
	tenant.EventDownloadExpired:      maskedTotals,
	tenant.EventDownloadRevoked:      maskedTotals,
	tenant.EventDownloadGone:         maskedTotals,
	tenant.EventStudyLinkMade:        maskedPlain,
	tenant.EventStudyLinkRevoked:     maskedPlain,
	tenant.EventStudyLinkExpired:     maskedPlain,

	// A prepared study filled is judged by the archived study it is now.
	// One that waits is in no catalog, so nothing says how its files will be
	// archived, and its labels are another caller's words: the rest are never
	// carried. A masked key reads its own records by its calls.
	tenant.EventStudyFilled:     maskedJudged,
	tenant.EventStudyPrepared:   maskedNever,
	tenant.EventPreparedChanged: maskedNever,
	tenant.EventPreparedExpired: maskedNever,
	tenant.EventPreparedRemoved: maskedNever,
}

// maskedNames is what one judged event names that a masked key may be kept
// from.
type maskedNames struct {
	// hidden says the event cannot be carried whatever the catalog answers:
	// it names a row by no id, was of a receiver not known to de-identify
	// then, or could not be read back.
	hidden bool
	// rows are the stable ids of the rows it names, each of which the key
	// must see.
	rows []string
	// job is the id of the job it is of, empty for none.
	job string
}

// rowNamed names the row a path of labels places, to its level: by the id
// at that level. A row with no id there (an event written before rows had
// one, or of a row the catalog did not hold then), or no row at all, cannot
// be judged, so the event is hidden.
func rowNamed(patient, study, series string, ids tenant.CatalogIDs) maskedNames {
	id := ids.Patient
	switch {
	case series != "":
		id = ids.Series
	case study != "":
		id = ids.Study
	}
	if patient == "" || id == "" {
		return maskedNames{hidden: true}
	}
	return maskedNames{rows: []string{id}}
}

// allNamed names every row of ids, hidden when one has none.
func allNamed(ids ...string) maskedNames {
	for _, id := range ids {
		if id == "" {
			return maskedNames{hidden: true}
		}
	}
	return maskedNames{rows: ids}
}

// receptionNamed names what an event of a reception does: hidden unless the
// receiver de-identified when the event was written, and the study the
// reception is of, or its patient while it has no study. What the receiver did
// then does not say what it did when the reception's files came, so labels with
// no id are hidden too: the catalog holds no such row yet, which would say how
// it was archived, and the labels of files received as they were are made of
// their own values. One with no labels is of a reception not identified yet.
func receptionNamed(deidentified bool, patient, study string, ids tenant.CatalogIDs) maskedNames {
	switch {
	case !deidentified:
		return maskedNames{hidden: true}
	case patient == "" && study == "" && ids.Patient == "" && ids.Study == "":
		return maskedNames{}
	}
	return rowNamed(patient, study, "", ids)
}

// mppsNamed names the study an MPPS is of, or nothing while the catalog held
// none for it.
func mppsNamed(e tenant.MPPSEvent) maskedNames {
	if e.PatientLabel == "" && e.StudyLabel == "" && e.PatientID == "" && e.StudyID == "" {
		return maskedNames{}
	}
	return allNamed(e.StudyID)
}

// maskedNamesOf returns what an event's payload names. A payload it does not
// know, one that could not be read back included, is hidden.
func maskedNamesOf(p tenant.EventPayload) maskedNames {
	switch q := p.(type) {
	case *tenant.TopicsChanged:
		return rowNamed(q.PatientLabel, q.StudyLabel, q.SeriesLabel, tenant.CatalogIDs{Patient: q.PatientID, Study: q.StudyID, Series: q.SeriesID})
	case *tenant.FramesAdded:
		if q.Finished {
			// The end of the pass names no series.
			return maskedNames{}
		}
		return rowNamed(q.PatientLabel, q.StudyLabel, q.SeriesLabel, tenant.CatalogIDs{Patient: q.PatientID, Study: q.StudyID, Series: q.SeriesID})
	case *tenant.ScrubFindingChanged:
		return rowNamed(q.PatientLabel, q.StudyLabel, q.SeriesLabel, tenant.CatalogIDs{Patient: q.PatientID, Study: q.StudyID, Series: q.SeriesID})
	case *tenant.CatalogChanged:
		if q.Kind == record.KindMove {
			// It names the patient moved to by a label alone, which cannot
			// be judged; study_moved and patient_merged tell the same change
			// with every id.
			return maskedNames{hidden: true}
		}
		return rowNamed(q.PatientLabel, q.StudyLabel, q.SeriesLabel, tenant.CatalogIDs{Patient: q.PatientID, Study: q.StudyID, Series: q.SeriesID})
	case *tenant.StudyMoved:
		return allNamed(q.StudyID, q.FromPatientID, q.ToPatientID)
	case *tenant.PatientMerged:
		return allNamed(q.FromPatientID, q.ToPatientID)
	case *tenant.RetentionDue:
		return allNamed(q.StudyID)
	case *tenant.StudyCompleted:
		return allNamed(q.StudyID)
	case *tenant.PreparedRecordChanged:
		return allNamed(q.StudyID)
	case *tenant.MPPSInProgressEvent:
		return mppsNamed(q.MPPSEvent)
	case *tenant.MPPSCompletedEvent:
		return mppsNamed(q.MPPSEvent)
	case *tenant.MPPSDiscontinuedEvent:
		return mppsNamed(q.MPPSEvent)
	case *tenant.MPPSExpiredEvent:
		return mppsNamed(q.MPPSEvent)
	case *tenant.ReceptionStepReached:
		return receptionNamed(q.Deidentified, q.PatientLabel, q.StudyLabel, tenant.CatalogIDs{Patient: q.PatientID, Study: q.StudyID})
	case *tenant.StudySettled:
		return receptionNamed(q.Deidentified, q.PatientLabel, q.StudyLabel, tenant.CatalogIDs{Patient: q.PatientID, Study: q.StudyID})
	case *tenant.ReceptionProgressed:
		return maskedNames{hidden: !q.Deidentified}
	case *tenant.FileQuarantined:
		return maskedNames{hidden: !q.Deidentified}
	case *tenant.QuarantineDecided:
		return maskedNames{hidden: !q.Deidentified}
	case *tenant.JobStepReached:
		return maskedNames{job: q.Job, hidden: q.Job == ""}
	case *tenant.JobProgressed:
		return maskedNames{job: q.Job, hidden: q.Job == ""}
	}
	return maskedNames{hidden: true}
}

// maskedPayload returns p as a masked key is told it. A correction of a whole
// patient counts every study the patient holds, and a merge every study it
// took, those archived as received among them, whose existence a patient's own
// totals keep from the key: the counts are left out. A study the key sees holds
// nothing it may not. A pass that gives frames tables counts in its running
// totals every series it rewrote, those archived as received among them: a
// masked key is told each series' own count, which it sees, and no totals.
func maskedPayload(p tenant.EventPayload) tenant.EventPayload {
	switch q := p.(type) {
	case *tenant.FramesAdded:
		c := *q
		c.SeriesDone, c.InstancesDone = 0, 0
		return &c
	case *tenant.CatalogChanged:
		if q.StudyLabel == "" {
			c := *q
			c.Instances = 0
			return &c
		}
	case *tenant.PatientMerged:
		c := *q
		c.Studies, c.Series, c.Instances = 0, 0, 0
		return &c
	}
	return p
}
