// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strconv"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The details of a change of topics by search's entry, beside detailLevel,
// the fields its search compares (conditionDetails), detailCount (how many
// names were asked in all) and detailJob: the names it adds and removes,
// each list as topicDetails writes one.
const (
	detailAdd    = "add"
	detailRemove = "remove"
)

// topicNamesDetail is a list of names as an entry keeps it: each name
// that cannot be a topic written invalidValue, the list clipped to fit.
func topicNamesDetail(names []string) string {
	return topicDetails(names)[detailTopics]
}

// topicsBatchDetails are what the log keeps of a change of topics by
// search: its level ("invalid" for a number the contract does not define),
// the catalog fields its search compares, never a value (as a search's own
// entry keeps them), the names added and removed and how many in all.
func topicsBatchDetails(r *v1.ChangeTopicsBySearchRequest) map[string]string {
	details := map[string]string{detailCount: strconv.Itoa(len(r.GetAdd()) + len(r.GetRemove()))}
	level := query.LevelSeries
	if name, err := topicLevelName(r.GetLevel()); err != nil {
		details[detailLevel] = invalidValue
	} else if name != "" {
		details[detailLevel] = name
		level = query.Level(name)
	}
	conditionDetails(details, r.GetQuery(), level)
	if len(r.GetAdd()) > 0 {
		details[detailAdd] = topicNamesDetail(r.GetAdd())
	}
	if len(r.GetRemove()) > 0 {
		details[detailRemove] = topicNamesDetail(r.GetRemove())
	}
	return details
}

// topicsBatchOf returns the change a request asks for, checked: a level the
// request names, its search parsed and resolved as SearchService.Search
// reads one, and the names as a change by search takes them.
func topicsBatchOf(req *v1.ChangeTopicsBySearchRequest, d access.Decision, now time.Time) (tenant.TopicsBatch, error) {
	level, err := topicLevelName(req.GetLevel())
	if err != nil {
		return tenant.TopicsBatch{}, err
	}
	if level == "" {
		return tenant.TopicsBatch{}, invalid("level", "is TOPIC_LEVEL_PATIENT, TOPIC_LEVEL_STUDY or TOPIC_LEVEL_SERIES")
	}
	node, err := searchCondition(&v1.SearchRequest{Query: req.GetQuery()})
	if err != nil {
		return tenant.TopicsBatch{}, err
	}
	if node, err = resolveCondition(node, query.Level(level)); err != nil {
		return tenant.TopicsBatch{}, err
	}
	if len(req.GetAdd()) == 0 && len(req.GetRemove()) == 0 {
		return tenant.TopicsBatch{}, invalid("add", "or remove names at least one topic")
	}
	b := tenant.TopicsBatch{Level: level, Condition: node, Add: req.GetAdd(), Remove: req.GetRemove(), Masked: d.Masked(), Now: now}
	if err := b.Validate(); err != nil {
		return b, err
	}
	return b, nil
}

// topicBatches returns the store's changes of topics by search, or an
// Internal fault for one that keeps none: a mistake of the code, since
// every driver does.
func topicBatches(st tenant.Store) (tenant.TopicBatches, error) {
	tb, ok := st.(tenant.TopicBatches)
	if !ok {
		return nil, fault.New(fault.Internal, "api: the tenant's store keeps no changes of topics by search")
	}
	return tb, nil
}

// jobHidden reports whether the caller of d may not see the job j: a masked
// key sees a change of topics by search only when a masked key made it.
// Such a job's counts are of rows the masked key may not see, and its
// search is its author's own words, so for that key the job does not
// exist. A job whose own part cannot be read is hidden: the rule fails
// closed.
func jobHidden(ctx context.Context, d access.Decision, p tenant.Pipeline, j tenant.Job) bool {
	hidden, err := judgeJob(ctx, d, p, j)
	return hidden || err != nil
}

// judgeJob is jobHidden's decision, with the error of a job whose own part
// could not be read, which decides nothing: a caller that keeps decisions
// keeps none then.
func judgeJob(ctx context.Context, d access.Decision, p tenant.Pipeline, j tenant.Job) (bool, error) {
	if d.Masked() && j.Kind == tenant.JobRejection {
		// A rejection's job is never a masked key's: the rejection itself
		// does not exist for it (RejectionService).
		return true, nil
	}
	if !d.Masked() || j.Kind != tenant.JobTopicsBatch {
		return false, nil
	}
	tb, ok := p.(tenant.TopicBatches)
	if !ok {
		return true, nil
	}
	tj, err := tb.TopicsBatchJob(ctx, j.ID)
	if err != nil {
		return true, err
	}
	return !tj.Masked, nil
}

// noJobFor returns the answer for a job id the tenant does not have when
// the caller of d may not see the job of id (jobHidden), word for word,
// and nil otherwise: a method that takes a job's id asks it before it
// reads or changes the job. An id the tenant does not have is left to the
// method's own read, which answers it; a read that fails is the answer, so
// the method never acts on a job it could not judge.
func noJobFor(ctx context.Context, d access.Decision, p tenant.Pipeline, id string) error {
	if !d.Masked() {
		return nil
	}
	j, err := p.Job(ctx, id)
	if fault.KindOf(err) == fault.NotFound {
		return nil
	}
	if err != nil {
		return err
	}
	if jobHidden(ctx, d, p, j) {
		return fault.New(fault.NotFound, messageNoJob)
	}
	return nil
}

// ChangeTopicsBySearch answers a change of topics by search's preview, or
// makes its job. The job's runner is the server's: it changes the rows
// page by page.
func (s topicService) ChangeTopicsBySearch(ctx context.Context, req *v1.ChangeTopicsBySearchRequest) (*v1.ChangeTopicsBySearchResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.TopicServiceChangeTopicsBySearchProcedure)
	if err != nil {
		return nil, err
	}
	facts := access.Facts{Details: topicsBatchDetails(req)}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), facts.Details)
	if err != nil {
		return nil, err
	}
	b, err := topicsBatchOf(req, d, c.now())
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	tb, err := topicBatches(st)
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	if req.GetValidateOnly() {
		pv, err := tb.PreviewTopicsBatch(ctx, b)
		if err != nil {
			return nil, c.failWith(d, st, facts, err)
		}
		c.record(d, st, master.OutcomeDone, "", facts)
		out := &v1.ChangeTopicsBySearchResponse{Rows: pv.Rows}
		for _, path := range pv.First {
			out.First = append(out.First, &v1.TopicTarget{PatientLabel: path.Patient, StudyLabel: path.Study, SeriesLabel: path.Series})
		}
		return out, nil
	}
	id := c.newID()
	if master.ValidateID("job id", id) != nil {
		return nil, c.failWith(d, st, facts, fault.New(fault.Internal, "api: the id source made a job id that is not valid"))
	}
	facts.Details[detailJob] = id
	job, err := tb.ChangeTopicsBySearch(ctx, tenant.TopicsBatchQueue{TopicsBatch: b, ID: id, By: topicAuthor(d)},
		changeEntry(d, facts), c.roleGuard(d, master.RoleWriter))
	if err != nil {
		// The entry of a failure names no job: none was made.
		delete(facts.Details, detailJob)
		return nil, c.failWith(d, st, facts, err)
	}
	c.sendersChanged(req.GetTenant()) // a quiet tenant's job loops start the change now
	return &v1.ChangeTopicsBySearchResponse{Rows: job.Counts.Series, Job: c.newJobViews(d, p, req.GetTenant()).message(ctx, job)}, nil
}
