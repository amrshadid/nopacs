// SPDX-License-Identifier: Apache-2.0

package tenant

import "testing"

// TestJoinKeepsOnlyTheJoinedStudysOwnUIDs guards the rule a result is joined
// by: of the UIDs the catalog holds de-identified, only those of the joined
// study are kept, so an archived series, instance or study of another
// patient the result names is remapped and never links the two records; a
// UID archived as received is never kept.
func TestJoinKeepsOnlyTheJoinedStudysOwnUIDs(t *testing.T) {
	found := []ArchivedUID{
		{UID: "2.25.1", Level: UIDStudy, StudyUID: "2.25.1"},
		{UID: "2.25.11", Level: UIDSeries, StudyUID: "2.25.1"},
		{UID: "2.25.111", Level: UIDInstance, StudyUID: "2.25.1"},
		{UID: "2.25.2", Level: UIDStudy, StudyUID: "2.25.2"},
		{UID: "2.25.22", Level: UIDSeries, StudyUID: "2.25.2"},
		{UID: "2.25.222", Level: UIDInstance, StudyUID: "2.25.2"},
		{UID: "2.25.333", Level: UIDInstance, StudyUID: "2.25.1", AsReceived: true},
	}
	j := JoinArchived("2.25.1", "2.25.999", found)
	if j.Cause != "" {
		t.Fatalf("the result does not join: %q", j.Cause)
	}
	for _, u := range []string{"2.25.1", "2.25.11", "2.25.111"} {
		if !j.Kept[u] {
			t.Errorf("UID %s of the joined study is not kept", u)
		}
	}
	for _, u := range []string{"2.25.2", "2.25.22", "2.25.222", "2.25.333"} {
		if j.Kept[u] {
			t.Errorf("UID %s, of another study or archived as received, is kept", u)
		}
	}
}

// TestJoinTellsNoInstanceArchivedAsReceived guards the answer a result whose
// own SOP Instance UID the tenant holds is given: refused only for an
// instance held de-identified (a result never replaces a source); one held
// as received joins, its UID remapped where it is placed, so the sender is
// answered as for a UID the archive does not hold and learns nothing of what
// it holds as sent.
func TestJoinTellsNoInstanceArchivedAsReceived(t *testing.T) {
	found := []ArchivedUID{
		{UID: "2.25.1", Level: UIDStudy, StudyUID: "2.25.1"},
		{UID: "2.25.111", Level: UIDInstance, StudyUID: "2.25.1"},
		{UID: "2.25.333", Level: UIDInstance, StudyUID: "2.25.3", AsReceived: true},
	}
	if j := JoinArchived("2.25.1", "2.25.111", found); j.Cause != JoinRefusedInstanceExists {
		t.Errorf("a result naming a de-identified instance as its own joins as %+v", j)
	}
	asReceived := JoinArchived("2.25.1", "2.25.333", found)
	unknown := JoinArchived("2.25.1", "2.25.444", found)
	if asReceived.Cause != "" || unknown.Cause != "" {
		t.Errorf("a result naming an instance archived as received is answered %q, one naming an unknown UID %q; want both to join",
			asReceived.Cause, unknown.Cause)
	}
	if asReceived.Kept["2.25.333"] {
		t.Error("the instance archived as received is kept")
	}
}
