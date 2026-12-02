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
	// labels p (a subject's alone, a session's with its subject's, or all
	// three for a scan), to p's depth, and false when it holds none.
	Live(p label.Path) (CatalogIDs, bool, error)
	// OfReception answers the ids of the session the catalog holds now for
	// the reception's study, found by its Study Instance UID, and its
	// subject's; false when the study has no session yet.
	OfReception(id string) (CatalogIDs, bool, error)
}

// validateEventIDs returns an Invalid error unless each id given is one of
// its level: a subject's, a session's, a scan's, then more subjects'.
func validateEventIDs(subject, session, scan string, subjects ...string) error {
	levels := [][2]string{{"subject", subject}, {"session", session}, {"scan", scan}}
	for _, s := range subjects {
		levels = append(levels, [2]string{"subject", s})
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
	case EventReceptionStep, EventSessionSettled, EventRetentionDue, EventMPPSInProgress, EventMPPSCompleted, EventMPPSDiscontinued,
		EventSessionCompleted, EventFramesAdded, EventScrubFinding:
		return true
	}
	return false
}

// FillEventIDs returns r with the ids of the rows it names, as look finds
// them in the catalog in use now, beside their labels: an event of a type
// that names none, or whose rows the catalog does not hold, is answered as
// it is. A reception's event names the session of its own study, found by
// the study's UID, never another study's under the same labels; and its
// subject's id alone while the study has no session yet.
func FillEventIDs(r EventRecord, look RowLookup) (EventRecord, error) {
	if !NamesCatalogRows(r.typ) {
		return r, nil
	}
	p, ok := DecodeEvent(r.typ, r.payload)
	if !ok || p == nil {
		return r, nil
	}
	// live answers the ids under the labels, those of the subject alone when
	// the session or scan is not held under them.
	live := func(q label.Path) (CatalogIDs, error) {
		if q.Subject == "" || (q.Scan != "" && q.Session == "") {
			return CatalogIDs{}, nil
		}
		ids, found, err := look.Live(q)
		if err != nil || found || q.Session == "" {
			return ids, err
		}
		ids, found, err = look.Live(label.Path{Subject: q.Subject})
		if !found {
			ids = CatalogIDs{}
		}
		return CatalogIDs{Subject: ids.Subject}, err
	}
	reception := func(id, subject string) (CatalogIDs, error) {
		ids, found, err := look.OfReception(id)
		if err != nil || found {
			return ids, err
		}
		return live(label.Path{Subject: subject})
	}
	var ids CatalogIDs
	var err error
	switch e := p.(type) {
	case *ReceptionStepReached:
		ids, err = reception(e.Reception, e.SubjectLabel)
		e.SubjectID, e.SessionID = ids.Subject, ids.Session
	case *SessionSettled:
		ids, err = reception(e.Reception, e.SubjectLabel)
		e.SubjectID, e.SessionID = ids.Subject, ids.Session
	case *RetentionDue:
		ids, err = live(label.Path{Subject: e.SubjectLabel, Session: e.SessionLabel})
		e.SubjectID, e.SessionID = ids.Subject, ids.Session
	case *MPPSInProgressEvent:
		ids, err = live(label.Path{Subject: e.SubjectLabel, Session: e.SessionLabel})
		e.SubjectID, e.SessionID = ids.Subject, ids.Session
	case *MPPSCompletedEvent:
		ids, err = live(label.Path{Subject: e.SubjectLabel, Session: e.SessionLabel})
		e.SubjectID, e.SessionID = ids.Subject, ids.Session
	case *MPPSDiscontinuedEvent:
		ids, err = live(label.Path{Subject: e.SubjectLabel, Session: e.SessionLabel})
		e.SubjectID, e.SessionID = ids.Subject, ids.Session
	case *SessionCompleted:
		ids, err = live(label.Path{Subject: e.SubjectLabel, Session: e.SessionLabel})
		e.SubjectID, e.SessionID = ids.Subject, ids.Session
	case *FramesAdded:
		ids, err = live(label.Path{Subject: e.SubjectLabel, Session: e.SessionLabel, Scan: e.ScanLabel})
		e.SubjectID, e.SessionID, e.ScanID = ids.Subject, ids.Session, ids.Scan
	case *ScrubFindingChanged:
		ids, err = live(label.Path{Subject: e.SubjectLabel, Session: e.SessionLabel, Scan: e.ScanLabel})
		e.SubjectID, e.SessionID, e.ScanID = ids.Subject, ids.Session, ids.Scan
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
