// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// A topic is a short name a person attaches to a patient, a study or a
// series, that a search finds and an event announces. It has no behavior
// (no route, retention rule, hold, send, de-identification or job reads
// one), no access scope (a grant is per tenant, and a topic widens or
// narrows nothing), no hierarchy and no settings, and it is not inherited:
// a study's topic is not its series'. A name exists while a row has it.
//
// Topics are the tenant's rows: a backup and a tenant's export carry them,
// and an activation of a rebuilt catalog points each at the row that bears
// its row's stable id again. A topic is in no storage: a catalog rebuilt
// from the storages without the tenant's database does not bring it back.

// The bounds of topics.
const (
	// MaxTopicName is the longest topic name.
	MaxTopicName = 64
	// MaxTopicsPerRow is the most topics one patient, study or series holds
	// once a change adds any. A merge of two patients keeps the topics of
	// both, which may pass it; adds are then refused until removals bring
	// the row back under it.
	MaxTopicsPerRow = 32
	// MaxTopicsPerChange is the most names one change adds or removes, each.
	MaxTopicsPerChange = MaxTopicsPerRow
)

// TopicLocalOwner is the name a topic the local operator adds records as
// who added it, as a saved search's owner does: no key's id holds a "-".
const TopicLocalOwner = SavedSearchLocalOwner

// ListTopicNames is the topic names' list name, the first field of its
// cursors.
const ListTopicNames = "tenant-topic-names"

// The levels a topic is attached at, as query.Level names them.
const (
	// TopicPatient is a patient's topics.
	TopicPatient = "patient"
	// TopicStudy is a study's topics.
	TopicStudy = "study"
	// TopicSeries is a series' topics.
	TopicSeries = "series"
)

// TopicLevels are the levels in the order a list of names answers them.
var TopicLevels = []string{TopicPatient, TopicStudy, TopicSeries}

// TopicLevelOf returns the level of the row p names: a series when it names
// one, a study when it names one, else a patient.
func TopicLevelOf(p label.Path) string {
	switch {
	case p.Series != "":
		return TopicSeries
	case p.Study != "":
		return TopicStudy
	}
	return TopicPatient
}

// Topic is one topic of a row.
type Topic struct {
	// Name is the topic.
	Name string
	// Added is when it was added to the row.
	Added time.Time
	// AddedBy is the id of the key that added it, or TopicLocalOwner.
	AddedBy string
}

// TopicRow is a row's topics as a read answers them.
type TopicRow struct {
	// Path is the row's labels, to its level.
	Path label.Path
	// IDs are the row's stable ids and those of the rows above it, to its
	// level.
	IDs CatalogIDs
	// Topics are its topics, in order of name.
	Topics []Topic
}

// TopicChange is one change of a row's topics: names added and names
// removed, in one transaction.
type TopicChange struct {
	// Path names the row by its labels: a patient's alone, a study's with
	// its patient's, or all three for a series.
	Path label.Path
	// Add are the names added; one the row holds already is left as it is.
	Add []string
	// Remove are the names removed; one the row does not hold is left as it
	// is. A name in both is refused.
	Remove []string
	// By is the id of the key that makes the change, or TopicLocalOwner.
	By string
	// Masked says the caller is a masked key: a row archived as received is
	// then answered NotFound, as a search answers it nothing.
	Masked bool
	// Now is when the change is made.
	Now time.Time
}

// TopicChanged is what a change did: the names it added and removed (those
// the row did not hold, and did), in order of name, and the row's topics
// after it.
type TopicChanged struct {
	// Row is the row as it is after the change.
	Row TopicRow
	// Added are the names the change added.
	Added []string
	// Removed are the names the change removed.
	Removed []string
}

// TopicName is a topic name in use at one level, with how many rows of that
// level hold it.
type TopicName struct {
	// Name is the topic.
	Name string
	// Level is TopicPatient, TopicStudy or TopicSeries.
	Level string
	// Rows counts the rows of the level that hold it, of those the caller
	// may see.
	Rows int64
}

// TopicNameFilter is which topic names a list answers.
type TopicNameFilter struct {
	// Level keeps the list to one level; empty for every level.
	Level string
	// Masked counts only the rows a masked key may see: a name held only by
	// rows archived as received is left out.
	Masked bool
}

// Topics keeps the topics of a tenant's patients, studies and series.
type Topics interface {
	// ChangeTopics adds and removes c's names on the row c.Path names, with
	// the audit entry, under guard, in one transaction; when it added or
	// removed any, it writes a topics_changed event in the same transaction.
	// A row the catalog does not hold is NotFound (also one archived as
	// received, for a masked caller); a row that would hold more than
	// MaxTopicsPerRow after the change is a Precondition failure, and nothing
	// is changed.
	ChangeTopics(ctx context.Context, c TopicChange, audit master.AuditEntry, guard Guard) (TopicChanged, error)
	// TopicsOf returns the topics of the row p names, NotFound when the
	// catalog does not hold it (also one archived as received, when masked).
	TopicsOf(ctx context.Context, p label.Path, masked bool) (TopicRow, error)
	// ListTopicNames returns a page of the topic names f keeps, by level
	// (TopicLevels' order) and then name, and the cursor of the next page,
	// empty after the last.
	ListTopicNames(ctx context.Context, f TopicNameFilter, page master.Page) ([]TopicName, string, error)
}

// ValidateTopicName returns an Invalid error unless name can be a topic: 1
// to MaxTopicName of a-z, 0-9, ".", "_" and "-", the label alphabet in lower
// case, so a topic cannot hold a patient's name as free text.
func ValidateTopicName(name string) error {
	if name == "" || len(name) > MaxTopicName {
		return topicNameError()
	}
	for i := range len(name) {
		c := name[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '.' && c != '_' && c != '-' {
			return topicNameError()
		}
	}
	return nil
}

// topicNameError is the refusal of a name that cannot be a topic.
func topicNameError() error {
	return invalid("a topic is 1 to " + strconv.Itoa(MaxTopicName) + " of a-z, 0-9, \".\", \"_\" and \"-\"")
}

// ValidateTopicPath returns an Invalid error unless p names a patient, a
// study or a series by valid labels.
func ValidateTopicPath(p label.Path) error { return ValidateRelabelLookup(p) }

// validateTopicNames checks one list of a change: at most MaxTopicsPerChange
// names, each valid, none twice.
func validateTopicNames(what string, names []string) error {
	if len(names) > MaxTopicsPerChange {
		return invalid("a change " + what + " at most " + strconv.Itoa(MaxTopicsPerChange) + " topics")
	}
	for i, n := range names {
		if err := ValidateTopicName(n); err != nil {
			return err
		}
		if slices.Contains(names[:i], n) {
			return invalid("a change names a topic once")
		}
	}
	return nil
}

// Validate returns an Invalid error unless c can be made.
func (c TopicChange) Validate() error {
	if err := ValidateTopicPath(c.Path); err != nil {
		return err
	}
	if len(c.Add) == 0 && len(c.Remove) == 0 {
		return invalid("a change of topics adds or removes at least one")
	}
	if err := validateTopicNames("adds", c.Add); err != nil {
		return err
	}
	if err := validateTopicNames("removes", c.Remove); err != nil {
		return err
	}
	for _, n := range c.Add {
		if slices.Contains(c.Remove, n) {
			return invalid("a change does not add and remove the same topic")
		}
	}
	if !validKeyID(c.By) {
		return invalid("a topic's author is a key's id")
	}
	return master.ValidateTime("time", c.Now)
}

// ValidateTopicNameFilter returns an Invalid error unless f can filter a
// list.
func ValidateTopicNameFilter(f TopicNameFilter) error {
	if f.Level != "" && !slices.Contains(TopicLevels, f.Level) {
		return invalid("a topic's level is patient, study or series")
	}
	return nil
}

// TopicRowNotFound is the answer for a row the catalog does not hold, or
// that the caller may not see.
func TopicRowNotFound(level string) error {
	return fault.New(fault.NotFound, "the catalog holds no "+level+" of those labels")
}

// TopicsFull is the refusal of a change that would leave a row holding more
// than MaxTopicsPerRow.
func TopicsFull(level string, held int) error {
	return fault.New(fault.Precondition, "the "+level+" would hold "+strconv.Itoa(held)+" topics; a row holds at most "+
		strconv.Itoa(MaxTopicsPerRow)+": remove some first")
}

// EventTopicsChanged is a change of a row's topics (TopicsChanged).
const EventTopicsChanged EventType = "topics_changed"

// TopicsChanged is the payload of a topics_changed event: the row by its
// labels and stable ids, and the names added and removed. It carries the
// archive's labels and ids and topic names alone, never a value read from a
// file, so a platform mirrors topics from the feed.
type TopicsChanged struct {
	// Level is TopicPatient, TopicStudy or TopicSeries.
	Level string `json:"level"`
	// PatientLabel, StudyLabel and SeriesLabel place the row, to its level.
	PatientLabel string `json:"patient_label"`
	// StudyLabel is the study's label, empty for a patient's topics.
	StudyLabel string `json:"study_label,omitempty"`
	// SeriesLabel is the series' label, empty above a series.
	SeriesLabel string `json:"series_label,omitempty"`
	// PatientID, StudyID and SeriesID are the row's stable ids and those of
	// the rows above it, to its level.
	PatientID string `json:"patient_id,omitempty"`
	// StudyID is the study's stable id.
	StudyID string `json:"study_id,omitempty"`
	// SeriesID is the series' stable id.
	SeriesID string `json:"series_id,omitempty"`
	// Added are the names added, in order of name.
	Added []string `json:"added,omitempty"`
	// Removed are the names removed, in order of name.
	Removed []string `json:"removed,omitempty"`
}

// EventType implements EventPayload.
func (*TopicsChanged) EventType() EventType { return EventTopicsChanged }

// validate implements EventPayload.
func (p *TopicsChanged) validate() error {
	path := label.Path{Patient: p.PatientLabel, Study: p.StudyLabel, Series: p.SeriesLabel}
	if err := ValidateTopicPath(path); err != nil {
		return err
	}
	if p.Level != TopicLevelOf(path) {
		return invalid("a topics_changed event's level is that of the row its labels name")
	}
	if err := validateEventIDs(p.PatientID, p.StudyID, p.SeriesID); err != nil {
		return err
	}
	if len(p.Added) == 0 && len(p.Removed) == 0 {
		return invalid("a topics_changed event adds or removes at least one topic")
	}
	if err := validateTopicNames("adds", p.Added); err != nil {
		return err
	}
	return validateTopicNames("removes", p.Removed)
}

// TopicsChangedEvent returns the event of what a change did.
func TopicsChangedEvent(ch TopicChanged, at time.Time) (EventRecord, error) {
	p := ch.Row.Path
	return NewEvent(&TopicsChanged{Level: TopicLevelOf(p), PatientLabel: p.Patient, StudyLabel: p.Study, SeriesLabel: p.Series,
		PatientID: ch.Row.IDs.Patient, StudyID: ch.Row.IDs.Study, SeriesID: ch.Row.IDs.Series, Added: ch.Added, Removed: ch.Removed}, at)
}

// TopicNamesText joins names for an audit entry's details, clipped to n
// bytes at a name's end.
func TopicNamesText(names []string, n int) string {
	var b strings.Builder
	for _, s := range names {
		if b.Len()+len(s)+1 > n {
			break
		}
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s)
	}
	return b.String()
}
