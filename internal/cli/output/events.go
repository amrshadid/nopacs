// SPDX-License-Identifier: Apache-2.0

package output

import (
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// The lines below say in words what an event of a feed reports. The command
// that follows a feed and the interactive program's live screens print the
// same line for the same event, so they are written once, here. An event
// names the archive's own identifiers, labels, codes and counts, never a
// value read from a file, and so does each line; none is cleaned, as the
// other words of this package are not.

// spacedWord writes an enum value as words: its name without the prefix, in
// lowercase, its underscores as spaces, so COMMITMENT_OUTCOME_PARTLY_FAILED
// is "partly failed".
func spacedWord(name, prefix string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(name, prefix)), "_", " ")
}

// ReceptionProgressLine says a reception's counts while it receives or
// archives on one line: "reception rc-1 scanner1 #1: 812 received, 790
// archived, 2 quarantined (receiving)", the duplicates named only when
// there are some.
func ReceptionProgressLine(r *v1.ReceptionProgressed) string {
	c := r.GetCounts()
	line := fmt.Sprintf("reception %s %s #%d: %d received, %d archived", r.GetReception(), r.GetReceiver(), r.GetArrival(),
		c.GetFilesReceived(), c.GetFilesArchived())
	if c.GetFilesDuplicate() > 0 {
		line += fmt.Sprintf(", %d duplicate", c.GetFilesDuplicate())
	}
	return line + fmt.Sprintf(", %d quarantined (%s)", c.GetFilesQuarantined(), ReceptionStep(r.GetStep()))
}

// EventSummary says in words what any event of a tenant's feed or of the
// installation's reports; "" for an event of a type this version does not
// word, which each caller says in its own words.
func EventSummary(e *v1.Event) string { return EventSummaryIn(e, time.Local) }

// EventSummaryIn is EventSummary with the times in it written in loc.
func EventSummaryIn(e *v1.Event, loc *time.Location) string {
	switch p := e.GetPayload().(type) {
	case *v1.Event_AssociationFailed:
		f := p.AssociationFailed
		where := "receiver " + f.GetReceiver()
		if f.GetPort() != 0 {
			where = fmt.Sprintf("port %d, for none of the receivers that share it,", f.GetPort())
		}
		line := fmt.Sprintf("%s refused %d association(s): %s", where, f.GetCount(), spacedWord(f.GetFailure().String(), "ASSOCIATION_FAILURE_"))
		if c := f.GetSopClasses(); len(c) > 0 {
			line += ", it proposed " + Clean(strings.Join(c, ", "))
		}
		return line
	case *v1.Event_ReceptionStep:
		r := p.ReceptionStep
		line := fmt.Sprintf("reception %s of receiver %s (%s/%s) is %s", r.GetReception(), r.GetReceiver(), r.GetPatientLabel(), r.GetStudyLabel(),
			ReceptionStep(r.GetStep()))
		if n := r.GetSeriesDefaced(); n > 0 {
			line += fmt.Sprintf(", %d series defaced", n)
		}
		return line
	case *v1.Event_ReceptionProgress:
		return ReceptionProgressLine(p.ReceptionProgress)
	case *v1.Event_FileQuarantined:
		q := p.FileQuarantined
		return fmt.Sprintf("file %s of reception %s held: %s", q.GetFile(), q.GetReception(), QuarantineReason(q.GetReason()))
	case *v1.Event_FilesDropped:
		f := p.FilesDropped
		return fmt.Sprintf("rule %s@%d/%s dropped %d files of %d studies (%s): %s", f.GetReceiver(), f.GetRuleSet(), f.GetRule(), f.GetFiles(),
			f.GetStudies(), Human(f.GetBytes()), Clean(f.GetReason()))
	case *v1.Event_QuarantineDecided:
		q := p.QuarantineDecided
		return fmt.Sprintf("held file %s is %s", q.GetFile(), QuarantineState(q.GetState()))
	case *v1.Event_ReceiverHealth:
		return "receiver " + p.ReceiverHealth.GetReceiver() + " is " + ReceiverHealth(p.ReceiverHealth.GetHealth())
	case *v1.Event_StorageSpace:
		s := p.StorageSpace
		if s.GetCountsWithheld() {
			return fmt.Sprintf("storage %s is %s: its use withheld", s.GetStorage(), spacedWord(s.GetState().String(), "STORAGE_SPACE_STATE_"))
		}
		return fmt.Sprintf("storage %s is %s: %s used, %s free", s.GetStorage(), spacedWord(s.GetState().String(), "STORAGE_SPACE_STATE_"),
			Human(s.GetUsedBytes()), Human(s.GetFreeBytes()))
	case *v1.Event_FramesAdded:
		f := p.FramesAdded
		return fmt.Sprintf("frames of %s/%s/%s: %d instances", f.GetPatientLabel(), f.GetStudyLabel(), f.GetSeriesLabel(), f.GetInstances())
	case *v1.Event_JobStep:
		j := p.JobStep
		line := "job " + j.GetJob() + " is " + JobState(j.GetState()) + ": " + JobProgress(j.GetCounts())
		if j.GetReason() != "" {
			line += " (" + j.GetReason() + ")"
		}
		return line
	case *v1.Event_JobProgress:
		return "job " + p.JobProgress.GetJob() + ": " + JobProgress(p.JobProgress.GetCounts())
	case *v1.Event_SenderHealth:
		return "sender " + p.SenderHealth.GetSender() + " is " + SenderHealth(p.SenderHealth.GetHealth())
	case *v1.Event_TopicsChanged:
		return topicsChangedText(p.TopicsChanged)
	case *v1.Event_StudySettled:
		s := p.StudySettled
		quarantined := 0
		for _, q := range s.GetSummary().GetQuarantined() {
			quarantined += int(q.GetFiles())
		}
		line := fmt.Sprintf("arrival %d of %s/%s ended %s: %d series, %d files archived, %d quarantined", s.GetArrival(), s.GetPatientLabel(), s.GetStudyLabel(),
			ReceptionStep(s.GetEnd()), len(s.GetSummary().GetSeries()), s.GetCounts().GetFilesArchived(), quarantined)
		if s.GetFirstArrival() {
			line += " (the first)"
		}
		return line
	case *v1.Event_QrRefused:
		q := p.QrRefused
		return fmt.Sprintf("receiver %s refused %s from %s@%s: %s (%d)", q.GetReceiver(), spacedWord(q.GetOperation().String(), "QR_OPERATION_"),
			q.GetCaller().GetCallingAeTitle(), q.GetCaller().GetAddress(), spacedWord(q.GetRefusal().String(), "QR_REFUSAL_"), q.GetCount())
	case *v1.Event_WebhookHealth:
		h := p.WebhookHealth
		line := "webhook " + h.GetWebhook() + " is " + spacedWord(h.GetState().String(), "WEBHOOK_STATE_")
		if h.GetReason() != v1.WebhookReason_WEBHOOK_REASON_UNSPECIFIED {
			line += " (" + spacedWord(h.GetReason().String(), "WEBHOOK_REASON_") + ")"
		}
		if h.GetConsecutiveFailures() > 0 {
			line += fmt.Sprintf(" after %d failures in a row", h.GetConsecutiveFailures())
		}
		return line
	case *v1.Event_RetentionDue:
		d := p.RetentionDue
		return fmt.Sprintf("study %s/%s is due under retention rule %s", d.GetPatientLabel(), d.GetStudyLabel(), d.GetRule())
	}
	if line := CommitmentEventLine(e); line != "" {
		return line
	}
	if line := WorklistEventLine(e); line != "" {
		return line
	}
	if line := PreparedEventLine(e); line != "" {
		return line
	}
	return InstallationEventLineIn(e, loc)
}

// PreparedEventLine describes an event of a prepared patient or study in a
// line, by its labels and id; "" for an event of another type.
func PreparedEventLine(e *v1.Event) string {
	of := func(did string, r *v1.PreparedRecordChanged) string {
		if r.GetStudyId() == "" {
			return "prepared patient " + r.GetPatientLabel() + " (" + r.GetPatientId() + ") " + did
		}
		label := r.GetPatientLabel() + "/" + r.GetStudyLabel()
		if r.GetStudyLabel() == "" {
			label = r.GetPatientLabel() + ", its label not given,"
		}
		return "prepared study " + label + " (" + r.GetStudyId() + ") " + did
	}
	switch p := e.GetPayload().(type) {
	case *v1.Event_StudyPrepared:
		return of("made: it waits for its files", p.StudyPrepared)
	case *v1.Event_PreparedChanged:
		return of("changed", p.PreparedChanged)
	case *v1.Event_StudyFilled:
		return of("filled: its first files are archived", p.StudyFilled)
	case *v1.Event_PreparedExpired:
		return of("ended ("+spacedWord(p.PreparedExpired.GetCause().String(), "PREPARED_CAUSE_")+")", p.PreparedExpired)
	case *v1.Event_PreparedRemoved:
		return of("removed", p.PreparedRemoved)
	}
	return ""
}

// StepStatus is a worklist step's status in words: "in progress".
func StepStatus(s v1.WorklistStepStatus) string {
	return spacedWord(s.String(), "WORKLIST_STEP_STATUS_")
}

// Stations lists a step's scheduled stations, "no station" for none. The
// titles are cleaned: they are what a platform wrote.
func Stations(list []string) string {
	if len(list) == 0 {
		return "no station"
	}
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = Clean(s)
	}
	return strings.Join(out, ", ")
}

// WorklistEventLine describes an event of the worklist or the MPPS (PS3.4
// Annexes K and F) in a line; "" for an event of another type. It names ids,
// labels, codes and counts, as the events carry nothing more.
func WorklistEventLine(e *v1.Event) string {
	step := func(verb string, s *v1.WorklistStepChanged) string {
		return fmt.Sprintf("worklist step %s %s: %s, %s on %s", s.GetStep(), verb, StepStatus(s.GetStatus()), s.GetModality(), Stations(s.GetStations()))
	}
	mpps := func(verb string, m *v1.MppsChanged) string {
		line := fmt.Sprintf("receiver %s: MPPS %s %s from %s@%s, %d instances in %d series", m.GetReceiver(), m.GetMpps(), verb,
			m.GetCaller().GetCallingAeTitle(), m.GetCaller().GetAddress(), m.GetInstances(), m.GetSeries())
		if m.GetStudyLabel() != "" {
			line += ", study " + m.GetPatientLabel() + "/" + m.GetStudyLabel()
		}
		if m.GetReasonCode() != "" {
			line += ", reason " + m.GetReasonCode()
		}
		if m.GetIncorrectWorklistEntry() {
			line += " (incorrect worklist entry selected)"
		}
		return line
	}
	switch p := e.GetPayload().(type) {
	case *v1.Event_WorklistStepCreated:
		return step("made", p.WorklistStepCreated)
	case *v1.Event_WorklistStepUpdated:
		return step("changed", p.WorklistStepUpdated)
	case *v1.Event_WorklistStepCanceled:
		return step("canceled", p.WorklistStepCanceled)
	case *v1.Event_WorklistStepRemoved:
		r := p.WorklistStepRemoved
		return fmt.Sprintf("worklist step %s removed (%s), %s", r.GetStep(), spacedWord(r.GetReason().String(), "WORKLIST_REMOVAL_"), StepStatus(r.GetStatus()))
	case *v1.Event_WorklistRefused:
		r := p.WorklistRefused
		return fmt.Sprintf("receiver %s refused %d worklist attempts from %s@%s (%s): %s", r.GetReceiver(), r.GetCount(),
			r.GetCaller().GetCallingAeTitle(), r.GetCaller().GetAddress(), spacedWord(r.GetOperation().String(), "WORKLIST_OPERATION_"),
			spacedWord(r.GetRefusal().String(), "WORKLIST_REFUSAL_"))
	case *v1.Event_MppsInProgress:
		return mpps("in progress", p.MppsInProgress)
	case *v1.Event_MppsCompleted:
		return mpps("completed", p.MppsCompleted)
	case *v1.Event_MppsDiscontinued:
		return mpps("discontinued", p.MppsDiscontinued)
	case *v1.Event_MppsExpired:
		return mpps("expired at its keep time", p.MppsExpired)
	case *v1.Event_StudyCompleted:
		s := p.StudyCompleted
		line := fmt.Sprintf("study %s/%s complete by MPPS %s of receiver %s: %d of %d archived, %d quarantined", s.GetPatientLabel(),
			s.GetStudyLabel(), s.GetMpps(), s.GetReceiver(), s.GetArchived(), s.GetExpected(),
			s.GetExpected()-s.GetArchived()-s.GetMissing()-s.GetDropped())
		if n := s.GetDropped(); n > 0 {
			line += fmt.Sprintf(", %d dropped by a discard rule", n)
		}
		return line
	}
	return ""
}

// CommitmentEventLine describes a storage commitment's event (PS3.4 Annex J)
// in a line; "" for an event of another type.
func CommitmentEventLine(e *v1.Event) string {
	switch p := e.GetPayload().(type) {
	case *v1.Event_CommitmentRequested:
		c := p.CommitmentRequested
		to := "on the association"
		if c.GetSender() != "" {
			to = "to " + c.GetSender()
		}
		return fmt.Sprintf("receiver %s took commitment %s of %d instances from %s@%s, reported %s", c.GetReceiver(), c.GetCommitment(),
			c.GetInstances(), c.GetCaller().GetCallingAeTitle(), c.GetCaller().GetAddress(), to)
	case *v1.Event_CommitmentAnswered:
		c := p.CommitmentAnswered
		to := "on the association"
		if !c.GetOnAssociation() {
			to = "to " + c.GetSender()
		}
		return fmt.Sprintf("commitment %s of receiver %s %s %s: %d committed, %d failed", c.GetCommitment(), c.GetReceiver(),
			spacedWord(c.GetOutcome().String(), "COMMITMENT_OUTCOME_"), to, c.GetCommitted(), c.GetFailed())
	case *v1.Event_CommitmentRefused:
		c := p.CommitmentRefused
		return fmt.Sprintf("receiver %s refused a commitment request from %s@%s: %s", c.GetReceiver(), c.GetCaller().GetCallingAeTitle(),
			c.GetCaller().GetAddress(), spacedWord(c.GetRefusal().String(), "COMMITMENT_REFUSAL_"))
	}
	return ""
}

// InstallationEventLine says in words what an event of the installation's
// feed reports, or a tenant's change of configuration; "" for any other. Each
// names ids, the acting key and the audit entry, never a key's value.
func InstallationEventLine(e *v1.Event) string { return InstallationEventLineIn(e, time.Local) }

// InstallationEventLineIn is InstallationEventLine with the times in it
// written in loc, as every time a person reads is.
func InstallationEventLineIn(e *v1.Event, loc *time.Location) string {
	by := func(actor, entry string) string {
		s := ""
		if actor != "" {
			s += " by key " + actor
		}
		if entry != "" {
			s += " (audit " + entry + ")"
		}
		return s
	}
	switch p := e.GetPayload().(type) {
	case *v1.Event_KeyChanged:
		k := p.KeyChanged
		line := "key " + k.GetKey() + " " + spacedWord(k.GetChange().String(), "KEY_CHANGE_")
		if k.GetSuccessor() != "" {
			line += " to " + k.GetSuccessor()
		}
		if k.GetUntil() != nil {
			line += " until " + Moment(k.GetUntil().AsTime(), loc)
		}
		if k.GetChange() == v1.KeyChange_KEY_CHANGE_REQUESTED {
			kind := ""
			if k.GetMasked() {
				kind = "masked "
			}
			line += fmt.Sprintf(" as %s%s on tenant %s, waiting for approval", kind, spacedWord(k.GetRole().String(), "ROLE_"), k.GetTenant())
		}
		return line + by(k.GetActorKey(), k.GetAuditEntry())
	case *v1.Event_GrantChanged:
		g := p.GrantChanged
		scope := "the installation"
		if g.GetTenant() != "" || g.GetTenantId() != "" {
			scope = "tenant " + g.GetTenant()
		}
		if g.GetChange() == v1.GrantChange_GRANT_CHANGE_REMOVED {
			return fmt.Sprintf("grant of key %s on %s removed (was %s)", g.GetKey(), scope, spacedWord(g.GetPreviousRole().String(), "ROLE_")) +
				by(g.GetActorKey(), g.GetAuditEntry())
		}
		return fmt.Sprintf("grant of key %s on %s set to %s", g.GetKey(), scope, spacedWord(g.GetRole().String(), "ROLE_")) +
			by(g.GetActorKey(), g.GetAuditEntry())
	case *v1.Event_TenantChanged:
		t := p.TenantChanged
		line := "tenant " + t.GetTenant() + " " + spacedWord(t.GetChange().String(), "TENANT_CHANGE_")
		if t.GetChange() == v1.TenantChange_TENANT_CHANGE_STATE_CHANGED {
			line += ": " + spacedWord(t.GetPreviousState().String(), "TENANT_STATE_") + " to " + spacedWord(t.GetState().String(), "TENANT_STATE_")
		}
		return line + by(t.GetActorKey(), t.GetAuditEntry())
	case *v1.Event_BackupEnded:
		b := p.BackupEnded
		line := "backup " + b.GetRun() + " " + spacedWord(b.GetState().String(), "BACKUP_RUN_STATE_")
		if b.GetState() == v1.BackupRunState_BACKUP_RUN_STATE_WHOLE {
			return line + ", " + Bytes(b.GetSizeBytes())
		}
		return line + ": " + Clean(b.GetReason())
	case *v1.Event_ConfigChanged:
		c := p.ConfigChanged
		where := "the installation"
		if e.GetTenant() != "" {
			where = "tenant " + e.GetTenant()
		}
		line := spacedWord(c.GetKind().String(), "CONFIG_KIND_")
		if c.GetName() != "" {
			line += " " + c.GetName()
		}
		line += " " + spacedWord(c.GetChange().String(), "CONFIG_CHANGE_") + " in " + where
		if len(c.GetFields()) > 0 {
			line += " (" + strings.Join(c.GetFields(), ", ") + ")"
		}
		return line + by(c.GetActorKey(), c.GetAuditEntry())
	}
	return generalText(e, loc)
}

// EventActor is the acting key and the audit entry an event of the
// installation's feed names, empty for an event that names neither.
func EventActor(e *v1.Event) (actorKey, auditEntry string) {
	switch p := e.GetPayload().(type) {
	case *v1.Event_KeyChanged:
		return p.KeyChanged.GetActorKey(), p.KeyChanged.GetAuditEntry()
	case *v1.Event_GrantChanged:
		return p.GrantChanged.GetActorKey(), p.GrantChanged.GetAuditEntry()
	case *v1.Event_TenantChanged:
		return p.TenantChanged.GetActorKey(), p.TenantChanged.GetAuditEntry()
	case *v1.Event_ConfigChanged:
		return p.ConfigChanged.GetActorKey(), p.ConfigChanged.GetAuditEntry()
	}
	return "", ""
}

// topicsChangedText says which topics a patient, study or series gained and
// lost.
func topicsChangedText(t *v1.TopicsChanged) string {
	labels := []string{t.GetPatientLabel()}
	for _, l := range []string{t.GetStudyLabel(), t.GetSeriesLabel()} {
		if l != "" {
			labels = append(labels, l)
		}
	}
	line := "topics of " + Clean(strings.Join(labels, "/"))
	if a := t.GetAdded(); len(a) > 0 {
		line += ", added: " + Clean(strings.Join(a, ", "))
	}
	if r := t.GetRemoved(); len(r) > 0 {
		line += ", removed: " + Clean(strings.Join(r, ", "))
	}
	return line
}

// generalText describes an event that has no line of its own above, from the
// contract: what it is, then each field that is set, "hold changed: hold h1,
// state placed, patient label pat-1". So an event added to the contract is
// told from the day it is there. A yes or no is told either way, since the
// change may be to no. The archive ids beside the labels are left out, as --json
// has them. A payload whose counts the server left out (counts_withheld)
// says so once at its end; its cleared numbers, 0, are left out as every
// field not set is. "" for an event with no payload this program knows.
func generalText(e *v1.Event, loc *time.Location) string {
	m := e.ProtoReflect()
	f := m.WhichOneof(m.Descriptor().Oneofs().ByName("payload"))
	if f == nil {
		return ""
	}
	var parts []string
	payload := m.Get(f).Message()
	fields := payload.Descriptor().Fields()
	withheld := fields.ByName("counts_withheld")
	isWithheld := withheld != nil && payload.Get(withheld).Bool()
	for i := range fields.Len() {
		fd := fields.Get(i)
		name := string(fd.Name())
		if opts, _ := fd.Options().(*descriptorpb.FieldOptions); opts.GetDebugRedact() || besideLabel[name] || (!payload.Has(fd) && fd.Kind() != protoreflect.BoolKind) {
			continue
		}
		if fd == withheld {
			continue
		}
		if text := fieldText(fd, payload.Get(fd), loc); text != "" {
			parts = append(parts, strings.ReplaceAll(name, "_", " ")+" "+text)
		}
	}
	if isWithheld {
		parts = append(parts, "counts withheld")
	}
	line := strings.ReplaceAll(string(f.Name()), "_", " ")
	if len(parts) > 0 {
		line += ": " + strings.Join(parts, ", ")
	}
	return line
}

// besideLabel are the archive ids an event carries beside the labels of the
// same rows.
var besideLabel = map[string]bool{"patient_id": true, "study_id": true, "series_id": true, "from_patient_id": true, "to_patient_id": true}

// fieldText is a field's value as words, "" for one a line has no room for (a
// map, or a message but for a time or a duration).
func fieldText(fd protoreflect.FieldDescriptor, v protoreflect.Value, loc *time.Location) string {
	if fd.IsMap() {
		return ""
	}
	if fd.IsList() {
		var all []string
		for i := range v.List().Len() {
			if s := valueText(fd, v.List().Get(i), loc); s != "" {
				all = append(all, s)
			}
		}
		return strings.Join(all, " ")
	}
	return valueText(fd, v, loc)
}

// valueText is one value as words.
func valueText(fd protoreflect.FieldDescriptor, v protoreflect.Value, loc *time.Location) string {
	switch fd.Kind() {
	case protoreflect.EnumKind:
		values := fd.Enum().Values()
		if ev := values.ByNumber(v.Enum()); ev != nil {
			return spacedWord(string(ev.Name()), strings.TrimSuffix(string(values.Get(0).Name()), "UNSPECIFIED"))
		}
		return "unknown"
	case protoreflect.BoolKind:
		if v.Bool() {
			return "yes"
		}
		return "no"
	case protoreflect.MessageKind, protoreflect.GroupKind:
		switch m := v.Message().Interface().(type) {
		case *timestamppb.Timestamp:
			return Moment(m.AsTime(), loc)
		case *durationpb.Duration:
			return Span(m.AsDuration())
		}
		return ""
	}
	if fd.Kind() == protoreflect.Int64Kind && strings.Contains(string(fd.Name()), "bytes") {
		return Human(v.Int())
	}
	return Clean(v.String())
}
