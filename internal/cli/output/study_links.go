// SPDX-License-Identifier: Apache-2.0

package output

import v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"

// StudyLinkState is where a study link stands as a word: open, revoked or
// expired.
func StudyLinkState(s v1.StudyLinkState) string {
	if s == v1.StudyLinkState_STUDY_LINK_STATE_UNSPECIFIED {
		return "unknown"
	}
	return enumWord(s.String(), "STUDY_LINK_STATE_")
}

// StudyLinkStateNote says what a study link's state means for whoever holds
// it.
func StudyLinkStateNote(l *v1.StudyLink) string {
	switch {
	case l.GetState() == v1.StudyLinkState_STUDY_LINK_STATE_REVOKED:
		return "ended on purpose; its viewer is refused"
	case l.GetState() == v1.StudyLinkState_STUDY_LINK_STATE_EXPIRED:
		return "past its end; its viewer is refused"
	case l.GetStudy() == "":
		return "the study it opened is not there for this key to see, so it opens nothing it can show"
	}
	return "its viewer reads the study until the link ends, is revoked, or its key may not read the tenant"
}
