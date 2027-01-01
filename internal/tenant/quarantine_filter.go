// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// maxOrCauses bounds QuarantineFilter.OrCauses.
const maxOrCauses = 16

// QuarantineFilter narrows ListQuarantined. A zero field keeps every record.
type QuarantineFilter struct {
	State          QuarantineState
	Reason         QuarantineReason
	Receiver       string
	ReceptionID    string
	StudyUID       string
	SOPInstanceUID string
	// Cause keeps the records whose fixed cause (QuarantinedFile.Cause) is
	// this one, such as "no_pixel_template".
	Cause string
	// OrCauses, set only beside Cause, keeps the records whose cause is one
	// of these too: how a reader shown several causes as one (a masked key,
	// which reads study_as_received as study_unknown) finds every record it
	// reads under the one.
	OrCauses []string
	// Device keeps the records of this device: each field not empty must
	// equal the record's, compared folded (a value given is folded first).
	Device Device
	// Since and Until bound the quarantine time: at or after, and before.
	Since, Until time.Time
}

// Validate returns an Invalid error when f cannot be applied.
func (f QuarantineFilter) Validate() error {
	switch f.State {
	case "", QuarantineHeld, QuarantineReleased, QuarantineRejected:
	default:
		return invalid("a quarantine state is held, released or rejected")
	}
	if f.Reason != "" && !f.Reason.Valid() {
		return invalid("a quarantine reason is one of the contract's codes")
	}
	if f.Cause != "" && !causeForm(f.Cause) {
		return invalid("a cause is 1 to 64 of a-z, 0-9 and _")
	}
	if len(f.OrCauses) > maxOrCauses || len(f.OrCauses) > 0 && f.Cause == "" ||
		slices.ContainsFunc(f.OrCauses, func(c string) bool { return !causeForm(c) }) {
		return invalid("further causes are each 1 to 64 of a-z, 0-9 and _, beside a first, and few")
	}
	if err := f.Folded().Device.Validate(); err != nil {
		return err
	}
	if f.Receiver != "" {
		if err := ValidateName("receiver", f.Receiver); err != nil {
			return err
		}
	}
	if f.ReceptionID != "" {
		if err := master.ValidateID("reception id", f.ReceptionID); err != nil {
			return err
		}
	}
	for _, u := range []struct{ what, v string }{{"Study Instance UID", f.StudyUID}, {"SOP Instance UID", f.SOPInstanceUID}} {
		if u.v != "" {
			if err := validateUID(u.what, u.v); err != nil {
				return err
			}
		}
	}
	return validateRange(f.Since, f.Until)
}

// Folded returns f with its device's values folded, as records keep them.
func (f QuarantineFilter) Folded() QuarantineFilter {
	f.Device = Device{Manufacturer: FoldTemplateText(f.Device.Manufacturer), Model: FoldTemplateText(f.Device.Model),
		Station: FoldTemplateText(f.Device.Station)}
	return f
}

// SoleCause returns the cause f keeps as one equality, "" when it keeps
// none or several (OrCauses), which a driver matches as any of them.
func (f QuarantineFilter) SoleCause() string {
	if len(f.OrCauses) > 0 {
		return ""
	}
	return f.Cause
}

// causeForm reports whether s has the form of a fixed cause.
func causeForm(s string) bool {
	if len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return s != ""
}
