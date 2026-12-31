// SPDX-License-Identifier: Apache-2.0

package tenant

// QuarantineReason is why a file was quarantined, from the API contract's
// fixed list. Its text is what a store keeps.
type QuarantineReason string

// The reasons.
const (
	QuarantineNotDICOM            QuarantineReason = "not_dicom"
	QuarantineSOPClassNotAccepted QuarantineReason = "sop_class_not_accepted"
	QuarantineTooLarge            QuarantineReason = "too_large"
	QuarantineBadUID              QuarantineReason = "bad_uid"
	QuarantineBadLabel            QuarantineReason = "bad_label"
	QuarantineLabelConflict       QuarantineReason = "label_conflict"
	QuarantineDifferentFile       QuarantineReason = "different_file"
	QuarantineUIDElsewhere        QuarantineReason = "uid_elsewhere"
	QuarantineStorageRefused      QuarantineReason = "storage_refused"
	QuarantineReadBackMismatch    QuarantineReason = "read_back_mismatch"
	// QuarantineHeaderTooLarge is a file whose header runs past the bound
	// the reader keeps to, so its UIDs could not be read. Unlike a file too
	// large, its bytes are kept, so a person can release or reject it.
	QuarantineHeaderTooLarge QuarantineReason = "header_too_large"
	// QuarantineIncomingLost is a file the store recorded whose copy in the
	// incoming area is gone when the pipeline came to read it: there are
	// no bytes left to keep, and the record says what was lost.
	QuarantineIncomingLost QuarantineReason = "incoming_lost"
	// QuarantineUIDMismatch is a file whose placing UIDs read from its
	// whole header differ from those its source read from its first bytes
	// to decide where it went (a STOW-RS part): a data set that repeats a
	// placing attribute or gives one out of the order of tags. Its bytes
	// are kept; a release places it by its whole header.
	QuarantineUIDMismatch QuarantineReason = "uid_mismatch"
	// QuarantineDeidFailed is a file its receiver's profile cannot
	// de-identify: a fixed cause (DeidCauses) under "cause", with the
	// element ("path") and rule ("rule") when there is one. Its original
	// bytes are kept; a release de-identifies it again.
	QuarantineDeidFailed QuarantineReason = "deid_failed"
	// QuarantineResidualValue is a file in which the check after
	// de-identification found a value the profile removed: the element,
	// "preamble" or "file" for bytes outside every element, or the label
	// ("patient", "study", "series"), under "path", and the kind of value
	// ("kind": ResidualKinds), never the value.
	QuarantineResidualValue QuarantineReason = "residual_value"
	// QuarantineProfileRefused is a file a rule of the profile quarantines
	// (its action is quarantine): the rule's name under "rule".
	QuarantineProfileRefused QuarantineReason = "profile_refused"
	// QuarantineBurnedInRisk is an image whose pixels may carry burned-in
	// text, by its header as received, that no pixel rule of its
	// receiver's profile matches: why it is at risk under "cause"
	// (BurnedInCauses). Its original bytes are kept; a release
	// de-identifies it again.
	QuarantineBurnedInRisk QuarantineReason = "burned_in_risk"
	// QuarantineUnrouted is a file of a study its receiver's routing did
	// not route: no route chose it and the routing holds what none
	// chooses ("cause" no_match), a route could not be evaluated ("cause"
	// route_unusable, "route" its name), or another reception of the study
	// made its study on another storage meanwhile ("cause"
	// study_elsewhere). Its bytes are kept; a
	// release names the storage (Release.Storage), or runs the routes
	// again.
	QuarantineUnrouted QuarantineReason = "unrouted"
	// QuarantineRepairsDamaged is a file whose SOP Instance UID and
	// received checksum are those of an archived instance a scrub marked
	// damaged or missing (Scrubbing): the same file sent again, which can
	// repair it. It is held, not ignored as a duplicate, so the repair is a
	// person's decision (a replace, which clears the mark); "finding" names
	// the finding that marked the instance.
	QuarantineRepairsDamaged QuarantineReason = "repairs_damaged"
	// QuarantineWasDeleted is a file of data a correction deleted: its SOP
	// Instance UID, Series Instance UID or Study Instance UID is one a
	// delete named, or its patient label is one a patient's delete named
	// (Corrections.DeletedMatches). It is held, not archived, so a consent
	// withdrawn is not undone by the next send; "correction" names the
	// delete it matched. Its bytes are not kept, but for a file that only the
	// patient label its study was prepared with matches: a label given does
	// not prove whose file it is.
	QuarantineWasDeleted QuarantineReason = "was_deleted"
	// QuarantineWasRejected is a file of data a rejection note hid
	// (Rejections), sent again: matched as was_deleted is, by a delete a
	// rejection made. It is held, its bytes not kept (IHE RAD TF-2
	// 4.66.4.2.3: instances hidden are not accepted again); "correction"
	// names the delete it matched. A retention-expired rejection's delete
	// stops matching once purged.
	QuarantineWasRejected QuarantineReason = "was_rejected"
	// QuarantineRecordRefused is a file whose received row the database
	// refused as not valid, which no retry changes: it is held, its bytes
	// kept, rather than tried again every retry interval for ever. A
	// release runs it through the pipeline again.
	QuarantineRecordRefused QuarantineReason = "record_refused"
	// QuarantineLandingUnfinished is a file found at start under the name
	// it had while being written, where a power loss can undo the rename
	// made before its sender was answered: it may be owed, or cut short,
	// and a file cut between two elements reads as whole, so it is held
	// with its bytes for a person rather than archived or removed.
	QuarantineLandingUnfinished QuarantineReason = "landing_unfinished"
	// LandingCauseNoPixelData is the "cause" of a landing_unfinished file
	// held again at its release: an image, by its Rows (0028,0010), that
	// holds no pixel data element (PS3.3 C.7.6.3), whose pixels never
	// arrived. A file held at start names no cause.
	LandingCauseNoPixelData = "no_pixel_data"
)

// DeidCauses are the causes a deid_failed record names: the
// de-identification engine's fixed causes (a date to shift and no patient,
// a lookup with no code, a value not of its VR, sequences too deep, a data
// set too large, the engine's own fault), and those of the pipeline around
// it: the file landed under a receiver that de-identifies and now names no
// profile, or its source required it de-identified (a transfer's copy of an
// instance archived as received) and its receiver archives as received
// (no_profile; its record is protected, so it is released only through a
// receiver that de-identifies), the file was recorded as received and its receiver
// de-identifies now (recorded_as_received), the profile version cannot run in this build
// (profile_unusable), the data set cannot be read or written for
// de-identification (unreadable, unwritable), and a profile that leaves a
// placing UID other than the keyed remapping the database holds
// (uid_not_remapped); those of the work on pixels (the decoded image past
// deid.pixel-limit, a layout that cannot be filled, frames that do not
// decode, more bytes of native pixels than the frames stated, a pixel
// rule's rectangle wholly outside the image, compressed
// segments that are not searched under a profile that holds them, a
// detector finding more than text covers, an image at risk of burned-in
// text that no pixel template of the tenant fits); and those of the check after de-identification,
// which could not judge the file: too large, too many values to search
// for, or unreadable to its end (a deflated file among them); and a file
// whose own patient label is not its study's patient (patient_mismatch),
// which would be shifted and hashed by another patient identity.
var DeidCauses = []string{"no_patient", "lookup_missing", "bad_value", "too_deep", "too_large", "internal",
	"no_profile", "recorded_as_received", "profile_unusable", "unreadable", "unwritable", "uid_not_remapped",
	"check_too_large", "check_too_many_needles", "check_unreadable",
	"pixels_too_large", "pixels_unsupported", "pixels_undecodable", "pixel_region_outside", "pixel_text_unsearched",
	"detect_implausible", "frames_mismatch", "patient_mismatch", "no_pixel_template"}

// BurnedInCauses are the causes a burned_in_risk record names: Burned In
// Annotation (0028,0301) is YES; the image is a secondary capture, of a
// SOP class or a modality commonly drawn on, and Burned In Annotation is
// not NO; or it is the label or overview image of a whole slide.
var BurnedInCauses = []string{"burned_in_annotation", "secondary_capture", "modality", "sop_class", "slide_label"}

// UnroutedCauses are the causes an unrouted record names: no route chose
// the study and the routing holds what none chooses, a route could not be
// evaluated, another reception of the study archived the study on another
// storage while this one was in flight, or the receiver was removed
// (UnroutedReceiverRemoved).
var UnroutedCauses = []string{"no_match", "route_unusable", "study_elsewhere", UnroutedReceiverRemoved}

// UnroutedReceiverRemoved is the cause of an unrouted record of a
// reception whose receiver was removed before its study was in the catalog: its
// patient would be named under the receiver's namespace, gone with it, and
// is never named under another (fail closed).
const UnroutedReceiverRemoved = "receiver_removed"

// ResidualKinds are the kinds of value a residual_value record names: a
// person's name, an identifier or any other text, a date, a UID, a term of
// one of the profile's text lists, and an encapsulated document not of text
// kept under a profile with lists, which the terms could not be searched in.
var ResidualKinds = []string{"name", "identifier", "date", "uid", "list_term", "list_unsearchable"}

// Valid reports whether r is one of the reasons.
func (r QuarantineReason) Valid() bool {
	_, ok := reasonDetails[r]
	return ok
}

// ReasonCount is how many held records give one reason
// (Pipeline.QuarantineReasons).
type ReasonCount struct {
	// Reason is the reason, as a store keeps it.
	Reason QuarantineReason
	// Files counts the records still held that give it.
	Files int64
}

// QuarantineState is what has been decided about a quarantined file.
type QuarantineState string

// The states.
const (
	QuarantineHeld     QuarantineState = "held"
	QuarantineReleased QuarantineState = "released"
	QuarantineRejected QuarantineState = "rejected"
)

// ReleaseMode is how a released file runs through the pipeline again.
type ReleaseMode string

// ReleaseAsIs runs it by the pipeline's rules now, the one mode of this
// version. Replacing an archived instance with a released file deletes
// archived data, which needs a recorded reason and proof of the copy that
// replaces it; it will be an operation of its own, not a mode of release.
const ReleaseAsIs ReleaseMode = "as_is"

// MaxQuarantineDetails bounds a record's details, the contract's.
const MaxQuarantineDetails = 16
