// SPDX-License-Identifier: Apache-2.0

package output

import (
	"strconv"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// DatasetMemberState is what became of a snapshot's member as a word:
// current, superseded, withdrawn or offline.
func DatasetMemberState(s v1.DatasetMemberState) string {
	if s == v1.DatasetMemberState_DATASET_MEMBER_STATE_UNSPECIFIED {
		return "unknown"
	}
	return enumWord(s.String(), "DATASET_MEMBER_STATE_")
}

// DatasetMemberStateNote says what a member's state means, in a few words.
func DatasetMemberStateNote(s v1.DatasetMemberState) string {
	switch s {
	case v1.DatasetMemberState_DATASET_MEMBER_STATE_CURRENT:
		return "the archive serves the very bytes the snapshot names"
	case v1.DatasetMemberState_DATASET_MEMBER_STATE_SUPERSEDED:
		return "replaced or edited since: the archive serves other bytes now"
	case v1.DatasetMemberState_DATASET_MEMBER_STATE_WITHDRAWN:
		return "deleted since: the archive serves nothing under its UID"
	case v1.DatasetMemberState_DATASET_MEMBER_STATE_OFFLINE:
		return "still the same bytes, but they cannot be read right now"
	}
	return ""
}

// DatasetMembers is how many members a snapshot holds, or "withheld" for a
// masked key that may not read all of them.
func DatasetMembers(d *v1.Dataset) string {
	if d.GetWithheld() {
		return "withheld"
	}
	return strconv.FormatInt(d.GetMembers(), 10)
}
