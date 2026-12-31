// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// worklistValues returns the worklist block a request's DIMSE receiver
// gives (receiver.proto, ModalityWorklist), nil for none; the rules of the
// block as a whole are tenant.Receiver.Validate's.
func worklistValues(field string, wm *v1.ModalityWorklist) (*tenant.Worklist, error) {
	if wm == nil {
		return nil, nil
	}
	if len(wm.GetCallers()) > tenant.MaxCallerRules {
		return nil, invalid(field+".dimse.worklist.callers", "holds at most 256 rules")
	}
	w := &tenant.Worklist{Find: wm.GetFind(), MPPS: wm.GetMpps(), RequireTLS: wm.GetRequireTls()}
	for _, c := range wm.GetCallers() {
		if len(c.GetStations()) > tenant.MaxWorklistStations {
			return nil, invalid(field+".dimse.worklist.callers.stations", "names at most 64 stations")
		}
		r := c.GetRule()
		w.Callers = append(w.Callers, tenant.WorklistCaller{Rule: tenant.CallerRule{CallingAETitle: trimAE(r.GetCallingAeTitle()),
			AddressRange: r.GetAddressRange(), CertificateSHA256: r.GetCertificateSha256()}, Stations: c.GetStations()})
	}
	return w, nil
}

// worklistMessage returns a receiver's worklist block as the contract
// answers it; nil for none.
func worklistMessage(w *tenant.Worklist) *v1.ModalityWorklist {
	if w == nil {
		return nil
	}
	m := &v1.ModalityWorklist{Find: w.Find, Mpps: w.MPPS, RequireTls: w.RequireTLS}
	for _, c := range w.Callers {
		m.Callers = append(m.Callers, &v1.WorklistCaller{Rule: &v1.CallerRule{CallingAeTitle: c.Rule.CallingAETitle,
			AddressRange: c.Rule.AddressRange, CertificateSha256: c.Rule.CertificateSHA256}, Stations: c.Stations})
	}
	return m
}

// The audit details of a change of a worklist block.
const (
	detailWorklistCallersBefore = "worklist_callers_before"
	detailWorklistCallersAfter  = "worklist_callers_after"
)

// worklistLists returns the audit lists of a change of a worklist block:
// its callers before and after, each as TITLE@RANGE, its certificate as
// +sha256:..., and its stations after "=", joined by "|" since the
// stations of one caller are joined by ",".
func worklistLists(before, after *tenant.Worklist) []access.DetailList {
	callers := func(w *tenant.Worklist) []string {
		if w == nil {
			return nil
		}
		out := make([]string, 0, len(w.Callers))
		for _, c := range w.Callers {
			v := c.Rule.CallingAETitle + "@" + c.Rule.AddressRange
			if c.Rule.CertificateSHA256 != "" {
				v += "+sha256:" + c.Rule.CertificateSHA256
			}
			if len(c.Stations) > 0 {
				v += "=" + strings.Join(c.Stations, ",")
			}
			out = append(out, v)
		}
		return out
	}
	return []access.DetailList{
		{Key: detailWorklistCallersBefore, None: before == nil, Items: callers(before), Sep: "|"},
		{Key: detailWorklistCallersAfter, None: after == nil, Items: callers(after), Sep: "|"},
	}
}

// worklistEventMessage sets m's payload when p is the payload of an event of
// the worklist or the MPPS; it leaves m as it is otherwise.
func worklistEventMessage(m *v1.Event, p tenant.EventPayload) {
	caller := func(c tenant.GroupCaller) *v1.Caller {
		return &v1.Caller{CallingAeTitle: c.CallingAETitle, CalledAeTitle: c.CalledAETitle, Address: c.Address}
	}
	status := func(s tenant.WorklistStepStatus) v1.WorklistStepStatus {
		return v1.WorklistStepStatus(word("WORKLIST_STEP_STATUS_", string(s), v1.WorklistStepStatus_value))
	}
	mpps := func(e tenant.MPPSEvent) *v1.MppsChanged {
		return &v1.MppsChanged{Receiver: e.Receiver, Mpps: e.MPPS, Caller: caller(e.Caller), Modality: e.Modality, Step: e.Step,
			PatientLabel: e.PatientLabel, StudyLabel: e.StudyLabel, Instances: e.Instances, Series: e.Series, ReasonCode: e.ReasonCode,
			IncorrectWorklistEntry: e.IncorrectWorklistEntry, PatientId: e.PatientID, StudyId: e.StudyID}
	}
	switch p := p.(type) {
	case *tenant.WorklistStepChanged:
		c := &v1.WorklistStepChanged{Step: p.Step, Status: status(p.Status), Modality: p.Modality, Stations: p.Stations}
		switch p.EventType() {
		case tenant.EventWorklistStepCreated:
			m.Payload = &v1.Event_WorklistStepCreated{WorklistStepCreated: c}
		case tenant.EventWorklistStepCanceled:
			m.Payload = &v1.Event_WorklistStepCanceled{WorklistStepCanceled: c}
		default:
			m.Payload = &v1.Event_WorklistStepUpdated{WorklistStepUpdated: c}
		}
	case *tenant.WorklistStepRemoved:
		m.Payload = &v1.Event_WorklistStepRemoved{WorklistStepRemoved: &v1.WorklistStepRemoved{Step: p.Step, Status: status(p.Status),
			Reason: v1.WorklistRemoval(word("WORKLIST_REMOVAL_", string(p.Reason), v1.WorklistRemoval_value))}}
	case *tenant.WorklistRefused:
		m.Payload = &v1.Event_WorklistRefused{WorklistRefused: &v1.WorklistRefused{Receiver: p.Receiver, Caller: caller(p.Caller),
			Operation: v1.WorklistOperation(word("WORKLIST_OPERATION_", string(p.Service), v1.WorklistOperation_value)),
			Refusal:   v1.WorklistRefusal(word("WORKLIST_REFUSAL_", string(p.Refusal), v1.WorklistRefusal_value)), Count: p.Count}}
	case *tenant.MPPSInProgressEvent:
		m.Payload = &v1.Event_MppsInProgress{MppsInProgress: mpps(p.MPPSEvent)}
	case *tenant.MPPSCompletedEvent:
		m.Payload = &v1.Event_MppsCompleted{MppsCompleted: mpps(p.MPPSEvent)}
	case *tenant.MPPSDiscontinuedEvent:
		m.Payload = &v1.Event_MppsDiscontinued{MppsDiscontinued: mpps(p.MPPSEvent)}
	case *tenant.MPPSExpiredEvent:
		m.Payload = &v1.Event_MppsExpired{MppsExpired: mpps(p.MPPSEvent)}
	case *tenant.StudyCompleted:
		c := &v1.StudyCompleted{Receiver: p.Receiver, Mpps: p.MPPS, PatientLabel: p.PatientLabel, StudyLabel: p.StudyLabel,
			Expected: p.Expected, Archived: p.Archived, Missing: p.Missing, Dropped: p.Dropped, PatientId: p.PatientID, StudyId: p.StudyID}
		for _, q := range p.Quarantined {
			c.Quarantined = append(c.Quarantined, &v1.IngestQuarantine{Code: reasons[q.Code], Files: q.Files})
		}
		m.Payload = &v1.Event_StudyCompleted{StudyCompleted: c}
	}
}

// mppsSummaryMessage returns an MPPS summary as the contract writes it.
func mppsSummaryMessage(s tenant.MPPSSummary) *v1.MppsSummary {
	return &v1.MppsSummary{State: v1.MppsState(word("MPPS_STATE_", s.State, v1.MppsState_value)), Expected: s.Expected, Arrived: s.Arrived, Dropped: s.Dropped}
}
