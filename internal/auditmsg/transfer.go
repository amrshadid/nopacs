// SPDX-License-Identifier: Apache-2.0

package auditmsg

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// The details of a DIMSE retrieve's entry that name what it planned: the
// studies by the archive's labels, "patient/study" joined by commas, as many
// as fit in one detail, and how many there were in all.
const (
	detailStudies      = "studies"
	detailStudiesTotal = "studies_total"
)

// retrievedStudies returns a Study participant object for each study a
// retrieve's entry names, then a Patient object for each of their patients,
// once each: PS3.15 A.5.3.7 lists the studies transferred (one or more) and
// their patient. The last study carries how many the retrieve planned in all
// (studies_total), so a message whose detail could not hold every study says
// that more were sent than it names.
func (c *Converter) retrievedStudies(e *v1.AuditEntry) []participantObject {
	var studies, patients []participantObject
	seen := map[string]bool{}
	for _, p := range strings.Split(e.GetDetails()[detailStudies], ",") {
		patient, study, ok := strings.Cut(strings.TrimSpace(p), "/")
		if !ok || patient == "" || study == "" || strings.Contains(study, "/") {
			continue
		}
		studies = append(studies, c.studyObject(e.GetTenant(), patient, study))
		if !seen[patient] {
			seen[patient] = true
			patients = append(patients, patientObject(patient))
		}
	}
	if len(studies) > 0 {
		studies[len(studies)-1].Details = keep(e, detailStudiesTotal)
	}
	return append(studies, patients...)
}

// stored builds the message of a STOW-RS request (PS3.18 10.5): DICOM
// Instances Transferred, Create (PS3.15 A.5.3.7), the key that sent the parts
// the source with the request's network address (ITI TF-2 3.20 names the
// source's address among a transfer's participants) and nopacs, by its
// receiver, the destination. The request's study is named only by the UID the
// caller sent, an original identifier the audit never keeps; the reception's
// own message (receptionEnded) names the study the parts joined, by its
// labels, once the reception ends. So the object here is the request, by its
// id, with its counts.
func (c *Converter) stored(e *v1.AuditEntry) *auditMessage {
	m := c.newMessage(event(evInstancesTransfer, actCreate, e))
	dst := c.app(false, roleDestination)
	dst.UserName = token(e.GetDetails()["receiver"])
	m.Participants = []activeParticipant{c.requestor(e, roleSource), dst}
	m.Objects = []participantObject{{IDType: idObject, Name: "STOW-RS request", ID: token(strOr(e.GetRequestId(), e.GetId())), TypeCode: "2", TypeRole: "3",
		Details: keep(e, "resource", "stored", "refused")}}
	return m
}

// gathered builds the message of a held part of a series that the server
// itself released into the reception of the rest of its series, to be defaced
// with it: DICOM Instances Accessed, Update (PS3.15 A.5.3.6), nopacs the one
// that acts, since no person or peer asked for it. A held part is known only
// by its original UIDs, which the audit never keeps, so the object is the held
// file's record, with its receiver and the cause it was held for; the study
// it joins is named by the reception's message when the reception ends.
func (c *Converter) gathered(e *v1.AuditEntry) *auditMessage {
	m := c.newMessage(event(evInstancesAccessed, actUpdate, e))
	m.Participants = []activeParticipant{c.app(true, roleApplication)}
	m.Objects = []participantObject{{IDType: idObject, Name: "held file", ID: token(e.GetObject()), TypeCode: "2", TypeRole: "3",
		Details: keep(e, "receiver", "cause")}}
	return m
}
