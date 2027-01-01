// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// quarantineWhy says in a sentence why a file was held and what usually puts it
// right, for each reason the server gives; a reason this client does not know
// gets the details of the record instead.
func quarantineWhy(r v1.QuarantineReason) string {
	switch r {
	case v1.QuarantineReason_QUARANTINE_REASON_NOT_DICOM:
		return "the bytes are not a DICOM file; check what the sender sent, then reject it"
	case v1.QuarantineReason_QUARANTINE_REASON_SOP_CLASS_NOT_ACCEPTED:
		return "its kind of image is not one the receiver accepts; allow the class on the receiver, then release it"
	case v1.QuarantineReason_QUARANTINE_REASON_TOO_LARGE:
		return "it is larger than the receiver takes; its bytes were not kept and the sender still has it"
	case v1.QuarantineReason_QUARANTINE_REASON_BAD_UID:
		return "a UID the archive needs is missing or malformed; the sender has to fix the file"
	case v1.QuarantineReason_QUARANTINE_REASON_BAD_LABEL:
		return "it could not be given a label: the receiver's naming rule makes none from it, or the receiver does not take the labels its study was prepared with; change the receiver or fix the file"
	case v1.QuarantineReason_QUARANTINE_REASON_LABEL_CONFLICT:
		return "the label it needs is held by another patient, study or series, by a correction not ended or by a prepared study; relabel one, or wait for what holds it, then release it"
	case v1.QuarantineReason_QUARANTINE_REASON_DIFFERENT_FILE:
		return "the archive already holds a different file under this SOP Instance UID; it can only be rejected"
	case v1.QuarantineReason_QUARANTINE_REASON_UID_ELSEWHERE:
		return "the archive holds this SOP Instance UID under another study or series; a UID is unique"
	case v1.QuarantineReason_QUARANTINE_REASON_STORAGE_REFUSED:
		return "the storage refused the write; fix the storage (status), then release it"
	case v1.QuarantineReason_QUARANTINE_REASON_READ_BACK_MISMATCH:
		return "what the storage returned differs from what was sent; check the storage, then release it"
	case v1.QuarantineReason_QUARANTINE_REASON_HEADER_TOO_LARGE:
		return "its header is longer than the server reads; raise receiver.header-limit, then release it"
	case v1.QuarantineReason_QUARANTINE_REASON_INCOMING_LOST:
		return "its copy was lost from the incoming area; there are no bytes to release"
	case v1.QuarantineReason_QUARANTINE_REASON_UID_MISMATCH:
		return "its header disagrees with its first bytes about a UID; a release places it by the whole header"
	case v1.QuarantineReason_QUARANTINE_REASON_DEID_FAILED:
		return "the de-identification profile could not process it, so it was kept out; fix the profile, then release it"
	case v1.QuarantineReason_QUARANTINE_REASON_RESIDUAL_VALUE:
		return "a value the profile removes was found again in it; change the profile to clean it, then release it"
	case v1.QuarantineReason_QUARANTINE_REASON_PROFILE_REFUSED:
		return "a rule of the receiver's profile says to quarantine files like this one"
	case v1.QuarantineReason_QUARANTINE_REASON_UNROUTED:
		return "no routing rule chose where it goes; fix the rules or name a storage when releasing"
	case v1.QuarantineReason_QUARANTINE_REASON_BURNED_IN_RISK:
		return "its pixels may carry burned-in text and no pixel rule covers it; add a pixel template, then release it"
	case v1.QuarantineReason_QUARANTINE_REASON_DEFACE_FAILED:
		return "defacing was required and could not be done, or its result still showed part of the face, so it was kept out; check whether it is a head scan or a scout image of one, then release it, which an admin of the installation may do keeping the face"
	case v1.QuarantineReason_QUARANTINE_REASON_WAS_DELETED:
		return "it matches a file that was deleted on purpose; allow it with a correction, or reject it"
	case v1.QuarantineReason_QUARANTINE_REASON_WAS_REJECTED:
		return "a sender's rejection note took this instance back; undo the rejection if it was a mistake, or reject it"
	case v1.QuarantineReason_QUARANTINE_REASON_REPAIRS_DAMAGED:
		return "it is the same file as an archived instance a scrub marked damaged or missing, so sending it again can repair it; replace the instance with it, or reject it"
	case v1.QuarantineReason_QUARANTINE_REASON_RECORD_REFUSED:
		return "the database refused to record it, so its bytes are kept here; fix what the refusal names (see the record's details), then release it"
	case v1.QuarantineReason_QUARANTINE_REASON_JOIN_REFUSED:
		return "its receiver joins results to archived studies and could not join this one, so its sender was refused; release it to file it as a new study, or reject it"
	case v1.QuarantineReason_QUARANTINE_REASON_LANDING_UNFINISHED:
		return "it was found at a start still being written; its sender may have been told it was kept, or never finished it. Look at its header: release it when it is whole (an image with no pixel data is held again), reject it when it is cut short"
	}
	return "a reason this client cannot name; the record's details say more"
}

// canRelease says whether a held file can be released at all: its bytes must
// have been kept, and some reasons only allow a reject.
func canRelease(f *v1.QuarantinedFile) bool {
	switch f.GetReason() {
	case v1.QuarantineReason_QUARANTINE_REASON_TOO_LARGE, v1.QuarantineReason_QUARANTINE_REASON_DIFFERENT_FILE,
		v1.QuarantineReason_QUARANTINE_REASON_INCOMING_LOST:
		return false
	}
	return f.GetContentKept()
}

// decisionLines say what each of the two decisions on a held file does, in
// terms of what happens to the file and its record.
func decisionLines(f *v1.QuarantinedFile) (release, reject string) {
	release = "choose release in the actions: the file goes through the pipeline again as if it arrived now; if it passes it is archived, if not it is held again under a new record"
	if !canRelease(f) {
		release = "not possible for this file (its bytes were not kept, or this reason only allows a reject)"
	}
	reject = "d: its bytes are removed for good; the record stays with your reason; nothing already archived is touched"
	return release, reject
}

// reasonBars draws how many of the loaded files were held for each reason, as
// bars with the numbers beside them, the most frequent first.
func reasonBars(rows []row) []string {
	counts := map[string]int64{}
	for _, r := range rows {
		f, _ := r.ref.(*v1.QuarantinedFile)
		counts[output.QuarantineReason(f.GetReason())]++
	}
	items := make([]barItem, 0, len(counts))
	for k, n := range counts {
		items = append(items, barItem{k, n})
	}
	return barRows(items, barCells)
}

// quarantinePane is what the quarantine list says under its table: why the
// selected file is held and what each decision does, and a count of the loaded
// files by reason.
func quarantinePane(c *ctx, l listScreen, sel *row) []string {
	if sel == nil {
		return nil
	}
	f, _ := sel.ref.(*v1.QuarantinedFile)
	release, reject := decisionLines(f)
	ps := []pair{{"Why", quarantineWhy(f.GetReason())}, {"Release", release}, {"Reject", reject}}
	if len(l.rows) > 1 {
		bars := reasonBars(l.rows)
		ps = append(ps, pair{"By reason", strings.Join(bars[:min(len(bars), 2)], "   ") + "  (" + countText(len(l.rows), l.next != "") + " loaded)"})
	}
	return paneCard(c, l.paneRoom(c), f.GetId(), ps)
}

// receptionPane says under the receptions list what the selected reception
// brought, its files as a bar of those archived, and how the loaded
// receptions divide by step, as bars with numbers.
func receptionPane(c *ctx, l listScreen, sel *row) []string {
	if sel == nil {
		return nil
	}
	rc, _ := sel.ref.(*v1.Reception)
	n := rc.GetCounts()
	ps := []pair{{"Step", output.ReceptionStep(rc.GetStep())}, {"Receiver", rc.GetReceiver()}, {"Files", receptionFiles(n)}}
	if len(l.rows) > 1 {
		counts := map[string]int64{}
		for _, r := range l.rows {
			rc, _ := r.ref.(*v1.Reception)
			counts[output.ReceptionStep(rc.GetStep())]++
		}
		items := make([]barItem, 0, len(counts))
		for k, n := range counts {
			items = append(items, barItem{k, n})
		}
		bars := barRows(items, barCells)
		ps = append(ps, pair{"By step", strings.Join(bars[:min(len(bars), 2)], "   ") + "  (" + countText(len(l.rows), l.next != "") + " loaded)"})
	}
	return paneCard(c, l.paneRoom(c), rc.GetId(), ps)
}

// receptionFiles words what a reception brought: a bar of the files archived
// out of those received, then each count, the bar never the only signal.
func receptionFiles(n *v1.ReceptionCounts) string {
	v := num(n.GetFilesReceived()) + " received, " + num(n.GetFilesArchived()) + " archived, " +
		num(n.GetFilesDuplicate()) + " duplicate, " + num(n.GetFilesQuarantined()) + " quarantined"
	if n.GetFilesReceived() > 0 {
		v = percentBar(n.GetFilesArchived(), n.GetFilesReceived(), barCells) + " archived · " + v
	}
	return v
}
