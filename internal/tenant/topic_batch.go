// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
)

// JobTopicsBatch is the kind of a job that changes the topics of every row a
// search finds at one level (TopicBatches).
const JobTopicsBatch JobKind = "topics_batch"

// The bounds of a change of topics by search.
const (
	// MaxTopicsBatchRows is the most rows one change by search covers: a
	// search that matches more is refused, naming the bound, so a batch is
	// a bounded number of writes and of events.
	MaxTopicsBatchRows = 100000
	// MaxTopicsBatchPreview is how many rows a preview names, the first in
	// order of id.
	MaxTopicsBatchPreview = 20
	// TopicsBatchPage is how many rows one step of the job changes, in one
	// transaction with the place it reaches.
	TopicsBatchPage = 200
)

// TopicBatches changes the topics of every row a search finds, as a job
// that survives a restart. The job keeps the search (its level and its
// condition, as query.Print writes it), the names, who asked and whether the
// key was masked, the last row it reached and the highest id the search
// matched when it was made; each step reads the next page of rows the search
// matches past its place, in order of id, and changes each row's topics as
// Topics.ChangeTopics does (the same rules: a name held already is left, a
// row that would pass MaxTopicsPerRow is left as it is), writing one
// topics_changed event per row it changed and its place, in one transaction,
// so a step run again never changes a row twice nor skips one. A masked
// caller's job reads each page with the masked restriction (the search's
// Hide): it changes only rows the key may see, as its search finds them.
type TopicBatches interface {
	// PreviewTopicsBatch answers how many rows b's search matches at its
	// level (for a masked caller, those it may see) and the first
	// MaxTopicsBatchPreview of them in order of id, without making a job or
	// changing anything. A search that matches more than MaxTopicsBatchRows
	// is a Precondition failure naming the bound; one the search refuses
	// (a field it does not hold, a comparison no index serves) is Invalid.
	PreviewTopicsBatch(ctx context.Context, b TopicsBatch) (TopicsBatchPreview, error)
	// ChangeTopicsBySearch makes a job of q.ID (kind JobTopicsBatch) over
	// the rows q's search matches now, with its audit entry and its event,
	// under guard, in one transaction, and answers it, queued; a search of
	// no row makes a job that ends done at its first step. It is refused as
	// PreviewTopicsBatch refuses, as a Conflict when a job of that id exists,
	// as a Precondition failure while another such job has not ended (one
	// runs at a time) and while a rebuild runs (a job is queued against the
	// catalog it will read; an activation during a job keeps the ids of the
	// rows both catalogs hold, so a running job needs no such check). The
	// job runs with the rights its author had when it was queued, its mask
	// kept and applied at every step; a key revoked meanwhile does not stop
	// it, CancelJob does.
	ChangeTopicsBySearch(ctx context.Context, q TopicsBatchQueue, audit master.AuditEntry, guard Guard) (Job, error)
	// TopicsBatchJob answers the job of that id: the job and its own part;
	// NotFound for none.
	TopicsBatchJob(ctx context.Context, id string) (TopicsBatchJob, error)
	// RunTopicsBatch takes one step of the job: the next TopicsBatchPage
	// rows its search matches past its place and up to its highest id, each
	// changed, the counts and the place moved, a job queued made running
	// with its event; a step that finds no row left ends the job, done, or
	// partial when a row was left because it was full. The totals the job
	// was queued with grow when a page reaches rows that did not match then.
	// A search that no longer compiles (an extra attribute it names was
	// removed) ends the job failed with the reason. A job ended is answered
	// as it is. Each page is read before the transaction that
	// changes it, so a step that finds its place moved by another refuses
	// as a Precondition failure and changes nothing.
	RunTopicsBatch(ctx context.Context, id string, now time.Time) (TopicsBatchJob, error)
}

// TopicsBatch is a change of topics by search: the rows of Level that
// Condition matches, and the names added and removed on each.
type TopicsBatch struct {
	// Level is TopicPatient, TopicStudy or TopicSeries.
	Level string
	// Condition is the checked condition (query.Parse), nil for every row
	// of the level.
	Condition query.Node
	// Add and Remove are the names added and removed on each row, as a
	// TopicChange names them.
	Add, Remove []string
	// Masked says the caller is a masked key: the search is read with the
	// masked restriction, so only rows it may see are counted and changed.
	Masked bool
	// Now is when the search runs: a relative date counts back from its day.
	Now time.Time
}

// Validate returns an Invalid error unless b can be run.
func (b TopicsBatch) Validate() error {
	if !slices.Contains(TopicLevels, b.Level) {
		return invalid("a change of topics by search lists patients, studies or series")
	}
	if b.Condition != nil {
		if err := query.Check(b.Condition); err != nil {
			return fault.Wrap(fault.Invalid, err, err.Error())
		}
	}
	if len(b.Add) == 0 && len(b.Remove) == 0 {
		return invalid("a change of topics adds or removes at least one")
	}
	if err := validateTopicNames("adds", b.Add); err != nil {
		return err
	}
	if err := validateTopicNames("removes", b.Remove); err != nil {
		return err
	}
	for _, n := range b.Add {
		if slices.Contains(b.Remove, n) {
			return invalid("a change does not add and remove the same topic")
		}
	}
	return master.ValidateTime("time", b.Now)
}

// TopicsBatchQueue is a change of topics by search to make as a job.
type TopicsBatchQueue struct {
	TopicsBatch
	// ID is the job's id, given by the caller.
	ID string
	// By is the id of the key that asked, or TopicLocalOwner: each topic the
	// job adds records it as who added it.
	By string
}

// Validate returns an Invalid error unless q can be made.
func (q TopicsBatchQueue) Validate() error {
	if err := master.ValidateID("job id", q.ID); err != nil {
		return err
	}
	if !validKeyID(q.By) {
		return invalid("a topic's author is a key's id")
	}
	return q.TopicsBatch.Validate()
}

// TopicsBatchPreview is what a change of topics by search would change.
type TopicsBatchPreview struct {
	// Rows is how many rows the search matches, at most MaxTopicsBatchRows.
	Rows int64
	// First are the first rows in order of id, at most
	// MaxTopicsBatchPreview, by their labels to their level.
	First []label.Path
}

// TopicsBatchJob is a change of topics by search's own part. Its job's
// counts say how far it is: Instances and Series the rows the search
// matched when it was made, SeriesDone the rows it has reached,
// InstancesSent those it changed, InstancesWarned those it left as they were
// (holding the names already, or gone since), InstancesRefused those it left
// because the change would pass MaxTopicsPerRow.
type TopicsBatchJob struct {
	// Job is the job.
	Job Job
	// Level, Condition (as query.Print wrote it), Add and Remove are the
	// change.
	Level, Condition string
	Add, Remove      []string
	// By is who asked; Masked whether the key was masked.
	By     string
	Masked bool
	// After is the id of the last row the job reached, zero before the
	// first; Until the highest id the search matched when it was made.
	After, Until int64
}

// TopicsBatchBoundError is the refusal of a change of topics by search that
// matches more rows than MaxTopicsBatchRows.
func TopicsBatchBoundError() error {
	return fault.New(fault.Precondition, "the search matches more than "+strconv.Itoa(MaxTopicsBatchRows)+
		" rows, the most one change of topics by search covers; narrow the search, or change the rows in parts")
}
