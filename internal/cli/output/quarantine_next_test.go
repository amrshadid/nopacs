// SPDX-License-Identifier: Apache-2.0

package output_test

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// TestQuarantineNextCoversEveryReason guards that every reason the contract
// names has its own next step with the commands it needs, so a reason added
// later without one fails here: each row says what its step must hold, and a
// reason with no row fails. A step is never the one given for a reason the
// client does not know.
func TestQuarantineNextCoversEveryReason(t *testing.T) {
	const prefix = "QUARANTINE_REASON_"
	unknown := output.QuarantineNext("lab1", &v1.QuarantinedFile{Id: "q1", State: v1.QuarantineState_QUARANTINE_STATE_HELD, ContentKept: true})
	want := map[string][]string{
		"NOT_DICOM":              {"reject lab1 q1", "byte 132"},
		"SOP_CLASS_NOT_ACCEPTED": {"--sop-class 1.2.3", "receiver update lab1 rcv", "receiver show lab1 rcv", "replaces that set", "release lab1 q1"},
		"TOO_LARGE":              {"cannot be released", "--max-file-size", "1024 bytes"},
		"BAD_UID":                {"reject lab1 q1", "StudyInstanceUID"},
		"BAD_LABEL":              {"--naming-patient", "release lab1 q1"},
		"LABEL_CONFLICT":         {"correction relabel lab1", "release lab1 q1"},
		"DIFFERENT_FILE":         {"correction replace lab1 q1", "reject lab1 q1"},
		"UID_ELSEWHERE":          {"reject lab1 q1", "unique"},
		"STORAGE_REFUSED":        {"storage test lab1 main", "release lab1 q1"},
		"READ_BACK_MISMATCH":     {"storage test lab1 main", "release lab1 q1"},
		"HEADER_TOO_LARGE":       {"setting set receiver.header-limit", "release lab1 q1"},
		"INCOMING_LOST":          {"cannot be released", "reject lab1 q1"},
		"UID_MISMATCH":           {"whole header", "release lab1 q1"},
		"DEID_FAILED":            {"release lab1 q1", "--profile NAME@VERSION"},
		"RESIDUAL_VALUE":         {"profile create lab1", "release lab1 q1 --profile NAME@VERSION"},
		"PROFILE_REFUSED":        {"profile create lab1", "reject lab1 q1"},
		"UNROUTED":               {"route create lab1 rcv", "--storage NAME"},
		"BURNED_IN_RISK":         {"redactByTemplate", "deid template create lab1", "release lab1 q1 --profile NAME@VERSION"},
		"WAS_DELETED":            {"cannot be released", "correction allow lab1", "reject lab1 q1"},
		"WAS_REJECTED":           {"cannot be released", "rejection undo lab1", "reject lab1 q1"},
		"REPAIRS_DAMAGED":        {"correction replace lab1 q1", "reject lab1 q1"},
		"RECORD_REFUSED":         {"refused", "release lab1 q1"},
		"DEFACE_FAILED":          {"face removed", "face_left", "head_not_found_in_view", "outside_proven_size", "contours_unreadable", "awaiting_referenced_series", "release lab1 q1 --undefaced --reason TEXT", "reject lab1 q1"},
		"LANDING_UNFINISHED":     {"quarantine show lab1 q1 --header", "Pixel Data", "release lab1 q1", "reject lab1 q1"},
		"JOIN_REFUSED":           {"study_as_received", "rejection_note", "new study", "release lab1 q1", "reject lab1 q1"},
	}
	details := map[string]string{
		"sop_class_uid": "1.2.3", "limit": "1024", "offset": "132", "attribute": "StudyInstanceUID", "storage": "main",
		"kind": "name", "path": "00100010", "label": "patient", "fault": "held_by_another_study",
	}
	seen := 0
	for n, name := range v1.QuarantineReason_name {
		r := v1.QuarantineReason(n)
		if r == v1.QuarantineReason_QUARANTINE_REASON_UNSPECIFIED {
			continue
		}
		seen++
		key := strings.TrimPrefix(name, prefix)
		musts, ok := want[key]
		if !ok {
			t.Errorf("%s has no row: give it a next step and say here what the step holds", name)
			continue
		}
		f := &v1.QuarantinedFile{Id: "q1", Reason: r, State: v1.QuarantineState_QUARANTINE_STATE_HELD, Receiver: "rcv", ContentKept: key != "WAS_DELETED", Details: details}
		got := output.QuarantineNext("lab1", f)
		flat := strings.Join(strings.Fields(got), " ")
		if got == unknown {
			t.Errorf("%s is given the step of an unknown reason: %q", name, got)
		}
		for _, w := range musts {
			if !strings.Contains(flat, w) {
				t.Errorf("%s: the step lacks %q:\n%s", name, w, got)
			}
		}
	}
	if seen != len(want) {
		t.Errorf("the table has %d rows and the contract %d reasons", len(want), seen)
	}
}

// TestQuarantineNextNeverPromisesAReleaseThatFails guards the three reasons
// that keep no bytes (so they cannot be released), the reasons a release only
// holds again, and a record whose bytes are gone under any reason: none of
// them is told to release the file as the way on.
func TestQuarantineNextNeverPromisesAReleaseThatFails(t *testing.T) {
	held := v1.QuarantineState_QUARANTINE_STATE_HELD
	for _, r := range []v1.QuarantineReason{
		v1.QuarantineReason_QUARANTINE_REASON_TOO_LARGE, v1.QuarantineReason_QUARANTINE_REASON_INCOMING_LOST,
		v1.QuarantineReason_QUARANTINE_REASON_WAS_DELETED, v1.QuarantineReason_QUARANTINE_REASON_WAS_REJECTED, v1.QuarantineReason_QUARANTINE_REASON_NOT_DICOM,
		v1.QuarantineReason_QUARANTINE_REASON_BAD_UID, v1.QuarantineReason_QUARANTINE_REASON_UID_ELSEWHERE,
		v1.QuarantineReason_QUARANTINE_REASON_DIFFERENT_FILE, v1.QuarantineReason_QUARANTINE_REASON_REPAIRS_DAMAGED,
	} {
		got := output.QuarantineNext("lab1", &v1.QuarantinedFile{Id: "q1", Reason: r, State: held, Receiver: "rcv"})
		if strings.Contains(got, "quarantine release lab1 q1") {
			t.Errorf("%s offers a release:\n%s", r, got)
		}
	}
	// A reason that ends in a release says, when the bytes are not held, that
	// a release is refused.
	got := output.QuarantineNext("lab1", &v1.QuarantinedFile{Id: "q1", Reason: v1.QuarantineReason_QUARANTINE_REASON_BAD_LABEL, State: held, Receiver: "rcv"})
	if !strings.Contains(got, "a release is refused") || strings.Contains(got, "quarantine release lab1 q1") {
		t.Errorf("a record without bytes is told to release: %s", got)
	}
}

// TestQuarantineNextUnfinishedWithoutPixels guards the step for a file held
// again at its release as an image whose pixel data never arrived: a
// release would hold it again, so only a reject and a send again are
// offered.
func TestQuarantineNextUnfinishedWithoutPixels(t *testing.T) {
	got := output.QuarantineNext("lab1", &v1.QuarantinedFile{Id: "q1", Reason: v1.QuarantineReason_QUARANTINE_REASON_LANDING_UNFINISHED,
		State: v1.QuarantineState_QUARANTINE_STATE_HELD, Receiver: "rcv", ContentKept: true, Details: map[string]string{"cause": "no_pixel_data"}})
	if strings.Contains(got, "quarantine release lab1 q1") || !strings.Contains(got, "quarantine reject lab1 q1") || !strings.Contains(got, "never arrived") {
		t.Errorf("the step for an image with no pixel data:\n%s", got)
	}
}

// TestQuarantineNextBurnedInUsesTheCause guards that the cause and the device
// of the record shape the burned-in step, and that a record without them still
// gets the step.
func TestQuarantineNextBurnedInUsesTheCause(t *testing.T) {
	for cause, want := range map[string]string{
		"burned_in_annotation": "Burned In Annotation is YES",
		"secondary_capture":    "secondary capture image",
		"sop_class":            "ultrasound, visible light, ophthalmic",
		"modality":             "its modality",
		"slide_label":          "label or overview image",
		"":                     "may carry burned-in text",
	} {
		f := &v1.QuarantinedFile{Id: "q1", Reason: v1.QuarantineReason_QUARANTINE_REASON_BURNED_IN_RISK, State: v1.QuarantineState_QUARANTINE_STATE_HELD,
			ContentKept: true, Details: map[string]string{"cause": cause}, DeviceManufacturer: "ACME", DeviceModel: "One"}
		if got := output.QuarantineNext("lab1", f); !strings.Contains(got, want) || !strings.Contains(got, "(ACME / One)") {
			t.Errorf("cause %q: %s", cause, got)
		}
	}
}

// TestQuarantineNextDecidedHasNoStep guards that a released or rejected file
// is told it is decided and never offered a command.
func TestQuarantineNextDecidedHasNoStep(t *testing.T) {
	for _, s := range []v1.QuarantineState{v1.QuarantineState_QUARANTINE_STATE_RELEASED, v1.QuarantineState_QUARANTINE_STATE_REJECTED} {
		got := output.QuarantineNext("lab1", &v1.QuarantinedFile{Id: "q1", Reason: v1.QuarantineReason_QUARANTINE_REASON_BURNED_IN_RISK, State: s, ContentKept: true})
		if !strings.HasPrefix(got, "none: the file was ") || strings.Contains(got, "nopacs ") {
			t.Errorf("%s: %q", s, got)
		}
	}
}

// TestQuarantineNextNamesNoEmptyStorage guards the read-back step of a record
// that names no storage: it says which storage in words rather than leaving a
// blank between two words.
func TestQuarantineNextNamesNoEmptyStorage(t *testing.T) {
	f := &v1.QuarantinedFile{Id: "q1", Reason: v1.QuarantineReason_QUARANTINE_REASON_READ_BACK_MISMATCH, State: v1.QuarantineState_QUARANTINE_STATE_HELD, Receiver: "rcv", ContentKept: true}
	got := output.QuarantineNext("lab1", f)
	if strings.Contains(got, "  ") || !strings.Contains(got, "the storage it was written to returned") {
		t.Errorf("the step leaves a blank storage name:\n%s", got)
	}
}

// TestQuarantineNextExplainsPreparedStudies guards the step for a file a
// prepared study holds: each fault is told in words of its own, never as a
// naming rule that failed or a label another study has, and ends in the
// release that archives the file once the cause is gone; and a was_deleted
// record whose bytes were kept is released, not sent again.
func TestQuarantineNextExplainsPreparedStudies(t *testing.T) {
	step := func(r v1.QuarantineReason, details map[string]string) string {
		return output.QuarantineNext("lab1", &v1.QuarantinedFile{Id: "q1", Reason: r, State: v1.QuarantineState_QUARANTINE_STATE_HELD,
			Receiver: "rcv", ContentKept: true, Details: details})
	}
	for faultWord, c := range map[string]struct {
		reason v1.QuarantineReason
		want   string
	}{
		"given_labels_not_accepted": {v1.QuarantineReason_QUARANTINE_REASON_BAD_LABEL, "accept_given_labels is off"},
		"two_prepared_studies":      {v1.QuarantineReason_QUARANTINE_REASON_LABEL_CONFLICT, "Two prepared studies"},
		"held_by_prepared_study":    {v1.QuarantineReason_QUARANTINE_REASON_LABEL_CONFLICT, "still waiting for its files"},
		"patient_deidentified":      {v1.QuarantineReason_QUARANTINE_REASON_LABEL_CONFLICT, "a receiver that de-identifies"},
		"patient_relabeled":         {v1.QuarantineReason_QUARANTINE_REASON_LABEL_CONFLICT, "patient's label of now"},
	} {
		got := step(c.reason, map[string]string{"label": "study", "fault": faultWord})
		if !strings.Contains(got, c.want) || !strings.Contains(got, "quarantine release lab1 q1") || strings.Contains(got, "--naming-patient") ||
			strings.Contains(got, "correction relabel") {
			t.Errorf("%s: %s", faultWord, got)
		}
	}
	got := step(v1.QuarantineReason_QUARANTINE_REASON_RESIDUAL_VALUE, map[string]string{"path": "patient", "kind": "name"})
	if !strings.Contains(got, "The patient label holds a name") || !strings.Contains(got, "nopacs prepared patient update`, with --label") || !strings.Contains(got, "quarantine release lab1 q1") {
		t.Errorf("a label that names the patient: %s", got)
	}
	got = step(v1.QuarantineReason_QUARANTINE_REASON_WAS_DELETED, map[string]string{"correction": "c1"})
	if !strings.Contains(got, "bytes were kept") || !strings.Contains(got, "correction allow lab1 c1 --patient") || !strings.Contains(got, "quarantine release lab1 q1") {
		t.Errorf("a was_deleted record with its bytes: %s", got)
	}
}
