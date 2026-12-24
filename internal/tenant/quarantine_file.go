// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// QuarantinedFile is the record of one quarantined file.
type QuarantinedFile struct {
	// ID is the record's id, given by the caller.
	ID string
	// Reason is why it was quarantined.
	Reason QuarantineReason
	// Details are more about the reason, under the keys the reason allows.
	Details map[string]string
	// State is what has been decided. A record is held when made.
	State QuarantineState
	// Receiver names the receiver it arrived at.
	Receiver string
	// ReceptionID names its reception, empty when its study was not known.
	ReceptionID string
	// Caller is who sent it.
	Caller Caller
	// Size is its size in bytes as written, or read before the bound.
	Size int64
	// SHA256 is its checksum, zero when its content was not kept whole.
	SHA256 SHA256
	// KeptSHA256 is the checksum of the file held under its UID, for
	// QuarantineDifferentFile only.
	KeptSHA256 SHA256
	// The UIDs as received, each empty when it could not be read.
	SOPClassUID, SOPInstanceUID, StudyUID, SeriesUID, TransferSyntaxUID string
	// Incoming is where its bytes are in the incoming area, empty when
	// they were never kept.
	Incoming string
	// ContentKept says its bytes are held: true while held with Incoming
	// set, false once rejected.
	ContentKept bool
	// Quarantined is when it was quarantined.
	Quarantined time.Time
	// Decided is when it was released or rejected, zero while held.
	Decided time.Time
	// ReleaseMode, ReleaseReception, ReleaseReceiver and ReleaseReason are
	// set when it is released.
	ReleaseMode ReleaseMode
	// ReleaseReception is the reception its release joined.
	ReleaseReception string
	// ReleaseReceiver is the receiver its release ran through.
	ReleaseReceiver string
	// ReleaseStorage is the storage its release named (Release.Storage),
	// empty when it named none.
	ReleaseStorage string
	// ReleaseProfile is the profile version its release named
	// (Release.Profile), zero when it named none.
	ReleaseProfile ProfileRef
	// RejectReason is why it was rejected.
	RejectReason string
	// ReleaseReason is why it was released, as the person gave it; empty
	// when none was given or it was not released.
	ReleaseReason string
	// ReleasedFrom names the record whose release quarantined it again.
	ReleasedFrom string
	// Deidentified says the record was made at a receiver that
	// de-identifies: its placing UIDs are remapped and its checksum keyed
	// (as a received file's, ReceivedFile.Deidentified), and only its bytes
	// in the incoming area are the original's.
	Deidentified bool
	// Import, when not nil, is the import unit that handed in a file held
	// as it arrived (it never became a received file) and its path: the
	// store writes the arrival, decided quarantined, with the record
	// (Importing). Written only; a read answers nil.
	Import *ImportArrival
	// ImportJob and ImportPath name the import job that handed the file in
	// and its path under the root, empty for a file that came any other
	// way. Answered by a store, which sets them (Importing); ignored in a
	// write.
	ImportJob, ImportPath string
	// Device is the device that made the file, as its header said when it
	// was held, empty when the header was not read where it was held. It
	// holds a device's values only, never another value of the file.
	Device Device
}

// Device is a file's device: Manufacturer (0008,0070), Manufacturer's
// Model Name (0008,1090) and Station Name (0008,1010), each folded as a
// pixel template's key folds it (FoldTemplateText), so a held file is
// found by the device a template is written for. Each empty when the file
// names none. A device's values, not a patient's; still values of the file
// as received, which a profile may remove, so a masked key is answered
// none of them.
type Device struct {
	Manufacturer, Model, Station string
}

// DeviceOf returns the Device of the values as a file gives them: each
// folded, and one longer than MaxPixelTemplateText or not text left empty,
// so a record never carries what a template could not be written for.
func DeviceOf(manufacturer, model, station string) Device {
	fold := func(v string) string {
		v = FoldTemplateText(v)
		if len(v) > MaxPixelTemplateText || !validTemplateText(v) {
			return ""
		}
		return v
	}
	return Device{Manufacturer: fold(manufacturer), Model: fold(model), Station: fold(station)}
}

// Validate returns an Invalid error unless d is as DeviceOf makes one.
func (d Device) Validate() error {
	for _, v := range []string{d.Manufacturer, d.Model, d.Station} {
		if v != FoldTemplateText(v) || len(v) > MaxPixelTemplateText || !validTemplateText(v) {
			return invalid("a held file's device is folded text without control characters, at most " + strconv.Itoa(MaxPixelTemplateText) + " bytes each")
		}
	}
	return nil
}

// Cause is the record's fixed cause, its "cause" detail (a de-identification
// cause, a check's, a routing's), empty for a reason that carries none.
func (q QuarantinedFile) Cause() string { return q.Details["cause"] }

// Validate returns an Invalid error unless q can be recorded as a new held
// file.
func (q QuarantinedFile) Validate() error {
	if err := master.ValidateID("quarantine id", q.ID); err != nil {
		return err
	}
	allowed, ok := reasonDetails[q.Reason]
	if !ok {
		return invalid("a quarantine reason is one of the contract's codes")
	}
	if len(q.Details) > MaxQuarantineDetails {
		return invalid("a quarantine record has at most " + strconv.Itoa(MaxQuarantineDetails) + " details")
	}
	for k, v := range q.Details {
		check, ok := allowed[k]
		if !ok {
			return invalid("the detail " + strconv.Quote(k) + " is not one the reason " + string(q.Reason) + " carries")
		}
		if !check(v) {
			return invalid("the detail " + strconv.Quote(k) + " does not have the form its reason states")
		}
	}
	if q.State != "" && q.State != QuarantineHeld {
		return invalid("a quarantined file is recorded held")
	}
	if err := q.Device.Validate(); err != nil {
		return err
	}
	if err := ValidateName("receiver", q.Receiver); err != nil {
		return err
	}
	if q.ReceptionID != "" {
		if err := master.ValidateID("reception id", q.ReceptionID); err != nil {
			return err
		}
	}
	if err := q.Caller.Validate(); err != nil {
		return err
	}
	if q.Size < 0 {
		return invalid("a file's size is not negative")
	}
	if !q.KeptSHA256.IsZero() && q.Reason != QuarantineDifferentFile {
		return invalid("a kept checksum is recorded for a different file only")
	}
	if q.Reason == QuarantineDifferentFile && (q.KeptSHA256.IsZero() || q.SHA256.IsZero()) {
		return invalid("a different file is recorded with both checksums")
	}
	for _, u := range []struct{ what, v string }{
		{"SOP Class UID", q.SOPClassUID}, {"SOP Instance UID", q.SOPInstanceUID}, {"Study Instance UID", q.StudyUID},
		{"Series Instance UID", q.SeriesUID}, {"Transfer Syntax UID", q.TransferSyntaxUID},
	} {
		if u.v != "" {
			if err := validateUID(u.what, u.v); err != nil {
				return err
			}
		}
	}
	if q.ContentKept != (q.Incoming != "") {
		return invalid("a quarantined file whose content is kept says where it is, and only then")
	}
	if q.Incoming != "" {
		if err := validateIncoming(q.Incoming); err != nil {
			return err
		}
	}
	if q.Reason == QuarantineTooLarge && q.ContentKept {
		return invalid("a file too large is never kept")
	}
	if q.Reason == QuarantineIncomingLost && q.ContentKept {
		return invalid("a file whose incoming copy is lost has no bytes to keep")
	}
	if q.Reason == QuarantineHeaderTooLarge && !q.ContentKept {
		return invalid("a file whose header is too large to read is kept, so a person can decide on it")
	}
	if q.ReleasedFrom != "" {
		if err := master.ValidateID("released-from id", q.ReleasedFrom); err != nil {
			return err
		}
	}
	if q.Import != nil {
		if q.ReleasedFrom != "" {
			return invalid("a file an import hands in is not a released one")
		}
		if err := q.Import.Validate(); err != nil {
			return err
		}
	}
	return master.ValidateTime("quarantine time", q.Quarantined)
}

// ValidateQuarantineBatch returns an Invalid error unless the batch is within
// MaxQuarantineBatch and every record is valid.
func ValidateQuarantineBatch(files []QuarantinedFile) error {
	if len(files) > MaxQuarantineBatch {
		return invalid("at most 1000 quarantined files are recorded at once")
	}
	for _, q := range files {
		if err := q.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// HeldBytes is what a record adds to the quarantine's held bytes: its size
// while its content is kept, nothing otherwise.
func (q QuarantinedFile) HeldBytes() int64 {
	if q.State == QuarantineHeld && q.ContentKept {
		return q.Size
	}
	return 0
}
