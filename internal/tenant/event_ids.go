// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"encoding/json"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// The ids an event carries beside the labels of the rows it names. An event
// is made where the change is made, from the labels that code holds; the
// store gives it the ids of those rows in the transaction that writes it
// (FillEventIDs), read from the catalog then, so every event names its rows
// by the ids a platform keeps, whatever later corrections do to the labels.

// RowLookup reads, in the transaction that writes an event, the ids of the
// rows of the catalog in use the event names: never a row a delete hid or a
// merge absorbed, whose labels another row may hold since. The events of a
// correction take their ids from the correction itself (Correction.TargetIDs)
// and read nothing.
type RowLookup interface {
	// Live answers the ids of the row the catalog holds now under the
	// labels p (a patient's alone, a study's with its patient's, or all
	// three for a series), to p's depth, and false when it holds none.
	Live(p label.Path) (CatalogIDs, bool, error)
	// OfReception answers the ids of the study the catalog holds now for
	// the reception's study, found by its Study Instance UID, and its
	// patient's; false when the study has no study yet.
	OfReception(id string) (CatalogIDs, bool, error)
}

// validateEventIDs returns an Invalid error unless each id given is one of
// its level: a patient's, a study's, a series', then more patients'.
func validateEventIDs(patient, study, series string, patients ...string) error {
	levels := [][2]string{{"patient", patient}, {"study", study}, {"series", series}}
	for _, s := range patients {
		levels = append(levels, [2]string{"patient", s})
	}
	for _, x := range levels {
		if x[1] != "" {
			if err := ValidateCatalogID(x[0], x[1]); err != nil {
				return err
			}
		}
	}
	return nil
}

// NamesCatalogRows reports whether events of type t name rows of the
// catalog by labels alone, which FillEventIDs gives ids: not a correction's
// events, which carry the ids the correction recorded.
func NamesCatalogRows(t EventType) bool {
	switch t {
	case EventReceptionStep, EventStudySettled, EventRetentionDue, EventMPPSInProgress, EventMPPSCompleted, EventMPPSDiscontinued,
		EventMPPSExpired, EventStudyCompleted, EventFramesAdded, EventScrubFinding:
		return true
	}
	return false
}

// FillEventIDs returns r with the ids of the rows it names, as look finds
// them in the catalog in use now, beside their labels: an event of a type
// that names none, or whose rows the catalog does not hold, is answered as
// it is. A reception's event names the study of its own study, found by
// the study's UID, never another study's under the same labels; and its
// patient's id alone while the study has no study yet.
func FillEventIDs(r EventRecord, look RowLookup) (EventRecord, error) {
	if !NamesCatalogRows(r.typ) {
		return r, nil
	}
	p, ok := DecodeEvent(r.typ, r.payload)
	if !ok || p == nil {
		return r, nil
	}
	// live answers the ids under the labels, those of the patient alone when
	// the study or series is not held under them.
	live := func(q label.Path) (CatalogIDs, error) {
		if q.Patient == "" || (q.Series != "" && q.Study == "") {
			return CatalogIDs{}, nil
		}
		ids, found, err := look.Live(q)
		if err != nil || found || q.Study == "" {
			return ids, err
		}
		ids, found, err = look.Live(label.Path{Patient: q.Patient})
		if !found {
			ids = CatalogIDs{}
		}
		return CatalogIDs{Patient: ids.Patient}, err
	}
	reception := func(id, patient string) (CatalogIDs, error) {
		ids, found, err := look.OfReception(id)
		if err != nil || found {
			return ids, err
		}
		return live(label.Path{Patient: patient})
	}
	var ids CatalogIDs
	var err error
	switch e := p.(type) {
	case *ReceptionStepReached:
		ids, err = reception(e.Reception, e.PatientLabel)
		e.PatientID, e.StudyID = ids.Patient, ids.Study
	case *StudySettled:
		ids, err = reception(e.Reception, e.PatientLabel)
		e.PatientID, e.StudyID = ids.Patient, ids.Study
	case *RetentionDue:
		ids, err = live(label.Path{Patient: e.PatientLabel, Study: e.StudyLabel})
		e.PatientID, e.StudyID = ids.Patient, ids.Study
	case *MPPSInProgressEvent:
		ids, err = live(label.Path{Patient: e.PatientLabel, Study: e.StudyLabel})
		e.PatientID, e.StudyID = ids.Patient, ids.Study
	case *MPPSCompletedEvent:
		ids, err = live(label.Path{Patient: e.PatientLabel, Study: e.StudyLabel})
		e.PatientID, e.StudyID = ids.Patient, ids.Study
	case *MPPSDiscontinuedEvent:
		ids, err = live(label.Path{Patient: e.PatientLabel, Study: e.StudyLabel})
		e.PatientID, e.StudyID = ids.Patient, ids.Study
	case *MPPSExpiredEvent:
		ids, err = live(label.Path{Patient: e.PatientLabel, Study: e.StudyLabel})
		e.PatientID, e.StudyID = ids.Patient, ids.Study
	case *StudyCompleted:
		ids, err = live(label.Path{Patient: e.PatientLabel, Study: e.StudyLabel})
		e.PatientID, e.StudyID = ids.Patient, ids.Study
	case *FramesAdded:
		ids, err = live(label.Path{Patient: e.PatientLabel, Study: e.StudyLabel, Series: e.SeriesLabel})
		e.PatientID, e.StudyID, e.SeriesID = ids.Patient, ids.Study, ids.Series
	case *ScrubFindingChanged:
		ids, err = live(label.Path{Patient: e.PatientLabel, Study: e.StudyLabel, Series: e.SeriesLabel})
		e.PatientID, e.StudyID, e.SeriesID = ids.Patient, ids.Study, ids.Series
	default:
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if err := p.validate(); err != nil {
		return r, err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return r, fault.Wrap(fault.Internal, err, "an event's payload cannot be written")
	}
	r.payload = string(b)
	return r, nil
}
