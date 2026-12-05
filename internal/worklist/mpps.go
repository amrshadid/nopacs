// SPDX-License-Identifier: Apache-2.0

package worklist

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
	"github.com/amrshadid/go-dicom/uid"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The attributes of an MPPS this package reads (PS3.4 Table F.7.2-1).
var (
	tagCodeValue                = tag.New(0x0008, 0x0100)
	tagReferencedImageSeq       = tag.New(0x0008, 0x1140)
	tagReferencedNonImageSeq    = tag.New(0x0040, 0x0220)
	tagPerformedStationAETitle  = tag.New(0x0040, 0x0241)
	tagPPSStartDate             = tag.New(0x0040, 0x0244)
	tagPPSStartTime             = tag.New(0x0040, 0x0245)
	tagPPSStatus                = tag.New(0x0040, 0x0252)
	tagPPSID                    = tag.New(0x0040, 0x0253)
	tagScheduledStepAttrsSeq    = tag.New(0x0040, 0x0270)
	tagDiscontinuationReasonSeq = tag.New(0x0040, 0x0281)
	tagPerformedSeriesSeq       = tag.New(0x0040, 0x0340)
)

// The N-service statuses of an MPPS (PS3.7 C.4.2, PS3.4 F.7.2).
const (
	// StatusInvalidAttributeValue is 0106: a Performed Procedure Step
	// Status that is not IN PROGRESS at an N-CREATE (F.7.2.1.3), or not one
	// of the three at an N-SET.
	StatusInvalidAttributeValue uint16 = 0x0106
	// StatusDuplicateInstance is 0111: an N-CREATE of a UID the tenant
	// holds.
	StatusDuplicateInstance uint16 = 0x0111
	// StatusNoSuchInstance is 0112: an N-SET of a UID the tenant does not
	// hold.
	StatusNoSuchInstance uint16 = 0x0112
	// StatusInvalidObjectInstance is 0117: a SOP Instance UID that is not a
	// UID (PS3.5 9.1), refused before anything is kept.
	StatusInvalidObjectInstance uint16 = 0x0117
	// StatusMissingAttribute is 0120: a type 1 attribute missing.
	StatusMissingAttribute uint16 = 0x0120
	// StatusProcessingFailure is 0110: with Error ID A710, an N-SET of an
	// MPPS that is completed or discontinued (F.7.2.2.3).
	StatusProcessingFailure uint16 = 0x0110
	// ErrorIDNoLongerUpdated is the Error ID (0000,0903) of that refusal.
	ErrorIDNoLongerUpdated uint16 = 0xA710
)

// commentNoLongerUpdated is the Error Comment PS3.4 Table F.7.2-1 gives the
// refusal of an N-SET after the final one.
const commentNoLongerUpdated = "Performed Procedure Step Object may no longer be updated"

// Answer is how an N-CREATE or N-SET is answered: its status, and what
// goes with a failure (PS3.7 C.4.2: Error Comment, Error ID, Offending
// Element, Attribute Identifier List). The listener writes it as the
// library's response.
type Answer struct {
	// Status is the DIMSE status; 0 is success.
	Status uint16
	// Instance is the SOP Instance UID the archive assigned an N-CREATE
	// that named none (PS3.7 10.1.5); empty otherwise.
	Instance string
	// Comment, ErrorID, Offending and Missing are the response's detail.
	Comment   string
	ErrorID   uint16
	Offending []tag.Tag
	Missing   []tag.Tag
}

// MPPSRequest is one N-CREATE or N-SET of the MPPS SOP Class.
type MPPSRequest struct {
	// Receiver is the receiver as its listener runs it.
	Receiver tenant.Receiver
	// Caller is who asked.
	Caller Caller
	// Instance is the SOP Instance UID the request names; empty for an
	// N-CREATE that names none.
	Instance string
	// DataSet is its attribute list.
	DataSet *dataset.Dataset
}

// ppsStatus reads a Performed Procedure Step Status as the store keeps it;
// "" for none, ok false for a value the standard does not define.
func ppsStatus(ds *dataset.Dataset) (tenant.MPPSStatus, bool, bool) {
	v, present := Text(ds, tagPPSStatus)
	switch strings.ToUpper(v) {
	case "IN PROGRESS":
		return tenant.MPPSInProgress, true, true
	case "COMPLETED":
		return tenant.MPPSCompleted, true, true
	case "DISCONTINUED":
		return tenant.MPPSDiscontinued, true, true
	case "":
		return "", present, !present
	}
	return "", true, false
}

// items returns the data set items of a sequence of ds, none when it has
// no such sequence.
func items(ds *dataset.Dataset, t tag.Tag) ([]*dataset.Dataset, bool) {
	seq, err := ds.GetSequence(t)
	if err != nil {
		return nil, false
	}
	var out []*dataset.Dataset
	for _, it := range seq.Items() {
		if d, ok := it.(*dataset.Dataset); ok {
			out = append(out, d)
		}
	}
	return out, true
}

// performed reads the instances a Performed Series Sequence names, as
// received: each series' Referenced Image and Referenced Non-Image
// Composite SOP Instance Sequences' instances, and a series with neither as
// one entry without an instance.
func performed(ds *dataset.Dataset) ([]tenant.MPPSInstance, bool) {
	seriesUID, ok := items(ds, tagPerformedSeriesSeq)
	if !ok {
		return nil, false
	}
	out := []tenant.MPPSInstance{}
	for _, s := range seriesUID {
		su, _ := Text(s, tagSeriesInstanceUID)
		if su == "" {
			continue
		}
		before := len(out)
		for _, t := range []tag.Tag{tagReferencedImageSeq, tagReferencedNonImageSeq} {
			refs, _ := items(s, t)
			for _, ref := range refs {
				if u, _ := Text(ref, tagReferencedSOPInstance); u != "" {
					out = append(out, tenant.MPPSInstance{SeriesUID: su, SOPInstanceUID: u})
				}
			}
		}
		if len(out) == before {
			out = append(out, tenant.MPPSInstance{SeriesUID: su})
		}
	}
	return out, true
}

// archive maps the UIDs of instances as received to those the receiver
// archives under.
func (s *Service) archive(ctx context.Context, receiver string, list []tenant.MPPSInstance) ([]tenant.MPPSInstance, error) {
	out := make([]tenant.MPPSInstance, 0, len(list))
	for _, in := range list {
		su, err := s.cfg.ArchivedUID(ctx, receiver, in.SeriesUID)
		if err != nil {
			return nil, err
		}
		a := tenant.MPPSInstance{SeriesUID: su}
		if in.SOPInstanceUID != "" {
			if a.SOPInstanceUID, err = s.cfg.ArchivedUID(ctx, receiver, in.SOPInstanceUID); err != nil {
				return nil, err
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// reasonCode reads a discontinuation reason's code value, "" for none.
func reasonCode(ds *dataset.Dataset) string {
	codes, _ := items(ds, tagDiscontinuationReasonSeq)
	if len(codes) == 0 {
		return ""
	}
	v, _ := Text(codes[0], tagCodeValue)
	if len(v) > 16 {
		return ""
	}
	return v
}

// refuseMPPS records a refusal of an N-CREATE or N-SET of a caller and
// answers it.
func (s *Service) refuseMPPS(p tenant.Pipeline, r MPPSRequest, op string, err error) Answer {
	var rf *Refusal
	if !errors.As(err, &rf) {
		rf = &Refusal{Status: statusResourceLimitation, Comment: "the archive is not ready; try again later"}
	}
	_ = s.refuseIn(p, r.Receiver, r.Caller, op, tenant.WorklistServiceMPPS, rf, nil)
	return Answer{Status: rf.Status, Comment: rf.Comment}
}

// mppsEntry returns the durable audit entry of an N-CREATE or N-SET: the
// MPPS's record id, its status before and after, never a UID.
func (s *Service) mppsEntry(r MPPSRequest, op, id string, before, after tenant.MPPSStatus, step string) master.AuditEntry {
	return s.entry(r.Receiver.Name, r.Caller.addrPort(), op, master.OutcomeDone, "", map[string]string{
		detailCallingAE: r.Caller.callingAE(), detailService: string(tenant.WorklistServiceMPPS), detailMPPS: id,
		detailOld: string(before), detailNew: string(after), detailStep: step})
}

// Create answers an N-CREATE (PS3.4 F.7.2.1): refused unless the block
// admits the caller to MPPS; 0106 unless its status is IN PROGRESS; 0120
// when a type 1 attribute of Table F.7.2-1 is missing; 0111 for a UID the
// tenant holds. One that names no SOP Instance UID is given one (PS3.7
// 10.1.5), answered in the response; one that names a UID that is not one
// is refused 0117. The step it performs, found by its study and SPS ID,
// moves to in progress. Every refusal of an admitted caller is audited.
func (s *Service) Create(ctx context.Context, r MPPSRequest) Answer {
	p, err := s.cfg.Store()
	if err != nil {
		return Answer{Status: statusResourceLimitation, Comment: "the archive is not ready; try again later"}
	}
	if _, err := s.admit(ctx, p, r.Receiver, r.Caller, tenant.WorklistServiceMPPS); err != nil {
		return s.refuseMPPS(p, r, opCreate, err)
	}
	a, id := s.create(ctx, p, r)
	if a.Status != 0 {
		s.auditRefused(p, r, opCreate, id, a)
	}
	return a
}

// create is Create past the caller's admission; it answers the record id
// of an MPPS it reached, empty for none.
func (s *Service) create(ctx context.Context, p tenant.Pipeline, r MPPSRequest) (Answer, string) {
	if r.Instance != "" && tenant.ValidateInstanceUID(r.Instance) != nil {
		return Answer{Status: StatusInvalidObjectInstance, Comment: "the Affected SOP Instance UID is not a UID"}, ""
	}
	ds := r.DataSet
	if ds == nil {
		ds = dataset.NewDataset()
	}
	status, present, valid := ppsStatus(ds)
	switch {
	case !present:
		return Answer{Status: StatusMissingAttribute, Comment: "Performed Procedure Step Status is missing", Missing: []tag.Tag{tagPPSStatus}}, ""
	case !valid || status != tenant.MPPSInProgress:
		return Answer{Status: StatusInvalidAttributeValue, Comment: "an N-CREATE's status is IN PROGRESS", Offending: []tag.Tag{tagPPSStatus}}, ""
	}
	var missing []tag.Tag
	for _, t := range []tag.Tag{tagPPSID, tagPerformedStationAETitle, tagPPSStartDate, tagPPSStartTime, tagModality} {
		if v, _ := Text(ds, t); v == "" {
			missing = append(missing, t)
		}
	}
	scheduled, ok := items(ds, tagScheduledStepAttrsSeq)
	if !ok || len(scheduled) == 0 {
		missing = append(missing, tagScheduledStepAttrsSeq)
	}
	var studyUIDs []string
	for _, it := range scheduled {
		su, _ := Text(it, tagStudyInstanceUID)
		if su == "" {
			missing = append(missing, tagStudyInstanceUID)
			break
		}
		studyUIDs = append(studyUIDs, su)
	}
	if len(missing) > 0 {
		return Answer{Status: StatusMissingAttribute, Comment: "a type 1 attribute of PS3.4 Table F.7.2-1 is missing", Missing: missing}, ""
	}
	if len(dedupe(studyUIDs)) > tenant.MaxMPPSStudies {
		return Answer{Status: StatusInvalidAttributeValue, Comment: "an MPPS names at most 16 studies", Offending: []tag.Tag{tagScheduledStepAttrsSeq}}, ""
	}
	instance, assigned := r.Instance, ""
	if instance == "" {
		instance = uid.Generate()
		assigned = instance
	}
	rec, refs, err := s.record(ctx, p, r, instance, studyUIDs, ds)
	if err != nil {
		return s.failed(err), ""
	}
	created, err := p.CreateMPPS(ctx, tenant.MPPSCreate{Record: rec, Instances: refs}, s.mppsEntry(r, opCreate, rec.ID, "", tenant.MPPSInProgress, rec.StepID))
	switch {
	case fault.KindOf(err) == fault.Conflict:
		// The record of the UID held is named, never the UID.
		held, _ := p.MPPS(ctx, rec.UID)
		return Answer{Status: StatusDuplicateInstance, Comment: "an MPPS of this SOP Instance UID exists"}, held.ID
	case err != nil:
		return s.failed(err), ""
	}
	s.followStep(ctx, p, created.StepID, tenant.WorklistInProgress, false)
	return Answer{Instance: assigned}, created.ID
}

// auditRefused records, as a refusal in the audit entries written in
// batches, an N-CREATE or N-SET of an admitted caller the archive refused:
// the MPPS's record id when one was reached, and the status; never a UID.
func (s *Service) auditRefused(p tenant.Pipeline, r MPPSRequest, op, id string, a Answer) {
	s.cfg.Audit(p, s.entry(r.Receiver.Name, r.Caller.addrPort(), op, master.OutcomeRefused, a.Comment, map[string]string{
		detailCallingAE: r.Caller.callingAE(), detailService: string(tenant.WorklistServiceMPPS), detailMPPS: id,
		detailStatus: fmt.Sprintf("%04X", a.Status)}))
}

// dedupe returns list with each value once, in order.
func dedupe(list []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, v := range list {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// record returns the row of an N-CREATE: its UIDs as the receiver archives
// them, and the step it performs.
func (s *Service) record(ctx context.Context, p tenant.Pipeline, r MPPSRequest, instance string, studyUIDs []string,
	ds *dataset.Dataset) (tenant.MPPSRecord, []tenant.MPPSInstance, error) {
	keep, err := s.cfg.Settings(p).MPPSKeep(ctx)
	if err != nil {
		return tenant.MPPSRecord{}, nil, err
	}
	archivedUID, err := s.cfg.ArchivedUID(ctx, r.Receiver.Name, instance)
	if err != nil {
		return tenant.MPPSRecord{}, nil, err
	}
	var archived []string
	for _, su := range dedupe(studyUIDs) {
		a, err := s.cfg.ArchivedUID(ctx, r.Receiver.Name, su)
		if err != nil {
			return tenant.MPPSRecord{}, nil, err
		}
		archived = append(archived, a)
	}
	asReceived, _ := performed(ds)
	refs, err := s.archive(ctx, r.Receiver.Name, asReceived)
	if err != nil {
		return tenant.MPPSRecord{}, nil, err
	}
	modality, _ := Text(ds, tagModality)
	now := s.now()
	rec := tenant.MPPSRecord{ID: s.cfg.NewID(), UID: archivedUID, Receiver: r.Receiver.Name, CallingAE: r.Caller.callingAE(),
		Address: r.Caller.addrPort(), Status: tenant.MPPSInProgress, Modality: modality, Studies: archived, Created: now,
		RemoveAt: now.Add(keep)}
	if !isCS(modality) {
		// A modality the store cannot keep as a code string is left out,
		// not refused: the MPPS still joins its study.
		rec.Modality = ""
	}
	rec.StepID = s.findStep(ctx, p, archived, ds)
	return rec, refs, nil
}

// findStep returns the id of the worklist step an MPPS performs: a step of
// one of its studies whose SPS ID is the one its Scheduled Step Attributes
// item names, or the study's only step when it names none. Steps are
// opened in memory; none found is "".
func (s *Service) findStep(ctx context.Context, p tenant.Pipeline, archived []string, ds *dataset.Dataset) string {
	scheduled, _ := items(ds, tagScheduledStepAttrsSeq)
	var spsIDs []string
	for _, it := range scheduled {
		if v, _ := Text(it, tagSPSID); v != "" {
			spsIDs = append(spsIDs, v)
		}
	}
	tid, err := s.cfg.TenantID(ctx)
	if err != nil {
		return ""
	}
	for _, studyUID := range archived {
		key, err := s.cfg.JoinKey(ctx, studyUID)
		if err != nil {
			return ""
		}
		steps, err := p.WorklistStepsByJoin(ctx, key)
		if err != nil || len(steps) == 0 {
			continue
		}
		if len(spsIDs) == 0 && len(steps) == 1 {
			return steps[0].ID
		}
		for _, step := range steps {
			cand, err := s.candidate(tid, step)
			if err != nil {
				continue
			}
			item, err := spsItem(cand)
			if err != nil {
				continue
			}
			if v, _ := Text(item, tagSPSID); v != "" && contains(spsIDs, v) {
				return step.ID
			}
		}
	}
	return ""
}

// isCS reports whether v is a code string (PS3.5 6.2, VR CS): 1 to 16 of
// A-Z, 0-9, space and underscore.
func isCS(v string) bool {
	if v == "" || len(v) > 16 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != ' ' && c != '_' {
			return false
		}
	}
	return true
}

// contains reports whether list holds v.
func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// followStep moves the step an MPPS performs to status, removed
// worklist.keep from now when the MPPS ended; a step that cannot follow
// (canceled, or ended already) is left as it is.
func (s *Service) followStep(ctx context.Context, p tenant.Pipeline, step string, status tenant.WorklistStepStatus, ended bool) {
	if step == "" {
		return
	}
	c := tenant.WorklistStatusChange{ID: step, Status: status, Now: s.now()}
	if ended {
		keep, err := s.cfg.Settings(p).WorklistKeep(ctx)
		if err == nil {
			c.RemoveAt = c.Now.Add(keep)
		}
	}
	if _, err := p.SetWorklistStepStatus(ctx, c, master.AuditEntry{}, nil); err != nil && fault.KindOf(err) != fault.Precondition {
		s.log.Warn("worklist: a step could not follow its MPPS", "kind", fault.KindOf(err).String())
	}
}

// failed answers an N-service request the archive could not record.
func (s *Service) failed(err error) Answer {
	if fault.KindOf(err) == fault.Unavailable {
		return Answer{Status: statusResourceLimitation, Comment: "the archive is not ready; try again later"}
	}
	s.log.Warn("worklist: an MPPS could not be recorded", "kind", fault.KindOf(err).String())
	return Answer{Status: statusProcessingFailure, Comment: "the MPPS could not be recorded"}
}

// Set answers an N-SET (PS3.4 F.7.2.2): refused unless the block admits the
// caller; 0117 for a UID that is not one; 0112 for a UID the tenant does
// not hold, or holds as another receiver's MPPS; 0110 with Error ID A710
// for an MPPS completed or discontinued; 0106 for a status the standard
// does not define; 0120 for a COMPLETED N-SET that names no series, in it or
// in the MPPS already held (finalMissing; the end date and time are not
// required). A Performed Series
// Sequence replaces what the MPPS
// names (F.7.2.2.2: a sequence is given whole). At COMPLETED the study's
// completion is checked at once.
func (s *Service) Set(ctx context.Context, r MPPSRequest) Answer {
	p, err := s.cfg.Store()
	if err != nil {
		return Answer{Status: statusResourceLimitation, Comment: "the archive is not ready; try again later"}
	}
	if _, err := s.admit(ctx, p, r.Receiver, r.Caller, tenant.WorklistServiceMPPS); err != nil {
		return s.refuseMPPS(p, r, opSet, err)
	}
	a, id := s.set(ctx, p, r)
	if a.Status != 0 {
		s.auditRefused(p, r, opSet, id, a)
	}
	return a
}

// set is Set past the caller's admission; it answers the record id of the
// MPPS it reached, empty for none.
func (s *Service) set(ctx context.Context, p tenant.Pipeline, r MPPSRequest) (Answer, string) {
	noSuch := Answer{Status: StatusNoSuchInstance, Comment: "no MPPS of this SOP Instance UID"}
	if r.Instance == "" || tenant.ValidateInstanceUID(r.Instance) != nil {
		return Answer{Status: StatusInvalidObjectInstance, Comment: "the Requested SOP Instance UID is not a UID"}, ""
	}
	ds := r.DataSet
	if ds == nil {
		ds = dataset.NewDataset()
	}
	status, _, valid := ppsStatus(ds)
	if !valid {
		return Answer{Status: StatusInvalidAttributeValue, Comment: "a status is IN PROGRESS, COMPLETED or DISCONTINUED", Offending: []tag.Tag{tagPPSStatus}}, ""
	}
	archivedUID, err := s.cfg.ArchivedUID(ctx, r.Receiver.Name, r.Instance)
	if err != nil {
		return s.failed(err), ""
	}
	cur, err := p.MPPS(ctx, archivedUID)
	switch {
	case fault.KindOf(err) == fault.NotFound:
		return noSuch, ""
	case err != nil:
		return s.failed(err), ""
	case cur.Receiver != r.Receiver.Name:
		// An MPPS is the receiver's that took it: another receiver of the
		// tenant, with callers of its own, may not change it. The audit
		// entry names the record, so the operator sees which was tried.
		return noSuch, cur.ID
	case cur.Status.Final():
		return Answer{Status: StatusProcessingFailure, Comment: commentNoLongerUpdated, ErrorID: ErrorIDNoLongerUpdated}, cur.ID
	}
	if status.Final() {
		if missing := finalMissing(ds, status, cur); len(missing) > 0 {
			return Answer{Status: StatusMissingAttribute, Comment: "a type 1 attribute of PS3.4 Table F.7.2-1 is missing at the final N-SET", Missing: missing}, cur.ID
		}
	}
	set := tenant.MPPSSet{UID: archivedUID, Status: status, ReasonCode: reasonCode(ds), Now: s.now()}
	if list, ok := performed(ds); ok {
		refs, err := s.archive(ctx, r.Receiver.Name, list)
		if err != nil {
			return s.failed(err), cur.ID
		}
		set.Instances = &refs
	}
	after := cur.Status
	if status != "" {
		after = status
	}
	if after.Final() {
		keep, err := s.cfg.Settings(p).MPPSKeep(ctx)
		if err != nil {
			return s.failed(err), cur.ID
		}
		set.RemoveAt = set.Now.Add(keep)
	}
	got, err := p.SetMPPS(ctx, set, s.mppsEntry(r, opSet, cur.ID, cur.Status, after, cur.StepID))
	switch {
	case fault.KindOf(err) == fault.Precondition:
		return Answer{Status: StatusProcessingFailure, Comment: commentNoLongerUpdated, ErrorID: ErrorIDNoLongerUpdated}, cur.ID
	case fault.KindOf(err) == fault.NotFound:
		return noSuch, cur.ID
	case err != nil:
		return s.failed(err), cur.ID
	}
	switch got.Status {
	case tenant.MPPSCompleted:
		s.followStep(ctx, p, got.StepID, tenant.WorklistCompleted, true)
		s.Complete(ctx, r.Receiver.Name)
	case tenant.MPPSDiscontinued:
		s.followStep(ctx, p, got.StepID, tenant.WorklistDiscontinued, true)
	}
	return Answer{}, cur.ID
}

// finalMissing returns the attribute a final N-SET (COMPLETED or
// DISCONTINUED) lacks that PS3.4 Table F.7.2-1 makes type 1 in the final
// state. The table asks for the state of the MPPS instance when its status is
// set (Note 1), so an earlier N-CREATE or N-SET may have filled it: for
// COMPLETED the Performed Series Sequence must name a series, in this N-SET
// (which replaces the stored sequence, F.7.2.2.2) or, when this N-SET sends
// none, in the series the MPPS already holds.
//
// Two departures, both on purpose. The end date and time are not required
// here: the store keeps the end of an MPPS only from its final N-SET, so an
// earlier one cannot be told from none, and refusing a final N-SET for
// what it cannot see would leave an MPPS open for ever. A DISCONTINUED step
// may name no series although Note 2 asks for the sequence: a stopped exam
// may have made none, and refusing it would leave the MPPS open for ever.
func finalMissing(ds *dataset.Dataset, status tenant.MPPSStatus, cur tenant.MPPSRecord) []tag.Tag {
	if status != tenant.MPPSCompleted {
		return nil
	}
	has := cur.Series > 0
	if list, ok := performed(ds); ok {
		has = len(list) > 0
	}
	if has {
		return nil
	}
	return []tag.Tag{tagPerformedSeriesSeq}
}

// Complete writes the study_completed events owed by the receiver's
// completed MPPS whose every instance is now accounted for. The listener
// calls it after a final N-SET and periodically while it runs, since
// images often arrive after the final N-SET; it never fails.
func (s *Service) Complete(ctx context.Context, receiver string) {
	p, err := s.cfg.Store()
	if err != nil {
		return
	}
	if _, err := p.CompleteMPPS(ctx, receiver, s.now()); err != nil {
		s.log.Warn("worklist: completed MPPS could not be checked", "kind", fault.KindOf(err).String())
	}
}
