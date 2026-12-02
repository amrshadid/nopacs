package tenant

import "github.com/amrshadid/nopacs/internal/core/label"

// EventRetentionDue is a session becoming due under a retention rule
// (RetentionDue): written once for a session under a rule, by the store's
// NoteRetentionDue, which the hourly check of retention's clock calls.
const EventRetentionDue EventType = "retention_due"

// MaxRetentionDueNotes bounds the events one NoteRetentionDue writes, so
// one transaction stays short however many sessions a rule made due at once;
// the rest are written by the next calls.
const MaxRetentionDueNotes = 1000

// RetentionDue is a session becoming due under a rule, the contract's
// message of that name: the session's labels and the rule's name only,
// never its Study Instance UID or a date read from a file.
type RetentionDue struct {
	// SubjectLabel and SessionLabel name the session.
	SubjectLabel string `json:"subject_label"`
	// SessionLabel is the session's label.
	SessionLabel string `json:"session_label"`
	// SubjectID and SessionID are the ids of the subject and the session
	// the labels name, empty when the catalog holds none when the event is
	// written (the store fills them, FillEventIDs).
	SubjectID string `json:"subject_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	// Rule names the rule it became due under.
	Rule string `json:"rule"`
}

// EventType implements EventPayload.
func (*RetentionDue) EventType() EventType { return EventRetentionDue }

// validate implements EventPayload.
func (p *RetentionDue) validate() error {
	if err := validateEventIDs(p.SubjectID, p.SessionID, ""); err != nil {
		return err
	}
	if !label.Valid(p.SubjectLabel) || !label.Valid(p.SessionLabel) {
		return invalid("a session due under a rule is named by labels that pass the label rule")
	}
	return ValidateName("rule", p.Rule)
}
