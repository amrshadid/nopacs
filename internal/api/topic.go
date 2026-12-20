// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strconv"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// topicService is TopicService: the topics of a tenant's patients, studies
// and series, names a person attaches to a row that nothing the archive
// does reads (tenant.Topics).
type topicService struct{ c *core }

var _ nopacsv1connect.TopicServiceHandler = topicService{}

// detailTopics names, in a change's entry, the topic names it asked to add
// or remove: names are not secret by their alphabet. A list's entry keeps
// its level under detailLevel.
const detailTopics = "topics"

// topicPath returns the labels a request's target names.
func topicPath(t *v1.TopicTarget) label.Path {
	return label.Path{Patient: t.GetPatientLabel(), Study: t.GetStudyLabel(), Series: t.GetSeriesLabel()}
}

// topicObject is the object of a topics entry: the target's labels, as
// labelPath writes them.
func topicObject(t *v1.TopicTarget) string {
	return labelPath(t.GetPatientLabel(), t.GetStudyLabel(), t.GetSeriesLabel())
}

// topicDetails are what the log keeps of a change: the names asked, those
// that cannot be a topic written invalidValue, clipped to fit an entry, and
// how many were asked, so a clipped list still tells the reader that names
// are missing from it.
func topicDetails(names []string) map[string]string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if tenant.ValidateTopicName(n) != nil {
			n = invalidValue
		}
		out = append(out, n)
	}
	return map[string]string{
		detailTopics: tenant.TopicNamesText(out, 512),
		detailCount:  strconv.Itoa(len(names)),
	}
}

// topicLevels map the port's levels and the contract's.
var topicLevels = map[string]v1.TopicLevel{
	tenant.TopicPatient: v1.TopicLevel_TOPIC_LEVEL_PATIENT,
	tenant.TopicStudy:   v1.TopicLevel_TOPIC_LEVEL_STUDY,
	tenant.TopicSeries:  v1.TopicLevel_TOPIC_LEVEL_SERIES,
}

// topicLevelName returns the port's level of a list's filter: "" for
// unspecified, Invalid for a number the contract does not define.
func topicLevelName(l v1.TopicLevel) (string, error) {
	if l == v1.TopicLevel_TOPIC_LEVEL_UNSPECIFIED {
		return "", nil
	}
	for name, v := range topicLevels {
		if v == l {
			return name, nil
		}
	}
	return "", invalid("level", "is a level the contract defines")
}

// rowTopicsMessage returns a row's topics as the contract writes them.
func rowTopicsMessage(r tenant.TopicRow) *v1.RowTopics {
	m := &v1.RowTopics{Target: &v1.TopicTarget{PatientLabel: r.Path.Patient, StudyLabel: r.Path.Study, SeriesLabel: r.Path.Series},
		Level: topicLevels[tenant.TopicLevelOf(r.Path)], PatientId: r.IDs.Patient, StudyId: r.IDs.Study, SeriesId: r.IDs.Series}
	for _, t := range r.Topics {
		m.Topics = append(m.Topics, &v1.TopicEntry{Topic: t.Name, Added: timestamp(t.Added), AddedByKeyId: t.AddedBy})
	}
	return m
}

// topicAuthor returns who a change of the caller is recorded as made by:
// its key's id, or tenant.TopicLocalOwner for the local operator.
func topicAuthor(d access.Decision) string {
	p := d.Principal()
	if p.IsLocalOperator() {
		return tenant.TopicLocalOwner
	}
	return p.KeyID()
}

// targetPath checks a request's target and returns its labels.
func targetPath(t *v1.TopicTarget) (label.Path, error) {
	if t == nil {
		return label.Path{}, invalid("target", "is required")
	}
	p := topicPath(t)
	if err := tenant.ValidateTopicPath(p); err != nil {
		return p, fieldOf("target", err)
	}
	return p, nil
}

// changeTopics does AddTopics' and RemoveTopics' work: the change in one
// transaction with its entry, under the guard that the caller still holds
// writer; a row a relabel moved is answered with where it is now.
func (c *core) changeTopics(ctx context.Context, procedure, tenantName string, target *v1.TopicTarget, names []string, add bool) (tenant.TopicChanged, error) {
	d, err := c.changing(ctx, procedure)
	if err != nil {
		return tenant.TopicChanged{}, err
	}
	p, st, err := c.inTenant(ctx, d, tenantName, nil)
	if err != nil {
		return tenant.TopicChanged{}, err
	}
	refuse := func(err error) error { return c.failNow(ctx, d, st, access.Facts{}, err) }
	path, err := targetPath(target)
	if err != nil {
		return tenant.TopicChanged{}, refuse(err)
	}
	if len(names) == 0 {
		return tenant.TopicChanged{}, refuse(invalid("topics", "names at least one topic"))
	}
	ch := tenant.TopicChange{Path: path, By: topicAuthor(d), Masked: d.Masked(), Now: c.now()}
	if add {
		ch.Add = names
	} else {
		ch.Remove = names
	}
	if err := ch.Validate(); err != nil {
		return tenant.TopicChanged{}, refuse(fieldOf("topics", err))
	}
	got, err := p.ChangeTopics(ctx, ch, changeEntry(d, access.Facts{}), c.roleGuard(d, master.RoleWriter))
	if err != nil {
		if _, refusal := access.RefusedAtChange(err); refusal != nil {
			return tenant.TopicChanged{}, c.failWith(d, st, access.Facts{}, err)
		}
		return tenant.TopicChanged{}, refuse(relabeled(ctx, st, path, err))
	}
	return got, nil
}

// AddTopics adds topics to a row.
func (s topicService) AddTopics(ctx context.Context, req *v1.AddTopicsRequest) (*v1.AddTopicsResponse, error) {
	got, err := s.c.changeTopics(ctx, nopacsv1connect.TopicServiceAddTopicsProcedure, req.GetTenant(), req.GetTarget(), req.GetTopics(), true)
	if err != nil {
		return nil, err
	}
	return &v1.AddTopicsResponse{Row: rowTopicsMessage(got.Row), Added: got.Added}, nil
}

// RemoveTopics removes topics from a row.
func (s topicService) RemoveTopics(ctx context.Context, req *v1.RemoveTopicsRequest) (*v1.RemoveTopicsResponse, error) {
	got, err := s.c.changeTopics(ctx, nopacsv1connect.TopicServiceRemoveTopicsProcedure, req.GetTenant(), req.GetTarget(), req.GetTopics(), false)
	if err != nil {
		return nil, err
	}
	return &v1.RemoveTopicsResponse{Row: rowTopicsMessage(got.Row), Removed: got.Removed}, nil
}

// GetTopics answers a row's topics, as the caller may see the row.
func (s topicService) GetTopics(ctx context.Context, req *v1.GetTopicsRequest) (*v1.GetTopicsResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.TopicServiceGetTopicsProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	path, err := targetPath(req.GetTarget())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	row, err := p.TopicsOf(ctx, path, d.Masked())
	if err != nil {
		return nil, c.failIn(d, st, relabeled(ctx, st, path, err))
	}
	c.done(d, st)
	return &v1.GetTopicsResponse{Row: rowTopicsMessage(row)}, nil
}

// ListTopicNames answers a page of the topic names in use, counted over the
// rows the caller may see.
func (s topicService) ListTopicNames(ctx context.Context, req *v1.ListTopicNamesRequest) (*v1.ListTopicNamesResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.TopicServiceListTopicNamesProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	level, err := topicLevelName(req.GetLevel())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	names, next, err := p.ListTopicNames(ctx, tenant.TopicNameFilter{Level: level, Masked: d.Masked()}, page)
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	c.done(d, st)
	out := &v1.ListTopicNamesResponse{NextPageToken: next}
	for _, n := range names {
		out.Names = append(out.Names, &v1.TopicName{Topic: n.Name, Level: topicLevels[n.Level], Rows: n.Rows})
	}
	return out, nil
}

// topicsChangedMessage returns a topics_changed event's payload as the
// contract writes it.
func topicsChangedMessage(p *tenant.TopicsChanged) *v1.Event_TopicsChanged {
	return &v1.Event_TopicsChanged{TopicsChanged: &v1.TopicsChanged{Level: topicLevels[p.Level], PatientLabel: p.PatientLabel,
		StudyLabel: p.StudyLabel, SeriesLabel: p.SeriesLabel, PatientId: p.PatientID, StudyId: p.StudyID, SeriesId: p.SeriesID,
		Added: p.Added, Removed: p.Removed}}
}

// topicLevelDetail is a list's audit detail of its level: the contract's
// name, or invalidValue for a number it does not define.
func topicLevelDetail(l v1.TopicLevel) map[string]string {
	if l == v1.TopicLevel_TOPIC_LEVEL_UNSPECIFIED {
		return nil
	}
	if _, err := topicLevelName(l); err != nil {
		return map[string]string{detailLevel: invalidValue}
	}
	return map[string]string{detailLevel: l.String()}
}
