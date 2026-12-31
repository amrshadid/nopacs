// SPDX-License-Identifier: Apache-2.0

package output

import v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"

// The words of a prepared patient or study, shared by the commands and the
// interactive program.

// PreparedState is where a prepared record stands as one word: waiting,
// filled or expired.
func PreparedState(s v1.PreparedState) string {
	if s == v1.PreparedState_PREPARED_STATE_UNSPECIFIED {
		return "unknown"
	}
	return enumWord(s.String(), "PREPARED_STATE_")
}

// PreparedStateNote says what the state means for the files of the record,
// with why it ended when it ended unfilled.
func PreparedStateNote(s v1.PreparedState, c v1.PreparedCause) string {
	switch s {
	case v1.PreparedState_PREPARED_STATE_WAITING:
		return "no file of it is archived yet"
	case v1.PreparedState_PREPARED_STATE_FILLED:
		return "its first files are archived: the catalog has it under its id"
	case v1.PreparedState_PREPARED_STATE_EXPIRED:
		switch c {
		case v1.PreparedCause_PREPARED_CAUSE_ARCHIVED_UNDER_OTHER_LABELS:
			return "it can no longer be filled: its files were archived under other labels, on their way when it was prepared"
		case v1.PreparedCause_PREPARED_CAUSE_NOTHING_ARRIVED:
			return "it can no longer be filled: nothing arrived before its expiry"
		}
		return "it can no longer be filled"
	}
	return ""
}

// PreparedStudyLabel is a prepared study's label, or what stands for it while
// the naming rule is to make it.
func PreparedStudyLabel(label string) string {
	if label == "" {
		return "(the naming rule makes it)"
	}
	return label
}

// PreparedUID says where a prepared study's Study Instance UID came from. The
// UID itself is answered only when it is made.
func PreparedUID(given bool) string {
	if given {
		return "given"
	}
	return "made by the server"
}

// GivenLabels says what a receiver does with the files of a study prepared in
// advance.
func GivenLabels(accepts bool) string {
	if accepts {
		return "accepted: files of a prepared study are archived under its labels"
	}
	return "not accepted: files of a prepared study are held"
}
