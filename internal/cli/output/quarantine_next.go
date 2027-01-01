// SPDX-License-Identifier: Apache-2.0

package output

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// QuarantineNext says in plain words what a person can do next with a
// quarantined file of the tenant: the exact commands, and the setting or
// profile change that must come first, for the reason and details the record
// holds. It never promises that a release works where the cause is still
// there: a release runs the file through the pipeline again, so a file whose
// cause remains is held again under a new record. A file already decided has
// no next step, and one whose bytes are not held (so a release is refused) is
// pointed to a reject. The commands and the interactive program share it, so
// a step is never worded two ways. Every value taken from the record is
// cleaned before it is put in a command.
func QuarantineNext(tenant string, f *v1.QuarantinedFile) string {
	switch f.GetState() {
	case v1.QuarantineState_QUARANTINE_STATE_RELEASED:
		return "none: the file was released and ran through the pipeline again; a file whose cause remained is held under a new record."
	case v1.QuarantineState_QUARANTINE_STATE_REJECTED:
		return "none: the file was rejected; its bytes were removed and its record stays."
	}
	n := nextSteps{tenant: Clean(tenant), id: Clean(f.GetId()), receiver: Clean(f.GetReceiver()), f: f}
	text, releasable := n.words()
	if !releasable {
		return text
	}
	if !f.GetContentKept() {
		return "its bytes are not held, so a release is refused. Ask the sender to send the file again, then close this record: " + n.reject() + "."
	}
	return text
}

// nextSteps holds the cleaned names the commands of one next step are
// written with.
type nextSteps struct {
	tenant, id, receiver string
	f                    *v1.QuarantinedFile
}

// detail is one detail of the record, cleaned, or "" when it holds none.
func (n nextSteps) detail(key string) string { return Clean(n.f.GetDetails()[key]) }

// release is the command that releases the file.
func (n nextSteps) release() string { return "nopacs quarantine release " + n.tenant + " " + n.id }

// reject is the command that rejects the file.
func (n nextSteps) reject() string {
	return "nopacs quarantine reject " + n.tenant + " " + n.id + ` --reason "why"`
}

// afterMend is the ending of a step that mends the cause first.
func (n nextSteps) afterMend() string {
	return "Then release it (" + n.release() + "); if the cause is still there it is held again under a new record. If the file should not be archived, reject it (" + n.reject() + ")."
}

// onlyReject is the ending of a step for a file that no release can mend.
func (n nextSteps) onlyReject(why string) string {
	return why + " Reject it (" + n.reject() + ")."
}

// words is the step for the record's reason, and whether the step ends in a
// release (so it needs the bytes the record may not hold).
func (n nextSteps) words() (string, bool) {
	r := n.f.GetReason()
	switch r {
	case v1.QuarantineReason_QUARANTINE_REASON_NOT_DICOM:
		why := "The bytes are not a DICOM file"
		if o := n.detail("offset"); o != "" {
			why += " (reading stopped at byte " + o + ")"
		}
		return n.onlyReject(why + ", and a release would read the same bytes again. Check what the sender sent and have it send a valid file."), false
	case v1.QuarantineReason_QUARANTINE_REASON_SOP_CLASS_NOT_ACCEPTED:
		class := orWord(n.detail("sop_class_uid"), "its SOP class")
		return "The receiver does not accept SOP class " + class + ". If it should, add the class with `nopacs receiver update " + n.tenant + " " + n.receiver +
			" --sop-class " + class + "`. That flag replaces the receiver's whole list, so look first with `nopacs receiver show " +
			n.tenant + " " + n.receiver + "`: if it lists classes, repeat the flag for each of them; if it says the server's default set, naming a class replaces that set (every storage class the server knows but objects of no patient, DICOS and DICONDE) with only the classes you name, so name every class the receiver should take. A release before that holds the file again. " + n.afterMend(), true
	case v1.QuarantineReason_QUARANTINE_REASON_TOO_LARGE:
		limit := orWord(n.detail("limit"), "its limit")
		return "The file is larger than the receiver's limit (" + limit + " bytes). Its bytes were not kept, so it cannot be released, and the sender still holds it. If the receiver should take files this size, raise it with `nopacs receiver update " +
			n.tenant + " " + n.receiver + " --max-file-size SIZE` and have the sender send the file again. Close this record with `" + n.reject() + "`.", false
	case v1.QuarantineReason_QUARANTINE_REASON_BAD_UID:
		return n.onlyReject("A UID the archive needs (" + orWord(n.detail("attribute"), "one of its UIDs") + ", " + orWord(n.detail("fault"), "faulty") +
			") is not valid, and a release reads the same bytes again. The sender has to send a corrected file."), false
	case v1.QuarantineReason_QUARANTINE_REASON_BAD_LABEL:
		switch n.detail("fault") {
		case "given_labels_not_accepted":
			return "The file is of a study prepared with labels a caller gave, and the receiver " + n.receiver + " does not accept given labels (its accept_given_labels is off). Turn that on for the receiver if it should file prepared studies; at one that de-identifies the labels are kept as they were typed, so none may name a patient. Or remove the prepared study, whose files the naming rule then names. " + n.afterMend(), true
		}
		return "The receiver's naming rule could not make a " + orWord(n.detail("label"), "patient, study or series") + " label from this file (" + orWord(n.detail("fault"), "no label") +
			"). Change the rule with `nopacs receiver update " + n.tenant + " " + n.receiver + " --naming-patient ...` (or --naming-study, --naming-series, --naming-extract; try it first with `nopacs receiver naming test`), or have the sender fix the file. " + n.afterMend(), true
	case v1.QuarantineReason_QUARANTINE_REASON_LABEL_CONFLICT:
		if c := n.detail("correction"); c != "" {
			return "A correction that has not ended holds the label or UID this file needs. Wait for it to end (`nopacs correction show " + n.tenant + " " + c + "`). " + n.afterMend(), true
		}
		switch n.detail("fault") {
		case "patient_relabeled":
			return "The patient of the prepared study this file is of was given another label, or merged into another patient, while the file was being archived. Release it (" + n.release() + "): it is then archived under the patient's label of now. If the file should not be archived, reject it (" + n.reject() + ").", true
		case "patient_deidentified":
			return "The patient this file would be archived under was prepared, and the patient's files were de-identified, while the receiver " + n.receiver + " archives as received: beside them the file would show the name and dates the others no longer carry. Release it through a receiver that de-identifies (" + n.release() + " --receiver NAME), or prepare its study under another patient. " + n.afterMend(), true
		case "two_prepared_studies":
			return "Two prepared studies match this file's Study Instance UID, one as received and one as a de-identifying receiver archives it, so neither is chosen. Remove the one that is wrong. " + n.afterMend(), true
		case "held_by_prepared_study":
			return "The study label the naming rule made for this file is kept for another study, prepared and still waiting for its files. Remove that prepared study, wait until it expires, or change the receiver's naming rule so the labels differ. " + n.afterMend(), true
		}
		return "The label made for this file (" + orWord(n.detail("fault"), "a conflict") + ") is held by another " + orWord(n.detail("label"), "patient, study or series") +
			". Relabel the one that holds it with `nopacs correction relabel " + n.tenant + " <patient>[/<study>[/<series>]] --label LABEL --reason TEXT`, or change the receiver's naming rule so the labels differ. " + n.afterMend(), true
	case v1.QuarantineReason_QUARANTINE_REASON_DIFFERENT_FILE:
		return "The archive holds a different file under this SOP Instance UID, and a release would hold this one again. If this is the corrected file, put it in place of the archived instance with `nopacs correction replace " +
			n.tenant + " " + n.id + ` --reason "why"` + "`; the old revision is kept until the correction is purged. Otherwise reject it (" + n.reject() + ").", false
	case v1.QuarantineReason_QUARANTINE_REASON_UID_ELSEWHERE:
		return n.onlyReject("The archive holds this SOP Instance UID under study " + orWord(n.detail("study_instance_uid"), "another study") + " and series " + orWord(n.detail("series_instance_uid"), "another series") +
			"; a UID is unique in a tenant, so a release would hold the file again. Have the sender send it under a new UID if it is a different object."), false
	case v1.QuarantineReason_QUARANTINE_REASON_STORAGE_REFUSED:
		return "The storage " + orWord(n.detail("storage"), "it was written to") + " refused the write (" + orWord(n.detail("fault"), "no answer") + "). Check it with `nopacs storage test " + n.tenant + " " + orWord(n.detail("storage"), "NAME") +
			"` and `nopacs storage status " + n.tenant + "`, and mend it. " + n.afterMend(), true
	case v1.QuarantineReason_QUARANTINE_REASON_READ_BACK_MISMATCH:
		return "What the storage " + orWord(n.detail("storage"), "it was written to") + " returned differs from what was written, so the copy in the incoming area is the one kept. Check the storage (`nopacs storage test " + n.tenant + " " + orWord(n.detail("storage"), "NAME") +
			"`) for a fault in its disk or network. " + n.afterMend(), true
	case v1.QuarantineReason_QUARANTINE_REASON_HEADER_TOO_LARGE:
		return "The file's header is longer than the server reads (" + orWord(n.detail("limit"), "its limit") + " bytes). Raise the setting with `nopacs setting set receiver.header-limit SIZE` (1MiB to 4GiB). " + n.afterMend(), true
	case v1.QuarantineReason_QUARANTINE_REASON_INCOMING_LOST:
		return "Its copy was removed from the incoming area outside the server, so no bytes are left and it cannot be released. Ask the sender to send it again, and close this record with `" + n.reject() + "`.", false
	case v1.QuarantineReason_QUARANTINE_REASON_UID_MISMATCH:
		return "Its whole header gives " + orWord(n.detail("attribute"), "a UID") + " other than the first bytes of the file did, and a file is never placed by what its first bytes did not say. A release places it by its whole header: `" + n.release() +
			"`. If the sender is at fault, reject it (" + n.reject() + ").", true
	case v1.QuarantineReason_QUARANTINE_REASON_DEID_FAILED:
		return n.deidFailed()
	case v1.QuarantineReason_QUARANTINE_REASON_RESIDUAL_VALUE:
		if p := n.detail("path"); p == "patient" || p == "study" {
			return "The " + p + " label holds " + withArticle(orWord(n.detail("kind"), "value")) + " the profile removes from the file, so the file was never archived under it. If its study was prepared with that label, give it one that names nobody (`nopacs prepared " + p + " update`, with --label). If the receiver's naming rule made the label, change the rule. " + n.afterMend(), true
		}
		return "The check after de-identification found " + withArticle(orWord(n.detail("kind"), "value")) + " the profile removes still in the file" + at(n.detail("path")) + ", so it was never archived. " + n.profileFix(), true
	case v1.QuarantineReason_QUARANTINE_REASON_PROFILE_REFUSED:
		return "A rule of the receiver's profile" + rule(n.detail("rule")) + " says to quarantine a file like this one. If that is wanted, reject it (" + n.reject() + "). If not, " + lowerFirst(n.profileFix()), true
	case v1.QuarantineReason_QUARANTINE_REASON_UNROUTED:
		return n.unrouted()
	case v1.QuarantineReason_QUARANTINE_REASON_BURNED_IN_RISK:
		return n.burnedIn(), true
	case v1.QuarantineReason_QUARANTINE_REASON_WAS_DELETED:
		if n.f.GetContentKept() {
			return "The patient label its study was prepared with is one a person deleted (correction " + orWord(n.detail("correction"), "of the record") + "). A label alone does not prove the file is of that patient, so its bytes were kept. If the label may be used again, an admin allows it with `nopacs correction allow " +
				n.tenant + " " + orWord(n.detail("correction"), "<correction>") + ` --patient LABEL --reason "why"` + "` (after the delete is purged). " + n.afterMend(), true
		}
		return "It matches data a person deleted (correction " + orWord(n.detail("correction"), "of the record") + "), so it was held and its bytes were not kept; it cannot be released. If the deleted value may arrive again, an admin allows it with `nopacs correction allow " +
			n.tenant + " " + orWord(n.detail("correction"), "<correction>") + ` (--patient LABEL | --study UID | --series UID | --instance UID) --reason "why"` +
			"` (after the delete is purged) and the sender sends the file again. Close this record with `" + n.reject() + "`.", false
	case v1.QuarantineReason_QUARANTINE_REASON_WAS_REJECTED:
		return "It is an instance a sender's rejection note (IHE IOCM) took back (correction " + orWord(n.detail("correction"), "of the record") +
			"), so it was held and its bytes were not kept; it cannot be released. If the note was a mistake, undo it with `nopacs rejection undo " + n.tenant +
			` <rejection> --reason "why"` + "` (`nopacs rejection list " + n.tenant + "` names it) and the sender sends the file again. Close this record with `" + n.reject() + "`.", false
	case v1.QuarantineReason_QUARANTINE_REASON_REPAIRS_DAMAGED:
		return "It is the same file as an archived instance a scrub marked damaged (finding " + orWord(n.detail("finding"), "of the record") + "). Put it in place of that instance with `nopacs correction replace " + n.tenant + " " + n.id +
			` --reason "why"` + "`, which clears the damage mark. Otherwise reject it (" + n.reject() + ").", false
	case v1.QuarantineReason_QUARANTINE_REASON_RECORD_REFUSED:
		return "The database refused the file's record as not valid, which a retry does not change, so it was held with its bytes. Find what refused it (the record carries no details; ask whoever runs the server), mend it, then release it (" +
			n.release() + "); if it is refused again it is held again. If it cannot be mended, reject it (" + n.reject() + ").", true
	case v1.QuarantineReason_QUARANTINE_REASON_LANDING_UNFINISHED:
		if n.detail("cause") == "no_pixel_data" {
			return n.onlyReject("Released, this file was checked again and is an image (it has Rows) with no pixel data: its pixels never arrived before the server stopped, and a release would hold it again. Have the sender send it again."), false
		}
		return "The server found this file at its start still under the name it had while being written, on a system where a power loss can undo the rename made before the sender was answered. Its sender may have been told it was kept, or may never have finished sending it, and a file cut between two elements reads as a whole one, so the server did not archive it. Look at it with `nopacs quarantine show " +
			n.tenant + " " + n.id + " --header`: its size, its elements, and for an image its Pixel Data. If it is whole, release it (" + n.release() +
			"): it is checked as a file just received, archived when it passes and held again when it does not, an image whose pixel data never arrived among them. A file that is not an image, or one cut after its pixels, passes that check, so a release is your judgment that the file is whole: look first. If it is cut short, reject it (" + n.reject() + ") and have the sender send it again.", true
	case v1.QuarantineReason_QUARANTINE_REASON_JOIN_REFUSED:
		return "Its receiver joins an application's results to the archived study they were made from, and could not join this file (" + orWord(n.detail("cause"), "no cause recorded") +
			"): study_unknown is a study the tenant does not hold, study_as_received one that holds data archived as received, instance_exists a SOP Instance UID the tenant holds already, too_many_uids a file of more than 1000 UIDs, no_identity a study that keeps no patient identity, rejection_note a rejection note, which is never joined. Its sender was answered a failure, unless the cause was found only after the file was received (too_many_uids, rejection_note). " +
			"To file it as a new study, every UID remapped as for any file, release it (" + n.release() + "); otherwise reject it (" + n.reject() + ").", true
	case v1.QuarantineReason_QUARANTINE_REASON_DEFACE_FAILED:
		return "Its series must have the face removed (deface required) and could not (" + orWord(n.detail("cause"), "no cause recorded") +
			"); head_not_found_in_view is a wide view, or a series labeled as another part, that may hold a head which cannot be told from the rest, or more than one, and a masked key reads it as fit_too_poor" +
			"; face_left is a head whose face was filled and still showed part of itself or of an ear in the result; outside_proven_size is a head smaller than face removal is proven on, or a patient under 13 by the age in the file, which a masked key reads as fit_too_poor" +
			"; not_a_volume, which a masked key reads, is a scout image or a part of a series too short; localizer is a scout image, held alone while the rest of its series is defaced and archived, since a scout cannot be defaced and may show the profile of the face; contours_reference_defaced is an RT Structure Set drawn on a defaced series, whose outline draws the face; contours_unreadable is an RT Structure Set whose references to its series cannot be checked, so it is held as if drawn on a defaced one; awaiting_series is a part too short to be a volume, " +
			"defaced with the rest of its series when the rest arrives; awaiting_referenced_series is an RT Structure Set whose series is not archived yet, or has images still held, decided when that series comes. A release runs defacing again, with the other held parts of its series, and holds them again if it still cannot. " +
			"To archive it as it came, with its face, an admin of the installation releases it with `--undefaced --reason TEXT` (`nopacs quarantine release " + n.tenant + " " + n.id +
			" --undefaced --reason TEXT`), which is audited; otherwise reject it (" + n.reject() + ").", true
	}
	return "This client does not know this reason. Read the details above, then release the file (" + n.release() + ") once the cause is mended, or reject it (" + n.reject() + ").", true
}

// profileFix is the step for a cause that lies in the receiver's profile.
func (n nextSteps) profileFix() string {
	return "Change the profile so it handles that element: make a new version with `nopacs profile create " + n.tenant + " NAME ...`, and try it on this file with `nopacs profile try " + n.tenant + " --profile NAME@VERSION --record " + n.id +
		"`. " + n.useProfile() + " " + n.cleanup()
}

// useProfile is the step that runs a held file through a fixed profile
// version: a release that names it, or the receiver given it for the files
// that follow (the server asks for a trial of the version first).
func (n nextSteps) useProfile() string {
	return "Release the file with that version (`" + n.release() + " --profile NAME@VERSION`, which needs admin), or give the version to the receiver for the files that follow (`nopacs receiver try-profile " +
		n.tenant + " " + n.receiver + " --profile NAME@VERSION`, then `nopacs receiver update " + n.tenant + " " + n.receiver + " --profile NAME@VERSION`) and release it."
}

// cleanup is the ending of a step that mends a profile: what a cause that
// remains does, and the way out.
func (n nextSteps) cleanup() string {
	return "If the cause is still there the file is held again under a new record. To discard it, reject it (" + n.reject() + ")."
}

// templateCommand is the command that adds a pixel template for the device
// of the record, with the manufacturer and model it holds when it holds them.
func (n nextSteps) templateCommand() string {
	m, mo := shellWord(n.f.GetDeviceManufacturer(), "M"), shellWord(n.f.GetDeviceModel(), "M")
	return "`nopacs deid template create " + n.tenant + " --manufacturer " + m + " --model " + mo + " --rows N --columns N --rect x,y,w,h` (the rows and columns are in `nopacs quarantine show " +
		n.tenant + " " + n.id + " --header --show-values`, which is audited)"
}

// shellWord is v inside double quotes for a command, with the characters a
// shell would read removed, or the placeholder when v is empty.
func shellWord(v, placeholder string) string {
	v = strings.NewReplacer(`"`, "", `\`, "", "$", "", "`", "").Replace(Clean(v))
	if v == "" {
		return placeholder
	}
	return `"` + v + `"`
}

// deidFailed is the step for a file the profile could not process, by the
// fixed cause the record names.
func (n nextSteps) deidFailed() (string, bool) {
	cause := n.detail("cause")
	head := "The receiver's profile could not process the file, so it was never archived"
	if p := n.detail("path"); p != "" {
		head += " (at " + p + ")"
	}
	if r := n.detail("rule"); r != "" {
		head += " (rule " + r + ")"
	}
	head += ". "
	switch cause {
	case "no_profile":
		return head + "The receiver names no profile now. Name one with `nopacs receiver try-profile " + n.tenant + " " + n.receiver + " --profile NAME@VERSION`, then `nopacs receiver update " + n.tenant + " " + n.receiver + " --profile NAME@VERSION`. " + n.afterMend(), true
	case "recorded_as_received":
		return head + "It arrived while the receiver archived as received, and the receiver de-identifies now. A release checks it again as a file that just arrived, so it is de-identified: `" + n.release() + "`.", true
	case "pixels_too_large":
		return head + "The decoded image is larger than the setting deid.pixel-limit. Raise it with `nopacs setting set deid.pixel-limit SIZE` (up to 64GiB; the server holds the image in memory). " + n.afterMend(), true
	case "no_pixel_template":
		return head + "A pixel rule fills by the tenant's template for the device and size, and none fits" + n.deviceText() + ". Add one with " + n.templateCommand() + ". " + n.afterMend(), true
	case "patient_mismatch":
		return head + "Its patient label differs from the one its study is filed under, because one file of the study carries another Patient ID or Issuer of Patient ID; or its study was prepared under a patient whose files are of another person, compared by Patient ID and issuer, and by the receiver's namespace when the file names no issuer. Have the sender send it again with the issuer the study's files carry; a release holds it again unless it now agrees. " +
			"Two causes are not the sender's. The same person's files that came through a receiver of another namespace count as another person's: send it through a receiver of the namespace the first files came through. " +
			"And a study prepared under a patient merged into another since is compared with the patient it was merged into: if it is still of the person of its own files, remove the prepared study, prepare it again under a patient of its own, and release the file; the two can be merged once it is archived. " + n.afterMend(), true
	case "pixels_unsupported", "pixels_undecodable", "frames_mismatch", "unreadable", "unwritable":
		return head + "The file itself cannot be read or its pixels cannot be worked on (" + cause + "), and a release reads the same bytes again. Have the sender send a corrected file, or change the profile (" +
			"`nopacs profile create " + n.tenant + " NAME ...`, then release with `--profile NAME@VERSION`). To discard it, reject it (" + n.reject() + ").", true
	}
	why := map[string]string{
		"no_patient":            "A date is shifted by the patient, and the file has no Patient ID to find the shift by. Have the sender include one, or change the profile.",
		"lookup_missing":        "A lookup table of the profile holds no code for a value, and its rule says to quarantine. Add the code to the table in a new profile version.",
		"bad_value":             "A value the profile reads or writes is not valid for its VR. Have the sender fix the file, or change the rule.",
		"profile_unusable":      "The profile version cannot run in this version of the server. Make a new version of the profile, or use a server that can run it.",
		"uid_not_remapped":      "The profile leaves a Study, Series or SOP Instance UID other than the keyed remapping the server places the file by. Make a new profile version that remaps it.",
		"pixel_region_outside":  "A pixel rule's rectangle lies wholly outside this image. Correct the rectangle of the rule or of the template.",
		"pixel_text_unsearched": "Its compressed pixel data has segments the text search does not cover, and the profile holds such images. Change the profile or reject the file.",
		"detect_implausible":    "The detector found regions covering more of the picture than text does. Look at the image, then change the profile or reject the file.",
	}[cause]
	if why == "" {
		why = "The cause is " + orWord(cause, "not named") + ". Mend what it names in the profile or the file."
	}
	return head + why + " Make the fix in a new profile version. " + n.useProfile() + " " + n.cleanup(), true
}

// unrouted is the step for a file no route placed.
func (n nextSteps) unrouted() (string, bool) {
	switch n.detail("cause") {
	case "receiver_removed":
		return n.onlyReject("The receiver it came to was removed before its study was in the catalog, and no other receiver can name its patient, so every release holds it again. Have the sender send it again through a receiver that exists."), false
	case "study_elsewhere":
		return "Another reception archived this study on another storage while this one was in flight. A release puts the file with the study on the storage that holds it: `" + n.release() + "`.", true
	case "route_unusable":
		return "The route " + orWord(n.detail("route"), "that applies") + " could not be evaluated. Fix it (`nopacs route get " + n.tenant + " " + n.receiver + "`, then `nopacs route create " + n.tenant + " " + n.receiver +
			" FILE --activate`), or release naming the storage the study goes to (`" + n.release() + " --storage NAME`).", true
	}
	return "No route chose where the study goes, and the rule set holds what none chooses. Add a route that covers it (`nopacs route create " + n.tenant + " " + n.receiver + " FILE --activate`), or release naming the storage the study goes to (`" +
		n.release() + " --storage NAME`). " + "To discard it, reject it (" + n.reject() + ").", true
}

// burnedIn is the step for an image whose pixels may carry burned-in text and
// that no pixel rule of the receiver's profile covers.
func (n nextSteps) burnedIn() string {
	why := map[string]string{
		"burned_in_annotation": "it says it carries burned-in annotation (Burned In Annotation is YES)",
		"secondary_capture":    "it is a secondary capture image, and Burned In Annotation is not NO",
		"sop_class":            "its SOP class is one commonly drawn on (ultrasound, visible light, ophthalmic), and Burned In Annotation is not NO",
		"modality":             "its modality is one commonly drawn on, and Burned In Annotation is not NO",
		"slide_label":          "it is a whole slide's label or overview image",
	}[n.detail("cause")]
	if why == "" {
		why = "its pixels may carry burned-in text"
	}
	return "The image may carry burned-in text (" + why + "), and no pixel rule of the receiver's profile covers it, so it was never archived. To archive it: (1) add the template for this device and image size" + n.deviceText() +
		" with " + n.templateCommand() + "; (2) make a profile version with a `redactByTemplate` pixel rule (or a `redact` rule with its own rectangles) with `nopacs profile create " + n.tenant + " NAME --document FILE`; (3) " +
		lowerFirst(n.useProfile()) + " Check the archived image with a second tool. " + n.cleanup()
}

// deviceText words the device of the record for a step, or "" when the
// record keeps none.
func (n nextSteps) deviceText() string {
	m, mo := Clean(n.f.GetDeviceManufacturer()), Clean(n.f.GetDeviceModel())
	if m == "" && mo == "" {
		return ""
	}
	return " (" + m + " / " + mo + ")"
}

// orWord is s, or the word when s is empty.
func orWord(s, word string) string {
	if s == "" {
		return word
	}
	return s
}

// withArticle puts "a" or "an" before a lowercase word by its first letter; a
// word in u takes "a", as "a uid" does.
func withArticle(word string) string {
	if word != "" && strings.ContainsRune("aeio", rune(word[0])) {
		return "an " + word
	}
	return "a " + word
}

// at words where in the data set a value was found, or "" when unknown.
func at(path string) string {
	if path == "" {
		return ""
	}
	return " at " + path
}

// rule words the rule of a profile a record names, or "" when it names none.
func rule(name string) string {
	if name == "" {
		return ""
	}
	return " (" + name + ")"
}

// lowerFirst lowercases the first letter of s, so a sentence can follow "If
// not,".
func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}
