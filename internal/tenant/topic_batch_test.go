// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
)

// TestTopicsBatchValidate guards what a change of topics by search may ask:
// patients, studies or series, a condition the language takes, at least
// one name, every name of the alphabet, none both added and removed, a
// time; and, to be queued, a job id and an author that is a key's id or
// the local operator.
func TestTopicsBatchValidate(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	cond, err := query.Parse(`Modality == "MR"`)
	if err != nil {
		t.Fatal(err)
	}
	good := TopicsBatch{Level: TopicSeries, Condition: cond, Add: []string{"trial-x"}, Now: now}
	if err := good.Validate(); err != nil {
		t.Fatalf("a change is refused: %v", err)
	}
	for name, mod := range map[string]func(*TopicsBatch){
		"instances":         func(b *TopicsBatch) { b.Level = "instance" },
		"no level":          func(b *TopicsBatch) { b.Level = "" },
		"no name":           func(b *TopicsBatch) { b.Add = nil },
		"a capital":         func(b *TopicsBatch) { b.Add = []string{"Trial"} },
		"added and removed": func(b *TopicsBatch) { b.Remove = []string{"trial-x"} },
		"no time":           func(b *TopicsBatch) { b.Now = time.Time{} },
	} {
		b := good
		mod(&b)
		if err := b.Validate(); fault.KindOf(err) != fault.Invalid {
			t.Errorf("%s: %v, want invalid", name, err)
		}
	}
	q := TopicsBatchQueue{TopicsBatch: good, ID: "tb-1", By: TopicLocalOwner}
	if err := q.Validate(); err != nil {
		t.Fatalf("a change of the local operator is refused: %v", err)
	}
	for name, mod := range map[string]func(*TopicsBatchQueue){
		"no id":      func(q *TopicsBatchQueue) { q.ID = "" },
		"no author":  func(q *TopicsBatchQueue) { q.By = "" },
		"bad author": func(q *TopicsBatchQueue) { q.By = "a key" },
	} {
		b := q
		mod(&b)
		if err := b.Validate(); fault.KindOf(err) != fault.Invalid {
			t.Errorf("%s: %v, want invalid", name, err)
		}
	}
}

// TestTopicsBatchBound guards the refusal of a search matching more rows
// than one change covers: a failed precondition that names the bound, so
// the caller knows how far to narrow the search.
func TestTopicsBatchBound(t *testing.T) {
	t.Parallel()
	err := TopicsBatchBoundError()
	if fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "100000") {
		t.Errorf("the bound's refusal is %v", err)
	}
}
