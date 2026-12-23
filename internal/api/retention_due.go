// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strconv"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// dueMessage returns a due study as the contract writes it.
func dueMessage(s tenant.DueStudy) *v1.DueStudy {
	return &v1.DueStudy{PatientLabel: s.PatientLabel, StudyLabel: s.StudyLabel, Rule: s.Rule, Action: actionMessage(s.Action),
		StartTime: timestamp(s.Start), DueTime: timestamp(s.Due), Held: s.Held, Instances: s.Instances, Bytes: s.Bytes, Undone: s.Undone}
}

// ListDueStudies answers a page of the studies due now, oldest due
// first.
func (s retentionService) ListDueStudies(ctx context.Context, req *v1.ListDueStudiesRequest) (*v1.ListDueStudiesResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.RetentionServiceListDueStudiesProcedure)
	if err != nil {
		return nil, err
	}
	facts := access.Facts{Details: map[string]string{detailRule: req.GetRule(), detailIncludeHeld: strconv.FormatBool(req.GetIncludeHeld())}}
	if req.GetDueBefore() != nil {
		facts.Details[detailDueBefore] = req.GetDueBefore().AsTime().UTC().Format(time.RFC3339)
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), facts.Details)
	if err != nil {
		return nil, err
	}
	if req.GetRule() != "" {
		if err := itemName("rule", req.GetRule()); err != nil {
			return nil, c.failWith(d, st, facts, err)
		}
	}
	var before time.Time
	if req.GetDueBefore() != nil {
		if req.GetDueBefore().CheckValid() != nil || master.ValidateTime("due_before", req.GetDueBefore().AsTime()) != nil {
			return nil, c.failWith(d, st, facts, invalid("due_before", "is a valid time"))
		}
		before = req.GetDueBefore().AsTime().UTC()
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	rs, err := retention(st)
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	now := c.now()
	if req.GetRule() != "" {
		if _, err := rs.RetentionRule(ctx, req.GetRule(), now); err != nil {
			return nil, c.failWith(d, st, facts, ruleError(err))
		}
	}
	filter := tenant.DueFilter{Rule: req.GetRule(), IncludeHeld: req.GetIncludeHeld(), Now: now, Before: before}
	items, next, err := rs.DueStudies(ctx, filter, page)
	if err != nil {
		return nil, c.failWith(d, st, facts, listError(err, page.Cursor))
	}
	out := &v1.ListDueStudiesResponse{Studies: make([]*v1.DueStudy, 0, len(items))}
	// A masked key is not listed a study the catalog leaves out of its
	// answers (one holding an instance archived as received, or one it
	// cannot vouch for): its labels, counts and dates would name it. A page
	// short of what was asked would count it too (one empty page with a
	// token per study left out), so the store is read on, for only as many
	// studies as the page still lacks, until the page is full or the list
	// ends. The reads are bounded (maxDueStudyReads) so one call over a
	// tenant of studies all left out stays a bounded amount of work; past
	// the bound the page is answered short, with the token that goes on.
	w := withholderFor(ctx, d, p)
	for reads := 1; ; reads++ {
		left := false
		for _, it := range items {
			if w.withholds(label.Path{Patient: it.PatientLabel, Study: it.StudyLabel}) {
				left = true
				continue
			}
			out.Studies = append(out.Studies, dueMessage(it))
		}
		if !left || next == "" || len(out.Studies) >= page.Limit || reads >= maxDueStudyReads {
			break
		}
		more := master.Page{Cursor: next, Limit: page.Limit - len(out.Studies)}
		if items, next, err = rs.DueStudies(ctx, filter, more); err != nil {
			return nil, c.failWith(d, st, facts, err)
		}
	}
	out.NextPageToken = next
	c.record(d, st, master.OutcomeDone, "", facts)
	return out, nil
}

// maxDueStudyReads bounds the store's pages one ListDueStudies call reads
// for a masked key whose page loses studies the catalog leaves out.
const maxDueStudyReads = 100
