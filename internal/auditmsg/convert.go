// SPDX-License-Identifier: Apache-2.0

// Package auditmsg converts the entries of an audit export to the Audit
// Trail Message Format of PS3.15 A.5: one XML AuditMessage for each entry that
// has a DICOM audit message. It is pure: it reads the entries the export
// already carries and, through a Resolver the caller gives, two lookups, and
// does no input or output of its own.
//
// What a message holds is the identifiers of the archive: the patient and
// study labels (the archived Study Instance UID when the caller can resolve
// it) or, for a batched read, their stable ids; a key's id and holder, a
// DICOM caller's AE titles (A.5.2, "AETITLES="), the remote address. It
// never holds a value nopacs does not keep in the audit: no original
// identifier, no secret, no path of the installation's disks, no value of a
// query.
package auditmsg

import (
	"encoding/xml"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/reception"
)

// Resolver answers what an exported entry does not hold. Both answers may be
// unknown (the exporting key may not be allowed to read them), and the
// converter then falls back to what the entry holds and counts the fallback.
type Resolver interface {
	// StudyUID returns the archived Study Instance UID of the study with
	// these labels in the tenant.
	StudyUID(tenant, patientLabel, studyLabel string) (uid string, ok bool)
	// KeyHolder returns the name of the person or system that holds a key.
	KeyHolder(keyID string) (holder string, ok bool)
}

// Options are what a Converter is made with.
type Options struct {
	// InstallationID is the installation the export came from, the audit
	// source of every message.
	InstallationID string
	// Resolver, when not nil, gives study UIDs and key holders.
	Resolver Resolver
}

// Summary counts what a Converter did.
type Summary struct {
	// Mapped counts the entries that became a message, by method.
	Mapped map[string]int
	// Unmapped counts the entries that did not, by method; a method whose
	// entry named no study for a message that needs one is counted as
	// "METHOD (names no study)".
	Unmapped map[string]int
	// StudyFallbacks counts the study participants that carry the study's
	// label because its UID could not be resolved.
	StudyFallbacks int
	// HolderFallbacks counts the active participants that carry a key's id
	// only because its holder could not be resolved.
	HolderFallbacks int
}

// Converter turns entries into messages and counts them.
type Converter struct {
	opt Options
	sum Summary
}

// New returns a Converter.
func New(o Options) *Converter {
	return &Converter{opt: o, sum: Summary{Mapped: map[string]int{}, Unmapped: map[string]int{}}}
}

// Summary returns what the converter has done so far.
func (c *Converter) Summary() Summary { return c.sum }

// Methods returns the methods of a count map, in order, for a report.
func Methods(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Convert returns the AuditMessage of an entry as one line of XML with no
// XML declaration, and true; or nil and false when the entry has no DICOM
// message, which the summary counts by method. checkpoint is the digest, in
// hexadecimal, of the sealed checkpoint that covers the entry, which the
// message carries with the entry's seq so it is traced to the sealed log;
// empty when the caller does not know it.
func (c *Converter) Convert(e *v1.AuditEntry, seq int64, checkpoint string) ([]byte, bool, error) {
	method := shortMethod(e.GetMethod())
	msg, bucket := c.build(method, e)
	if msg == nil {
		c.sum.Unmapped[bucket]++
		return nil, false, nil
	}
	msg.Objects = append(msg.Objects, c.trace(e, method, seq, checkpoint))
	out, err := xml.Marshal(msg)
	if err != nil {
		return nil, false, fmt.Errorf("auditmsg: %s: %w", method, err)
	}
	c.sum.Mapped[method]++
	return out, true, nil
}

// build returns the message of an entry, or nil and the bucket the entry is
// counted under.
func (c *Converter) build(method string, e *v1.AuditEntry) (*auditMessage, string) {
	if e.GetOutcome() == v1.AuditOutcome_AUDIT_OUTCOME_REFUSED {
		if m := c.refusal(method, e); m != nil {
			return m, ""
		}
	}
	r, ok := classify(method, e)
	if !ok {
		return nil, method
	}
	switch r.class {
	case classAccessed, classEdit, classRemoval:
		return c.instances(method, e, r)
	case classQuery:
		return c.query(method, e, r), ""
	case classTransferEnd:
		return c.transferEnd(e), ""
	case classTransferBegin:
		return c.transferBegin(e, r), ""
	case classReceptionEnded:
		return c.receptionEnded(e), ""
	case classStored:
		return c.stored(e), ""
	case classGathered:
		return c.gathered(e), ""
	case classImport:
		return c.dataMove(e, evImport, r.action, roleDestination), ""
	case classExport:
		return c.dataMove(e, evExport, r.action, roleSource), ""
	case classProcedure:
		return c.procedure(e, r), ""
	case classAlert:
		return c.alert(e, r), ""
	case classAuditUsed:
		return c.auditUsed(e, r), ""
	case classAppStart:
		return c.appActivity(e, etApplicationStart), ""
	case classAppStop:
		return c.appActivity(e, etApplicationStop), ""
	}
	return nil, method
}

// refusal maps a refused entry: an association no rule lists is a node
// authentication alert, a masked key refused a field is a use of a restricted
// function, and any other refusal of a request is a failed login. A refused
// DICOM operation keeps its own message with a minor failure.
func (c *Converter) refusal(method string, e *v1.AuditEntry) *auditMessage {
	switch {
	case method == "dimse.Associate":
		return c.nodeAuthAlert(e)
	case strings.HasPrefix(method, "dimse."), strings.HasPrefix(method, "server/"), method == reception.AuditMethodEnded:
		return nil
	}
	if _, masked := e.GetDetails()["masked"]; masked {
		return c.restrictedAlert(e, method)
	}
	return c.loginFailed(e)
}

// outcomeCode returns an entry's EventOutcomeIndicator.
func outcomeCode(o v1.AuditOutcome) string {
	switch o {
	case v1.AuditOutcome_AUDIT_OUTCOME_REFUSED:
		return outcomeRefused
	case v1.AuditOutcome_AUDIT_OUTCOME_FAILED:
		return outcomeFailed
	}
	return outcomeDone
}

// event returns the EventIdentification of an entry. The outcome description
// is a fixed phrase, never the entry's reason, which is free text for the
// administrator.
func event(id codedValue, action string, e *v1.AuditEntry, types ...codedValue) eventIdentification {
	ev := eventIdentification{ID: id, TypeCodes: types, Action: action,
		DateTime: e.GetTime().AsTime().UTC().Format(time.RFC3339Nano), Outcome: outcomeCode(e.GetOutcome())}
	switch e.GetOutcome() {
	case v1.AuditOutcome_AUDIT_OUTCOME_REFUSED:
		ev.Description = "the request was refused"
	case v1.AuditOutcome_AUDIT_OUTCOME_FAILED:
		ev.Description = "the request failed"
	}
	return ev
}

// newMessage starts a message of an entry with its source.
func (c *Converter) newMessage(ev eventIdentification) *auditMessage {
	return &auditMessage{Event: ev, Source: auditSource{ID: token(c.opt.InstallationID), Types: []sourceTypeVal{{Code: "4"}}}}
}

// app returns NoPACs as an active participant. It is never the requestor of
// a request a person or a DICOM peer made.
func (c *Converter) app(requestor bool, roles ...codedValue) activeParticipant {
	id := c.opt.InstallationID
	if id == "" {
		id = "NoPACs"
	}
	return activeParticipant{Roles: roles, UserID: token(id), UserName: "NoPACs", IsRequestor: requestor}
}

// accessPoint sets the network access point of a participant from an
// address, with the type code PS3.15 A.5.1.1 gives it: 2 for an IP address, 1
// for a machine name.
func accessPoint(p *activeParticipant, address string) {
	if address == "" {
		return
	}
	if ap, err := netip.ParseAddrPort(address); err == nil {
		p.AccessPointID, p.AccessPointTy = ap.Addr().String(), "2"
		return
	}
	if a, err := netip.ParseAddr(address); err == nil {
		p.AccessPointID, p.AccessPointTy = a.String(), "2"
		return
	}
	host := address
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	p.AccessPointID, p.AccessPointTy = token(host), "1"
}

// requestor returns the participant that made an entry's request: a key by
// its id, with its holder as the user name; a DICOM caller by its AE titles
// (PS3.15 A.5.2, "AETITLES="); the local user as the alternative id.
func (c *Converter) requestor(e *v1.AuditEntry, roles ...codedValue) activeParticipant {
	p := activeParticipant{Roles: roles, IsRequestor: true}
	d := e.GetDetails()
	switch {
	case e.GetKeyId() != "":
		p.UserID = token(e.GetKeyId())
		p.UserName = c.holder(e.GetKeyId())
	case d["calling_ae"] != "":
		p.UserID = "AETITLES=" + token(d["calling_ae"])
	case e.GetLocalUserId() != "":
		p.UserID, p.AlternativeID = "local:"+token(e.GetLocalUserId()), token(e.GetLocalUserId())
	default:
		p.UserID = "unknown"
	}
	accessPoint(&p, e.GetClientAddress())
	return p
}

// holder returns a key's holder, counting a key whose holder is not known.
func (c *Converter) holder(keyID string) string {
	if c.opt.Resolver != nil {
		if h, ok := c.opt.Resolver.KeyHolder(keyID); ok {
			return token(h)
		}
	}
	c.sum.HolderFallbacks++
	return ""
}

// detailRepeated is the detail of an entry that stands for several identical
// reads: how many were counted before it (access.DetailRepeated).
const detailRepeated = "repeated_reads"

// trace is the participant object that ties a message to the sealed entry:
// the entry's seq in its log, the digest of the checkpoint that covers it, and
// the method the entry was written under; and, for an entry that stands for
// several identical reads, how many were counted before it.
func (c *Converter) trace(e *v1.AuditEntry, method string, seq int64, checkpoint string) participantObject {
	log := e.GetTenant()
	if log == "" {
		log = "installation"
	}
	o := participantObject{IDType: idEntry, Name: "NoPACs audit entry", TypeCode: "4",
		ID: token(fmt.Sprintf("%s/%s/%d", c.opt.InstallationID, log, seq))}
	o.Details = append(o.Details, pair("seq", fmt.Sprint(seq)), pair("method", method))
	if checkpoint != "" {
		o.Details = append(o.Details, pair("checkpoint-digest", checkpoint))
	}
	o.Details = append(o.Details, keep(e, detailRepeated)...)
	return o
}

// patientObject returns the Patient participant object (PS3.15 A.5.3.6): the
// archive's patient label is both its id and its name, the archive's identity
// domain.
func patientObject(label string) participantObject {
	return participantObject{IDType: idPatient, Name: token(label), ID: token(label), TypeCode: "1", TypeRole: "1"}
}

// studyObject returns a Study participant object: the archived Study
// Instance UID when it can be resolved, else the study's label with a code of
// nopacs' own that says so.
func (c *Converter) studyObject(tenant, patient, study string) participantObject {
	o := participantObject{Name: token(study), TypeCode: "2", TypeRole: "3"}
	if c.opt.Resolver != nil {
		if uid, ok := c.opt.Resolver.StudyUID(tenant, patient, study); ok && uid != "" {
			o.IDType, o.ID = idStudyUID, token(uid)
			return o
		}
	}
	c.sum.StudyFallbacks++
	o.IDType, o.ID = idStudyName, token(patient+"/"+study)
	return o
}

// pathOf returns the label path an entry names, at most its patient and study:
// from the detail "target" for a correction or a job; else, for a read that
// named its row by a stable id, from the details of the labels the id stood
// for; else from its object.
func pathOf(e *v1.AuditEntry, fromTarget bool) []string {
	s := ""
	if fromTarget {
		s = e.GetDetails()["target"]
	}
	if s == "" && (!fromTarget || strings.Contains(e.GetObject(), "/")) {
		s = e.GetObject()
		// An id is no label, so an object that has the shape of one names
		// nothing here by itself. An entry without the details keeps it.
		if p := e.GetDetails()["patient_label"]; p != "" && label.IDShaped(s) {
			s = p + "/" + e.GetDetails()["study_label"]
		}
	}
	var out []string
	for _, seg := range strings.Split(s, "/") {
		if seg != "" && len(out) < 2 {
			out = append(out, seg)
		}
	}
	return out
}

// keep returns a ParticipantObjectDetail for each of the named details the
// entry carries. Only details nopacs writes as words or counts are named
// here: never a path, a secret or a value.
func keep(e *v1.AuditEntry, names ...string) []valuePair {
	var out []valuePair
	for _, n := range names {
		if v := e.GetDetails()[n]; v != "" {
			out = append(out, pair(n, v))
		}
	}
	return out
}

// instances builds DICOM Instances Accessed, DICOM Study Deleted and Patient
// Record for the entries that read, change or delete data of a patient and a
// study (PS3.15 A.5.3.6, A.5.3.8, A.5.3.14).
func (c *Converter) instances(method string, e *v1.AuditEntry, r rule) (*auditMessage, string) {
	segs := pathOf(e, r.fromTarget)
	if len(segs) == 0 {
		return nil, method + " (names no study)"
	}
	var id codedValue
	switch {
	case len(segs) == 1 && (r.class == classRemoval || r.class == classEdit):
		id = evPatientRecord
	case len(segs) == 1:
		return nil, method + " (names no study)"
	case r.class == classRemoval:
		id = evStudyDeleted
	default:
		id = evInstancesAccessed
	}
	m := c.newMessage(event(id, r.action, e))
	m.Participants = []activeParticipant{c.requestor(e), c.app(false, roleApplication)}
	patient := patientObject(segs[0])
	var study participantObject
	if len(segs) == 2 {
		study = c.studyObject(e.GetTenant(), segs[0], segs[1])
	}
	// A correction's id and the person's reason for it travel with the
	// object it changed.
	var extra []valuePair
	if r.fromTarget {
		extra = append(extra, keep(e, "reason")...)
		if o := e.GetObject(); o != "" && !strings.Contains(o, "/") {
			extra = append(extra, pair("correction", o))
		}
	}
	if len(segs) == 2 {
		study.Details = extra
		m.Objects = append(m.Objects, study, patient)
	} else {
		patient.Details = extra
		m.Objects = append(m.Objects, patient)
	}
	return m, ""
}

// query builds Query (PS3.15 A.5.3.10). nopacs keeps the tags or keywords a
// query matched on and never their values, so ParticipantObjectQuery holds
// those keys alone, not the query's data set: the message states what it
// records, with a code of nopacs' own for the object's id type.
func (c *Converter) query(method string, e *v1.AuditEntry, r rule) *auditMessage {
	m := c.newMessage(event(evQuery, r.action, e))
	d := e.GetDetails()
	if r.nodeQuery {
		src := c.app(false, roleSource)
		dst := activeParticipant{Roles: []codedValue{roleDestination}, UserID: token(d["node"]), IsRequestor: false}
		m.Participants = []activeParticipant{c.requestor(e), src, dst}
	} else {
		dst := c.app(false, roleDestination)
		if method == "dimse.CFind" {
			dst.UserName = token(e.GetObject())
		}
		m.Participants = []activeParticipant{c.requestor(e, roleSource), dst}
	}
	id := method
	switch method {
	case "dimse.CFind":
		id = "dimse/" + strOr(d["model"], "unknown") + "/" + strOr(d["level"], "unknown")
	case routeWeb, routeLinkWeb:
		id = "dicom-web/" + strOr(d["resource"], "unknown")
	}
	keys := d["keys"]
	m.Objects = []participantObject{{IDType: idKeys, ID: token(id), TypeCode: "2", TypeRole: "3",
		Query:   ptr(b64(keys)),
		Details: keep(e, "level", "model", "matches")}}
	if r.reads != "" {
		m.Objects = append(m.Objects, readObjects(e, r.reads)...)
	}
	return m
}

// readObjects returns a participant object for each row a batched read
// named, so the message says which patients or studies were read (PS3.15
// A.5.3.10). The entry holds the ids under "ids", comma-separated, or over
// "ids_1", "ids_2" and so on when they are too long for one detail; a value
// recorded as "invalid" named no row.
func readObjects(e *v1.AuditEntry, level string) []participantObject {
	d := e.GetDetails()
	ids := strings.Split(d["ids"], ",")
	for i := 1; d["ids_"+strconv.Itoa(i)] != ""; i++ {
		ids = append(ids, strings.Split(d["ids_"+strconv.Itoa(i)], ",")...)
	}
	var out []participantObject
	for _, id := range ids {
		if id == "" || id == "invalid" {
			continue
		}
		o := participantObject{IDType: idPatientRef, Name: token(id), ID: token(id), TypeCode: "1", TypeRole: "1"}
		if level == "study" {
			o.IDType, o.TypeCode, o.TypeRole = idStudyRef, "2", "3"
		}
		out = append(out, o)
	}
	return out
}

// transferEnd builds DICOM Instances Transferred for a retrieve (C-MOVE,
// C-GET) at its end, nopacs the source and the peer the destination (PS3.15
// A.5.3.7).
func (c *Converter) transferEnd(e *v1.AuditEntry) *auditMessage {
	d := e.GetDetails()
	m := c.newMessage(event(evInstancesTransfer, actRead, e))
	dst := activeParticipant{Roles: []codedValue{roleDestination}, UserID: token(d["destination"])}
	src := c.app(false, roleSource)
	// A C-MOVE may call its destination under the title its requestor called,
	// which no configured sender has: what the destination saw as the caller
	// (PS3.15 A.5.2, AlternativeUserID).
	if as := d["calling_as"]; as != "" {
		src.AlternativeID = "AETITLES=" + token(as)
	}
	m.Participants = []activeParticipant{src, dst, c.requestor(e)}
	m.Objects = append(c.retrievedStudies(e), c.jobObject(e, "job"))
	return m
}

// jobObject returns the participant object of a transfer's job, with its
// counts: words and numbers only.
func (c *Converter) jobObject(e *v1.AuditEntry, name string) participantObject {
	id := strOr(e.GetDetails()["job"], e.GetObject())
	return participantObject{IDType: idObject, Name: name, ID: token(id), TypeCode: "2", TypeRole: "20",
		Details: keep(e, "level", "model", "instances", "sent", "warned", "refused", "transcoded")}
}

// transferBegin builds Begin Transferring DICOM Instances for the request of
// a transfer or a send job (PS3.15 A.5.3.3).
func (c *Converter) transferBegin(e *v1.AuditEntry, r rule) *auditMessage {
	d := e.GetDetails()
	m := c.newMessage(event(evBeginTransferring, r.action, e))
	dst := activeParticipant{Roles: []codedValue{roleDestination}, UserID: token(strOr(d["sender"], strOr(d["destination"], d["target_tenant"])))}
	m.Participants = []activeParticipant{c.app(false, roleSource), dst, c.requestor(e)}
	if segs := pathOf(e, r.fromTarget); len(segs) == 2 {
		m.Objects = append(m.Objects, c.studyObject(e.GetTenant(), segs[0], segs[1]), patientObject(segs[0]))
	}
	return m
}

// receptionEnded builds the message of a reception that reached an end:
// DICOM Instances Transferred, Create, the caller the source and nopacs the
// destination, with the counts of what was archived, held and ignored as a
// duplicate (PS3.15 A.5.3.7).
func (c *Converter) receptionEnded(e *v1.AuditEntry) *auditMessage {
	d := e.GetDetails()
	m := c.newMessage(event(evInstancesTransfer, actCreate, e))
	callers := c.callers(e)
	m.Participants = append(m.Participants, callers...)
	dst := c.app(false, roleDestination)
	dst.UserName = token(d[reception.AuditDetailReceiver])
	m.Participants = append(m.Participants, dst)
	counts := keep(e, reception.AuditDetailState, reception.AuditDetailReceived, reception.AuditDetailArchived, reception.AuditDetailHeld, reception.AuditDetailDuplicate)
	segs := pathOf(e, false)
	if len(segs) == 2 {
		study := c.studyObject(e.GetTenant(), segs[0], segs[1])
		study.Details = counts
		m.Objects = append(m.Objects, study, patientObject(segs[0]))
		return m
	}
	m.Objects = append(m.Objects, participantObject{IDType: idObject, Name: "reception", ID: token(d[reception.AuditDetailReception]), TypeCode: "2", TypeRole: "3", Details: counts})
	return m
}

// callers returns the sources of a reception: each key that brought files,
// then the DICOM callers by their AE titles, then the entry's address.
func (c *Converter) callers(e *v1.AuditEntry) []activeParticipant {
	d := e.GetDetails()
	var out []activeParticipant
	for _, k := range strings.Split(d[reception.AuditDetailKeyIDs], ",") {
		if k = strings.TrimSpace(k); k != "" {
			out = append(out, activeParticipant{Roles: []codedValue{roleSource}, UserID: token(k), UserName: c.holder(k), IsRequestor: true})
		}
	}
	if ae := d[reception.AuditDetailCallingAE]; ae != "" {
		p := activeParticipant{Roles: []codedValue{roleSource}, UserID: "AETITLES=" + token(ae), IsRequestor: true}
		accessPoint(&p, e.GetClientAddress())
		out = append(out, p)
	}
	if len(out) == 0 {
		p := activeParticipant{Roles: []codedValue{roleSource}, UserID: "unknown", IsRequestor: true}
		accessPoint(&p, e.GetClientAddress())
		out = append(out, p)
	}
	return out
}

// dataMove builds Data Import and Data Export (PS3.15 A.5.3.5, A.5.3.4).
func (c *Converter) dataMove(e *v1.AuditEntry, id codedValue, action string, appRole codedValue) *auditMessage {
	m := c.newMessage(event(id, action, e))
	m.Participants = []activeParticipant{c.requestor(e), c.app(false, appRole)}
	m.Objects = []participantObject{{IDType: idObject, Name: strOr(e.GetTenant(), "installation"), ID: token(strOr(e.GetObject(), e.GetTenant())),
		TypeCode: "2", TypeRole: "20", Details: keep(e, "kind", "receiver")}}
	return m
}

// procedure builds Procedure Record for a worklist step and an MPPS report
// (PS3.15 A.5.3.15). The step's values never reach the audit, so the object
// is the step's id.
func (c *Converter) procedure(e *v1.AuditEntry, r rule) *auditMessage {
	m := c.newMessage(event(evProcedureRecord, r.action, e))
	m.Participants = []activeParticipant{c.requestor(e), c.app(false, roleApplication)}
	m.Objects = []participantObject{{IDType: idStep, Name: "procedure", ID: token(e.GetObject()), TypeCode: "2", TypeRole: "18", Details: keep(e, "modality")}}
	return m
}

// alert builds Security Alert for a change of keys, grants or configuration
// (PS3.15 A.5.3.11).
func (c *Converter) alert(e *v1.AuditEntry, r rule) *auditMessage {
	method := shortMethod(e.GetMethod())
	m := c.newMessage(event(evSecurityAlert, actExecute, e, r.alert))
	reporter := c.app(false, roleApplication)
	performer := c.requestor(e)
	performer.IsRequestor = false
	m.Participants = []activeParticipant{reporter, performer}
	scope := "the installation"
	if t := e.GetTenant(); t != "" {
		scope = "tenant " + t
	}
	subject := participantObject{IDType: idObject, Name: token(method), ID: token(e.GetObject()), TypeCode: "2", TypeRole: "13"}
	if r.alert == etUserSecurityAttr || r.alert == etSecurityRoles {
		subject.IDType = idKey
	}
	subject.Details = append([]valuePair{pair("Alert Description", method+" in "+scope)}, keep(e, "old_role", "new_role")...)
	m.Objects = []participantObject{subject}
	return m
}

// nodeAuthAlert builds the Security Alert of an association refused to a
// caller no rule of the receiver lists.
func (c *Converter) nodeAuthAlert(e *v1.AuditEntry) *auditMessage {
	d := e.GetDetails()
	m := c.newMessage(event(evSecurityAlert, actExecute, e, etNodeAuth))
	performer := activeParticipant{UserID: "AETITLES=" + token(d["calling_ae"])}
	accessPoint(&performer, e.GetClientAddress())
	m.Participants = []activeParticipant{c.app(false, roleApplication), performer}
	nodeID := "-"
	if performer.AccessPointID != "" {
		nodeID = performer.AccessPointID
	}
	m.Objects = []participantObject{{IDType: idNodeID, Name: token(e.GetObject()), ID: nodeID, TypeCode: "2", TypeRole: "13",
		Details: []valuePair{pair("Alert Description", "an association was refused: the caller is not one the receiver lists")}}}
	return m
}

// restrictedAlert builds the Security Alert of a masked key refused a field
// it may not have.
func (c *Converter) restrictedAlert(e *v1.AuditEntry, method string) *auditMessage {
	m := c.newMessage(event(evSecurityAlert, actExecute, e, etRestrictedUse))
	performer := c.requestor(e)
	performer.IsRequestor = false
	m.Participants = []activeParticipant{c.app(false, roleApplication), performer}
	m.Objects = []participantObject{{IDType: idObject, Name: token(method), ID: token(strOr(e.GetObject(), method)), TypeCode: "2", TypeRole: "13",
		Details: []valuePair{pair("Alert Description", "a masked key was refused a field it may not have: "+method)}}}
	return m
}

// loginFailed builds User Authentication for a request that was refused
// (PS3.15 A.5.3.12): the key is refused or the caller has no key; a request
// that came with a good key is not a login and has no message.
func (c *Converter) loginFailed(e *v1.AuditEntry) *auditMessage {
	m := c.newMessage(event(evUserAuthentication, actExecute, e, etLogin))
	m.Participants = []activeParticipant{c.requestor(e), c.app(false, roleApplication)}
	return m
}

// auditUsed builds Audit Log Used (PS3.15 A.5.3.2): the log is identified by
// a URI of the installation and the tenant.
func (c *Converter) auditUsed(e *v1.AuditEntry, r rule) *auditMessage {
	m := c.newMessage(event(evAuditLogUsed, r.action, e))
	m.Participants = []activeParticipant{c.requestor(e), c.app(false, roleApplication)}
	log, name := "installation", "audit log of the installation"
	if t := e.GetTenant(); t != "" {
		log, name = t, "audit log of tenant "+t
	}
	m.Objects = []participantObject{{IDType: idURI, Name: token(name), ID: token("nopacs:audit:" + c.opt.InstallationID + ":" + log), TypeCode: "2", TypeRole: "3"}}
	return m
}

// appActivity builds Application Activity for a start or a stop of the server
// (PS3.15 A.5.3.1).
func (c *Converter) appActivity(e *v1.AuditEntry, typ codedValue) *auditMessage {
	m := c.newMessage(event(evApplicationActivity, actExecute, e, typ))
	m.Participants = []activeParticipant{c.app(true, roleApplication)}
	return m
}

// strOr returns s, or other when s is empty.
func strOr(s, other string) string {
	if s != "" {
		return s
	}
	return other
}
