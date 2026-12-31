// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/master"
)

// LabelFaultWord returns the fault word a bad_label record names for a
// naming rule's fault of a file's, and false for a fault that is the
// server's (no hasher, a hash that is not one, no counter), never a file's.
// The reception's quarantine and a test of a rule answer the same word.
func LabelFaultWord(f naming.Fault) (string, bool) {
	switch f {
	case naming.Missing:
		return FaultMissing, true
	case naming.Empty:
		return FaultEmpty, true
	case naming.TooLong:
		return FaultTooLong, true
	case naming.BadCharacter:
		return FaultBadCharacter, true
	case naming.BadUID:
		return FaultBadUID, true
	case naming.NoMatch:
		return FaultNoMatch, true
	case naming.BadLabel:
		return FaultBadLabel, true
	case naming.NotADate:
		return FaultNotADate, true
	}
	return "", false
}

// The fault words a quarantine record's details carry under "fault", the API
// contract's, each listed with the reasons that use it (the label conflict
// faults are in catalog.go, those of prepared records in prepared_arrival.go).
const (
	// FaultMissing, FaultEmpty and FaultBadUID: an attribute absent, empty,
	// or not a UID (QuarantineBadUID, QuarantineBadLabel).
	FaultMissing = "missing"
	FaultEmpty   = "empty"
	FaultBadUID  = "bad_uid"
	// FaultTooLong, FaultBadCharacter, FaultNoMatch and FaultBadLabel: a
	// value too long for a label, one with a character a label may not
	// hold, a pattern that does not match, a label made that is not valid
	// (QuarantineBadLabel).
	FaultTooLong      = "too_long"
	FaultBadCharacter = "bad_character"
	FaultNoMatch      = "no_match"
	FaultBadLabel     = "bad_label"
	// FaultNotADate is a value a date filter of the naming rule (yyyy,
	// yyyymm, yyyymmdd) was given that does not begin with the digits the
	// filter keeps (QuarantineBadLabel).
	FaultNotADate = "not_a_date"
	// The storage faults (QuarantineStorageRefused), the contract's
	// StorageFault values in lowercase without their prefix.
	FaultUnreachable       = "unreachable"
	FaultTLSFailed         = "tls_failed"
	FaultRefused           = "refused"
	FaultNotFound          = "not_found"
	FaultWrongAnswer       = "wrong_answer"
	FaultAddressNotAllowed = "address_not_allowed"
)

// reasonDetails are the detail keys each reason may carry, the contract's,
// each with the check of its value. Every value is from a closed list, a
// number, a UID as received, a storage's name, a checksum, or an
// attribute's keyword or tag as the naming package parses it: nothing a
// file's value could be written into, so a detail never carries one.
var reasonDetails = map[QuarantineReason]map[string]func(string) bool{
	QuarantineNotDICOM:            {"offset": isNumber},
	QuarantineSOPClassNotAccepted: {"sop_class_uid": isUID},
	QuarantineTooLarge:            {"limit": isNumber},
	QuarantineBadUID: {
		"attribute": oneOf("SOPInstanceUID", "SOPClassUID", "StudyInstanceUID", "SeriesInstanceUID"),
		"fault":     oneOf(FaultMissing, FaultEmpty, FaultBadUID),
	},
	QuarantineBadLabel: {
		"label":     oneOf("patient", "study", "series"),
		"attribute": func(v string) bool { return v == "" || isAttribute(v) },
		"fault": oneOf(FaultMissing, FaultEmpty, FaultTooLong, FaultBadCharacter, FaultBadUID, FaultNoMatch, FaultBadLabel,
			FaultNotADate, FaultGivenLabelsNotAccepted, FaultGivenLabelsDeidentified),
	},
	QuarantineLabelConflict: {
		"label": oneOf("patient", "study", "series", "instance"),
		"fault": oneOf(FaultHeldByAnotherStudy, FaultTwoPatientsForOneStudy, FaultHeldByAnotherSeries, FaultCaseCollision, FaultHeldByCorrection,
			FaultTwoPreparedStudies, FaultHeldByPrepared, FaultPatientRelabeled),
		"correction": func(v string) bool { return ValidateCorrectionID(v) == nil },
	},
	QuarantineDifferentFile:     {},
	QuarantineUIDElsewhere:      {"study_instance_uid": isUID, "series_instance_uid": isUID},
	QuarantineStorageRefused:    {"storage": isName, "fault": oneOf(FaultUnreachable, FaultTLSFailed, FaultRefused, FaultNotFound, FaultWrongAnswer, FaultAddressNotAllowed)},
	QuarantineReadBackMismatch:  {"storage": isName, "read_sha256": isHex64},
	QuarantineHeaderTooLarge:    {"limit": isNumber},
	QuarantineIncomingLost:      {},
	QuarantineUIDMismatch:       {"attribute": oneOf("SOPInstanceUID", "SOPClassUID", "StudyInstanceUID", "SeriesInstanceUID")},
	QuarantineDeidFailed:        {"cause": oneOf(DeidCauses...), "path": isElementPath, "rule": isRuleName},
	QuarantineResidualValue:     {"path": func(v string) bool { return isElementPath(v) || slices.Contains(rawPlaces, v) }, "kind": oneOf(ResidualKinds...)},
	QuarantineProfileRefused:    {"rule": isRuleName},
	QuarantineBurnedInRisk:      {"cause": oneOf(BurnedInCauses...)},
	QuarantineUnrouted:          {"cause": oneOf(UnroutedCauses...), "route": isName},
	QuarantineRepairsDamaged:    {"finding": func(v string) bool { return master.ValidateID("finding id", v) == nil }},
	QuarantineWasDeleted:        {"correction": func(v string) bool { return ValidateCorrectionID(v) == nil }},
	QuarantineWasRejected:       {"correction": func(v string) bool { return ValidateCorrectionID(v) == nil }},
	QuarantineRecordRefused:     {},
	QuarantineLandingUnfinished: {"cause": oneOf(LandingCauseNoPixelData)},
	QuarantineDefaceFailed:      {"cause": oneOf(DefaceCauses...), "series_instance_uid": isUID},
	QuarantineJoinRefused:       {"cause": oneOf(JoinRefusedCauses...)},
}

// rawPlaces are where outside any element a residual value can be found,
// as a residual_value record's "path" names them: a file's preamble, or
// bytes between elements; or the label the file was to be archived under.
var rawPlaces = []string{"preamble", "file", "patient", "study", "series"}

// ValidElementPath reports whether v is an element's path as a quarantine
// record's detail takes it (isElementPath).
func ValidElementPath(v string) bool { return isElementPath(v) || slices.Contains(rawPlaces, v) }

// ValidRuleName reports whether v names a profile's rule as a quarantine
// record's detail takes it (isRuleName).
func ValidRuleName(v string) bool { return isRuleName(v) }

// maxElementPath bounds an element's path in a detail: 64 sequences deep,
// each a tag and an item number, with room.
const maxElementPath = 2048

// isElementPath reports whether v is where an element is in a data set as
// the de-identification engine writes it: tags of eight upper-case
// hexadecimal digits, each inside a sequence followed by its item number in
// brackets and a slash, such as "00081115[0]/0020000E". Nothing of a value
// can be written in that alphabet but hexadecimal digits, which a tag's
// form bounds.
func isElementPath(v string) bool {
	if v == "" || len(v) > maxElementPath {
		return false
	}
	for _, step := range strings.Split(v, "/") {
		t, item, nested := strings.Cut(step, "[")
		if len(t) != 8 || !allBytes(t, func(b byte) bool { return (b >= '0' && b <= '9') || (b >= 'A' && b <= 'F') }) {
			return false
		}
		if nested && (!strings.HasSuffix(item, "]") || !isNumber(strings.TrimSuffix(item, "]"))) {
			return false
		}
	}
	return true
}

// isRuleName reports whether v names a rule of a profile: its name (1 to
// 64 of a-z, 0-9, ".", "_" and "-", starting with a letter or digit), or
// "rule " and its position for one without a name.
func isRuleName(v string) bool {
	if n, ok := strings.CutPrefix(v, "rule "); ok {
		return isNumber(n)
	}
	if v == "" || len(v) > 64 || (v[0] < 'a' || v[0] > 'z') && (v[0] < '0' || v[0] > '9') {
		return false
	}
	return allBytes(v, func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '.' || b == '_' || b == '-'
	})
}

// oneOf returns a check that a value is one of words.
func oneOf(words ...string) func(string) bool {
	return func(v string) bool { return slices.Contains(words, v) }
}

// isNumber reports whether v is a decimal count of at most 20 digits.
func isNumber(v string) bool {
	return v != "" && len(v) <= 20 && allBytes(v, func(b byte) bool { return b >= '0' && b <= '9' })
}

// isUID reports whether v is a UID (PS3.5 9.1).
func isUID(v string) bool { return uid.Valid(v) }

// isName reports whether v follows the tenant name rule.
func isName(v string) bool { return ValidateName("storage", v) == nil }

// isHex64 reports whether v is a SHA-256 in lowercase hexadecimal.
func isHex64(v string) bool {
	return len(v) == 64 && allBytes(v, func(b byte) bool { return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') })
}

// isAttribute reports whether v is an attribute a naming rule may name: a
// keyword of the naming package's table or a tag written (gggg,eeee),
// checked by the naming package's own parser.
func isAttribute(v string) bool {
	_, err := naming.ParseAttribute(v)
	return err == nil
}
