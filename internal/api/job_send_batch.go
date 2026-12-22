// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The details of a batch send's entry beside detailSource (where its
// targets came from) and detailTargets (the targets as one long list,
// access.WithLists: whole when short, otherwise their count, the SHA-256
// of the whole list and as many numbered pieces as fit): how many jobs it
// made, and the fields its search compares.
const (
	detailJobs   = "jobs"
	detailFields = "fields"
)

// sendBatchDetails are what the log keeps of a batch send's request: its
// sender, whether its targets are listed or searched for, and for a search
// its level and the fields its condition compares, never a value.
func sendBatchDetails(b *v1.SendBatchJob) map[string]string {
	d := map[string]string{detailKind: "send_batch", detailSender: senderObject(b.GetSender()), detailSource: "targets"}
	if b.GetQuery() == "" {
		return d
	}
	d[detailSource] = "search"
	d[detailLevel] = clip(b.GetLevel(), 16)
	if n, err := batchCondition(b); err != nil {
		d[detailFields] = invalidValue
	} else if fields := query.Fields(n); len(fields) > 0 {
		d[detailFields] = clip(strings.Join(fields, ","), 512)
	}
	return d
}

// batchCondition reads a batch send's search, resolved at its level
// (resolveCondition), so an alias is searched and logged as the catalog
// field it names and a value that is not a UID is refused.
func batchCondition(b *v1.SendBatchJob) (query.Node, error) {
	if len(b.GetQuery()) > maxSearchQuery {
		return nil, invalid("send_batch.query", "is at most 4096 bytes")
	}
	node, err := query.Parse(b.GetQuery())
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "send_batch.query: "+err.Error())
	}
	level, err := sendBatchLevel(b.GetLevel())
	if err != nil {
		return nil, err
	}
	if node, err = search.Registry().Resolve(node, level); err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "send_batch.query: "+err.Error())
	}
	return node, nil
}

// sendBatchLevel reads a batch's level word: "patient", "study" or
// "series"; empty is "series".
func sendBatchLevel(l string) (query.Level, error) {
	switch l {
	case "", "series":
		return query.LevelSeries, nil
	case "study":
		return query.LevelStudy, nil
	case "patient":
		return query.LevelPatient, nil
	}
	return "", invalid("send_batch.level", `is "patient", "study" or "series"`)
}

// createSendBatch makes one send job per target of a batch send, in one
// transaction, with one audit entry; masked is what that entry adds of a
// masked key's send (maskedSend), nil for any other caller.
func (s jobService) createSendBatch(ctx context.Context, d access.Decision, p tenant.Pipeline, st tenant.Store, req *v1.CreateJobRequest,
	masked map[string]string) (*v1.CreateJobResponse, error) {
	c := s.c
	b := req.GetSendBatch()
	if err := senderName("send_batch.sender", b.GetSender()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	limit, err := c.values().OnTenant(st).SendBatchMax(ctx)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	targets, err := s.batchTargets(ctx, d, p, st, req.GetTenant(), b, limit)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	sb, ok := st.(tenant.SendBatches)
	if !ok {
		return nil, c.failIn(d, st, fault.New(fault.Internal, "api: the tenant's store makes no batch sends"))
	}
	base := c.newID()
	now := c.now()
	jobs := make([]tenant.NewJob, len(targets))
	paths := make([]string, len(targets))
	for i, t := range targets {
		id := base + "-" + strconv.Itoa(i+1)
		if master.ValidateID("job id", id) != nil {
			return nil, c.failIn(d, st, fault.New(fault.Internal, "api: the id source made a job id that is not valid"))
		}
		jobs[i] = tenant.NewJob{ID: id, Sender: b.GetSender(), Created: now, Target: t}
		paths[i] = labelPath(t.PatientLabel, t.StudyLabel, t.SeriesLabel)
	}
	details := access.WithLists(withDetails(sendBatchDetails(b), masked), access.DetailList{Key: detailTargets, Items: paths})
	details[detailJobs] = strconv.Itoa(len(jobs))
	made, err := sb.CreateSendJobs(ctx, jobs, changeEntry(d, access.Facts{Object: jobs[0].ID, Details: details}), c.roleGuard(d, master.RoleOperator))
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.sendersChanged(req.GetTenant())
	views := c.newJobViews(d, p, req.GetTenant())
	out := &v1.CreateJobResponse{Jobs: make([]*v1.Job, 0, len(made))}
	for _, j := range made {
		out.Jobs = append(out.Jobs, views.message(ctx, j))
	}
	out.Job = out.Jobs[0]
	return out, nil
}

// batchTargets returns a batch's targets, checked, the same target named
// twice kept once at its first place: those listed, or the rows its
// search matches now. More than limit is a precondition failure naming
// the setting; none is NotFound.
func (s jobService) batchTargets(ctx context.Context, d access.Decision, p tenant.Pipeline, st tenant.Store, tenantName string, b *v1.SendBatchJob,
	limit int) ([]tenant.JobTarget, error) {
	var out []tenant.JobTarget
	seen := map[tenant.JobTarget]bool{}
	add := func(t tenant.JobTarget) error {
		if seen[t] {
			return nil
		}
		seen[t] = true
		out = append(out, t)
		if len(out) > limit {
			return precondition("the batch names more than " + strconv.Itoa(limit) + " targets, the tenant's job.send-batch-max; send it in parts")
		}
		return nil
	}
	switch {
	case len(b.GetTargets()) > 0 && b.GetQuery() != "":
		return nil, invalid("send_batch.query", "is empty when targets are given: a batch names its targets or a search, never both")
	case len(b.GetTargets()) > 0:
		if b.GetLevel() != "" {
			return nil, invalid("send_batch.level", "is empty unless a query is given")
		}
		for i, t := range b.GetTargets() {
			path, err := byID(ctx, p, "send_batch.targets["+strconv.Itoa(i)+"].id", t.GetId(),
				labelsOf(t.GetPatientLabel(), t.GetStudyLabel(), t.GetSeriesLabel()), anyLevel...)
			if err != nil {
				return nil, err
			}
			jt := tenant.JobTarget{PatientLabel: path.Patient, StudyLabel: path.Study, SeriesLabel: path.Series}
			if err := jt.Validate(); err != nil {
				return nil, fieldOf("send_batch.targets["+strconv.Itoa(i)+"]", err)
			}
			if jt.Whole() {
				return nil, invalid("send_batch.targets["+strconv.Itoa(i)+"].patient_label", "is required")
			}
			if err := add(jt); err != nil {
				return nil, err
			}
		}
	case b.GetQuery() != "":
		if err := s.searchTargets(ctx, d, p, st, tenantName, b, add); err != nil {
			return nil, err
		}
		if len(out) == 0 {
			return nil, fault.New(fault.NotFound, "the search matches no row: the batch has no target")
		}
	default:
		return nil, invalid("send_batch.targets", "or send_batch.query is required: what the batch sends")
	}
	return out, nil
}

// searchTargets calls add with each row a batch's search matches now, a
// page of 1000 at a time, until add refuses one.
//
// A masked key's search is judged as its search through SearchService is,
// under the tenant's mask: with the mask on, a condition on a field the
// mask withholds is refused and the search counts against the key's bound
// per hour, since which rows a batch takes would otherwise tell the values
// the mask hides; with it off, rows archived as received match nothing.
func (s jobService) searchTargets(ctx context.Context, d access.Decision, p tenant.Pipeline, st tenant.Store, tenantName string, b *v1.SendBatchJob,
	add func(tenant.JobTarget) error) error {
	node, err := batchCondition(b)
	if err != nil {
		return err
	}
	level, err := sendBatchLevel(b.GetLevel())
	if err != nil {
		return err
	}
	q := tenant.SearchQuery{Level: level, Condition: node, Hide: originalsFor(d) == tenant.OriginalsHidden, Now: s.c.now(),
		Page: master.Page{Limit: 1000}}
	m, err := s.c.maskFor(ctx, d, st, tenantName)
	if err != nil {
		return err
	}
	if m != nil {
		command := "nopacs job create " + tenantName + " --sender " + b.GetSender() + " --from-search '<the same condition>' --level " + string(level)
		if _, _, err := s.c.maskSearch(d, m, &q, command); err != nil {
			return err
		}
	}
	for {
		got, err := p.Search(ctx, q)
		if err != nil {
			return err
		}
		for _, it := range got.Patients {
			if err := add(tenant.JobTarget{PatientLabel: it.Label}); err != nil {
				return err
			}
		}
		for _, it := range got.Studies {
			if err := add(tenant.JobTarget{PatientLabel: it.PatientLabel, StudyLabel: it.Label}); err != nil {
				return err
			}
		}
		for _, it := range got.Series {
			if err := add(tenant.JobTarget{PatientLabel: it.PatientLabel, StudyLabel: it.StudyLabel, SeriesLabel: it.Label}); err != nil {
				return err
			}
		}
		if got.Next == "" {
			return nil
		}
		q.Page.Cursor = got.Next
	}
}

// repeatedBatch answers, for the caller of d, a batch send sent again with its request id: the
// jobs the first made, whose ids are the first's base followed by "-1",
// "-2" and so on, read in turn until one is not there.
func (s jobService) repeatedBatch(ctx context.Context, d access.Decision, p tenant.Pipeline, tenantName, first string) (*v1.CreateJobResponse, error) {
	base, ok := strings.CutSuffix(first, "-1")
	if !ok {
		return nil, fault.New(fault.Internal, "api: a batch send's first job has no batch id")
	}
	views := s.c.newJobViews(d, p, tenantName)
	out := &v1.CreateJobResponse{}
	for i := 1; i <= tenant.MaxSendBatch; i++ {
		j, err := p.Job(ctx, base+"-"+strconv.Itoa(i))
		if fault.KindOf(err) == fault.NotFound && i > 1 {
			break
		}
		if err != nil {
			return nil, err
		}
		out.Jobs = append(out.Jobs, views.message(ctx, j))
	}
	out.Job = out.Jobs[0]
	return out, nil
}
