// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestTopicNameAlphabet guards what a topic may be: 1 to 64 of the label
// alphabet in lower case, so a capital, a space, a caret (a person's name in
// DICOM form) or any byte outside it is refused, and nothing longer.
func TestTopicNameAlphabet(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"a", "cohort-a", "qc.pass", "trial_7", strings.Repeat("z", MaxTopicName)} {
		if err := ValidateTopicName(ok); err != nil {
			t.Errorf("%q is refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Cohort", "two words", "Real^Name", "é", "a/b", strings.Repeat("z", MaxTopicName+1)} {
		if err := ValidateTopicName(bad); fault.KindOf(err) != fault.Invalid {
			t.Errorf("%q: %v, want invalid", bad, err)
		}
	}
}

// TestTopicChangeValidate guards what a change may ask: a row named by its
// labels, at least one name, at most 32 each way, none twice, none both
// added and removed, an author that is a key's id or the local operator.
func TestTopicChangeValidate(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	good := TopicChange{Path: label.Path{Patient: "pat-01", Study: "stu-01"}, Add: []string{"a"}, By: TopicLocalOwner, Now: now}
	if err := good.Validate(); err != nil {
		t.Fatalf("a change of the local operator is refused: %v", err)
	}
	many := make([]string, MaxTopicsPerChange+1)
	for i := range many {
		many[i] = "t" + strings.Repeat("x", i)
	}
	for name, mod := range map[string]func(*TopicChange){
		"no names":              func(c *TopicChange) { c.Add = nil },
		"a series alone":        func(c *TopicChange) { c.Path = label.Path{Series: "ser-01"} },
		"a name twice":          func(c *TopicChange) { c.Add = []string{"a", "a"} },
		"added and removed":     func(c *TopicChange) { c.Remove = []string{"a"} },
		"too many":              func(c *TopicChange) { c.Add = many },
		"an author of no key":   func(c *TopicChange) { c.By = "Real Name" },
		"a name that is not":    func(c *TopicChange) { c.Remove = []string{"Real^Name"} },
		"no time of the change": func(c *TopicChange) { c.Now = time.Time{} },
	} {
		c := good
		mod(&c)
		if err := c.Validate(); fault.KindOf(err) != fault.Invalid {
			t.Errorf("%s: %v, want invalid", name, err)
		}
	}
}

// TestTopicsChangedEventRoundTrip guards the topics_changed payload: what a
// change did is written as an event whose level is its row's, read back as
// it was written, and refused when it names no change or a level that is
// not its labels'.
func TestTopicsChangedEventRoundTrip(t *testing.T) {
	t.Parallel()
	ch := TopicChanged{Row: TopicRow{Path: label.Path{Patient: "pat-01", Study: "stu-01", Series: "ser-01"},
		IDs: CatalogIDs{Patient: "pat_aaaaaaaaaaaaaaaa", Study: "stu_aaaaaaaaaaaaaaaa", Series: "ser_aaaaaaaaaaaaaaaa"}},
		Added: []string{"cohort-a"}, Removed: []string{"qc.fail"}}
	r, err := TopicsChangedEvent(ch, time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	p, ok := DecodeEvent(r.typ, r.payload)
	want := &TopicsChanged{Level: TopicSeries, PatientLabel: "pat-01", StudyLabel: "stu-01", SeriesLabel: "ser-01",
		PatientID: "pat_aaaaaaaaaaaaaaaa", StudyID: "stu_aaaaaaaaaaaaaaaa", SeriesID: "ser_aaaaaaaaaaaaaaaa", Added: []string{"cohort-a"}, Removed: []string{"qc.fail"}}
	if !ok || !reflect.DeepEqual(p, want) {
		t.Errorf("read back as %+v, want %+v", p, want)
	}
	if _, err := TopicsChangedEvent(TopicChanged{Row: ch.Row}, time.Now()); fault.KindOf(err) != fault.Invalid {
		t.Errorf("an event of no change: %v, want invalid", err)
	}
	bad := *want
	bad.Level = TopicStudy
	if err := bad.validate(); fault.KindOf(err) != fault.Invalid {
		t.Errorf("an event whose level is not its labels': %v, want invalid", err)
	}
}
