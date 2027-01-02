// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strconv"
	"unicode/utf8"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// catalogService is CatalogService: the patients, studies and series a
// tenant holds, read from its database alone.
type catalogService struct{ c *core }

var _ nopacsv1connect.CatalogServiceHandler = catalogService{}

// orderOf returns the order a request asks for. An unspecified order is
// newest first; a number the contract does not define is invalid.
func orderOf(o v1.CatalogOrder) (tenant.CatalogOrder, error) {
	switch o {
	case v1.CatalogOrder_CATALOG_ORDER_UNSPECIFIED, v1.CatalogOrder_CATALOG_ORDER_NEWEST:
		return tenant.OrderNewest, nil
	case v1.CatalogOrder_CATALOG_ORDER_LABEL:
		return tenant.OrderLabel, nil
	case v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE:
		return tenant.OrderStudyDate, nil
	case v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION:
		return tenant.OrderSeriesDescription, nil
	case v1.CatalogOrder_CATALOG_ORDER_VISIT:
		return tenant.OrderVisit, nil
	}
	return tenant.OrderNewest, invalid("order", "is an order the contract defines")
}

// rangeOf returns the time range of a request, each bound checked.
func rangeOf(start, end *timestamppb.Timestamp) (tenant.TimeRange, error) {
	var r tenant.TimeRange
	var err error
	if r.Start, err = filterTime("start_time", start); err != nil {
		return r, err
	}
	if r.End, err = filterTime("end_time", end); err != nil {
		return r, err
	}
	if !r.Start.IsZero() && !r.End.IsZero() && !r.End.After(r.Start) {
		return r, invalid("end_time", "is after start_time")
	}
	return r, nil
}

// withFilter returns the port's Invalid error of a filter that no index
// serves or that holds a value that is not valid, as the request's: the
// message is the port's, which names what is served.
func withFilter(err error) error {
	if fault.KindOf(err) != fault.Invalid {
		return err
	}
	return fault.Wrap(fault.Invalid, err, "filters: "+fault.Message(err))
}

// patientMessage returns a patient as the contract writes it.
func patientMessage(s tenant.CatalogPatient) *v1.Patient {
	return &v1.Patient{
		Id: s.ID, Label: s.Label, StudyCount: s.Studies, InstanceCount: s.Instances, SizeBytes: s.Bytes,
		ArchiveTime: timestamp(s.Created), UpdateTime: timestamp(s.Updated),
	}
}

// studyMessage returns a study as the contract writes it.
func studyMessage(s tenant.CatalogStudy) *v1.Study {
	return &v1.Study{
		Id: s.ID, PatientId: s.PatientID, PatientLabel: s.PatientLabel, Label: s.Label, StudyInstanceUid: s.StudyUID, StudyDate: s.StudyDate,
		Modalities: append([]string(nil), s.Modalities...), SeriesCount: s.Series, InstanceCount: s.Instances,
		SizeBytes: s.Bytes, Storage: s.Storage, Receiver: s.Receiver,
		ArchiveTime: timestamp(s.Created), UpdateTime: timestamp(s.Updated),
		VisitNumber: s.VisitNumber, VisitIndex: s.VisitIndex, StudyDescription: s.Description,
	}
}

// seriesMessage returns a series as the contract writes it. A series number is
// answered only when the series' files held one.
func seriesMessage(s tenant.CatalogSeries) *v1.Series {
	m := &v1.Series{
		Id: s.ID, StudyId: s.StudyID, PatientId: s.PatientID, PatientLabel: s.PatientLabel, StudyLabel: s.StudyLabel, Label: s.Label, SeriesInstanceUid: s.SeriesUID,
		Modality: s.Values.Modality, SeriesDescription: s.Values.SeriesDescription,
		InstanceCount: s.Instances, SizeBytes: s.Bytes, Storage: s.Storage,
		ManifestSha256: s.ManifestSHA256.String(), Receiver: s.Receiver,
		ArchiveTime: timestamp(s.Created), UpdateTime: timestamp(s.Updated),
		RunNumber: s.Run.Number,
	}
	if s.Values.HasSeriesNumber {
		n := s.Values.SeriesNumber
		m.SeriesNumber = &n
	}
	writeAttributes(m, s.Attributes)
	return m
}

// listedTopics returns the topics of the row at index i of a listed page
// (tenant.CatalogPage.Topics), none for a row whose counts are withheld
// (a row archived as received, for a masked key, whose search
// never lists): the names put on such a row are no more shown than its
// values, and TopicService.GetTopics answers it not found.
func listedTopics(topics [][]string, i int, withheld bool) []string {
	if withheld {
		return nil
	}
	return rowTopics(topics, i)
}

// noStudySeen reports whether none of the patient's studies is one a masked
// key may see (none is archived de-identified): the rule TopicService
// applies, which answers such a patient not found, so its topics are not
// listed either, whether or not the tenant's mask is on.
func noStudySeen(ctx context.Context, p tenant.StudyReads, patientLabel string) (bool, error) {
	got, err := p.ListStudies(ctx, tenant.StudyFilter{PatientLabel: patientLabel, Order: tenant.OrderLabel, Originals: tenant.OriginalsOmitted}, master.Page{Limit: 1})
	if err != nil {
		return false, err
	}
	return len(got.Items) == 0, nil
}

// ListPatients answers a page of a tenant's patients.
func (s catalogService) ListPatients(ctx context.Context, req *v1.ListPatientsRequest) (*v1.ListPatientsResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.CatalogServiceListPatientsProcedure)
	if err != nil {
		return nil, err
	}
	details := catalogFilterDetails(req.GetLabelPrefix(), req.GetOrder())
	timeDetails(details, req.GetStartTime().AsTime(), req.GetStartTime() != nil, req.GetEndTime().AsTime(), req.GetEndTime() != nil)
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), details)
	if err != nil {
		return nil, err
	}
	f := tenant.PatientFilter{LabelPrefix: req.GetLabelPrefix()}
	if f.Order, err = orderOf(req.GetOrder()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if f.Range, err = rangeOf(req.GetStartTime(), req.GetEndTime()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	m, err := c.maskFor(ctx, d, st, req.GetTenant())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := m.timeFilter(!f.Range.IsZero()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := f.Validate(); err != nil {
		return nil, c.failIn(d, st, withFilter(err))
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	got, err := p.ListPatients(ctx, f, page)
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	out := &v1.ListPatientsResponse{Patients: make([]*v1.Patient, 0, len(got.Items)), NextPageToken: got.Next, TotalCount: got.Total}
	if m != nil {
		out.MaskNotice = m.notice()
	}
	msgs, err := patientMessagesFor(ctx, p, d.Masked(), m, got.Items)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	for i, it := range got.Items {
		pm := msgs[i]
		unseen := false
		if d.Masked() && len(rowTopics(got.Topics, i)) > 0 {
			if unseen, err = noStudySeen(ctx, p, it.Label); err != nil {
				return nil, c.failIn(d, st, err)
			}
		}
		pm.Topics = listedTopics(got.Topics, i, pm.GetCountsWithheld() || unseen)
		out.Patients = append(out.Patients, pm)
	}
	c.done(d, st)
	return out, nil
}

// GetPatient answers one patient.
func (s catalogService) GetPatient(ctx context.Context, req *v1.GetPatientRequest) (*v1.GetPatientResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.CatalogServiceGetPatientProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	path, err := byID(ctx, p, "id", req.GetId(), labelsOf(req.GetPatientLabel(), "", ""), patientLevel...)
	if err != nil {
		return nil, c.failIn(d, st, waitingRecord(ctx, d, p, req.GetId(), err))
	}
	if err := tenant.ValidateLabel("patient", path.Patient); err != nil {
		return nil, c.failIn(d, st, fieldOf("patient_label", err))
	}
	got, err := p.CatalogPatient(ctx, path.Patient)
	if err != nil {
		return nil, c.failIn(d, st, relabeled(ctx, st, path, err))
	}
	m, err := c.maskFor(ctx, d, st, req.GetTenant())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	pm, err := patientMessageFor(ctx, p, d.Masked(), m, got)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.done(d, st)
	out := &v1.GetPatientResponse{Patient: pm}
	if m != nil {
		out.MaskNotice = m.notice()
	}
	return out, nil
}

// ListStudies answers a page of a tenant's studies.
func (s catalogService) ListStudies(ctx context.Context, req *v1.ListStudiesRequest) (*v1.ListStudiesResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.CatalogServiceListStudiesProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), studyFilterDetails(req))
	if err != nil {
		return nil, err
	}
	parent, err := byID(ctx, p, "patient_id", req.GetPatientId(), labelsOf(req.GetPatientLabel(), "", ""), patientLevel...)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	f := tenant.StudyFilter{
		PatientLabel: parent.Patient, LabelPrefix: req.GetLabelPrefix(),
		StudyDateStart: req.GetStudyDateStart(), StudyDateEnd: req.GetStudyDateEnd(),
		Modality: req.GetModality(), Receiver: req.GetReceiver(),
	}
	m, err := c.maskFor(ctx, d, st, req.GetTenant())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if f.Order, err = orderOf(req.GetOrder()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	// A list by study date, or with a range of them, sorts and keeps rows
	// by their true dates: under the mask only when it shows them as they
	// are. A patient's visit order is the order of its dates, which a date
	// moved by the patient's one shift keeps.
	shown := true
	switch {
	case f.StudyDateStart != "" || f.StudyDateEnd != "" || f.Order == tenant.OrderStudyDate:
		shown = m.keeps(tagStudyDate)
	case f.Order == tenant.OrderVisit:
		shown = m != nil && m.dates() != profile.MaskHidden
	}
	f.Originals = listOriginals(d, m, shown)
	if f.Range, err = rangeOf(req.GetStartTime(), req.GetEndTime()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if f.ChangedSince, err = filterTime("changed_since", req.GetChangedSince()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := m.timeFilter(!f.Range.IsZero() || !f.ChangedSince.IsZero()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := f.Validate(); err != nil {
		return nil, c.failIn(d, st, withFilter(err))
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	got, err := p.ListStudies(ctx, f, page)
	if err != nil {
		return nil, c.failIn(d, st, relabeled(ctx, st, filterPath(f.PatientLabel, ""), listError(err, page.Cursor)))
	}
	if err := describeStudies(ctx, p, got.Items); err != nil {
		return nil, c.failIn(d, st, err)
	}
	out := &v1.ListStudiesResponse{Studies: make([]*v1.Study, 0, len(got.Items)), NextPageToken: got.Next, TotalCount: got.Total}
	for i, it := range got.Items {
		sm := studyMessageFor(d.Masked(), m, it)
		sm.Topics = listedTopics(got.Topics, i, sm.GetCountsWithheld() || (d.Masked() && it.AsReceived))
		out.Studies = append(out.Studies, sm)
	}
	if m != nil {
		out.MaskNotice = m.notice()
	}
	c.done(d, st)
	return out, nil
}

// GetStudy answers one study.
func (s catalogService) GetStudy(ctx context.Context, req *v1.GetStudyRequest) (*v1.GetStudyResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.CatalogServiceGetStudyProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	path, err := byID(ctx, p, "id", req.GetId(), labelsOf(req.GetPatientLabel(), req.GetStudyLabel(), ""), studyLevel...)
	if err != nil {
		return nil, c.failIn(d, st, waitingRecord(ctx, d, p, req.GetId(), err))
	}
	named := namedByID(req.GetId(), nil, path)
	if err := tenant.ValidateLabel("patient", path.Patient); err != nil {
		return nil, c.failWith(d, st, named, fieldOf("patient_label", err))
	}
	if err := tenant.ValidateLabel("study", path.Study); err != nil {
		return nil, c.failWith(d, st, named, fieldOf("study_label", err))
	}
	got, err := p.CatalogStudy(ctx, path.Patient, path.Study)
	if err != nil {
		return nil, c.failWith(d, st, named, relabeled(ctx, st, path, err))
	}
	rows := []tenant.CatalogStudy{got}
	if err := describeStudies(ctx, p, rows); err != nil {
		return nil, c.failWith(d, st, named, err)
	}
	m, err := c.maskFor(ctx, d, st, req.GetTenant())
	if err != nil {
		return nil, c.failWith(d, st, named, err)
	}
	c.record(d, st, master.OutcomeDone, "", named)
	out := &v1.GetStudyResponse{Study: studyMessageFor(d.Masked(), m, rows[0])}
	if m != nil {
		out.MaskNotice = m.notice()
	}
	return out, nil
}

// ListSeries answers a page of a tenant's series.
func (s catalogService) ListSeries(ctx context.Context, req *v1.ListSeriesRequest) (*v1.ListSeriesResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.CatalogServiceListSeriesProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), seriesFilterDetails(req))
	if err != nil {
		return nil, err
	}
	labels := labelsOf(req.GetPatientLabel(), req.GetStudyLabel(), "")
	if req.GetPatientId() != "" && req.GetStudyId() != "" {
		return nil, c.failIn(d, st, fieldOf("study_id", fault.New(fault.Invalid, "a list names a patient's id or a study's, not both")))
	}
	parent, err := byID(ctx, p, "patient_id", req.GetPatientId(), labels, patientLevel...)
	if err == nil {
		parent, err = byID(ctx, p, "study_id", req.GetStudyId(), parent, studyLevel...)
	}
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if n := utf8.RuneCountInString(req.GetSeriesDescriptionPrefix()); n > tenant.MaxSeriesDescriptionLength {
		return nil, c.failIn(d, st, fieldOf("series_description_prefix", fault.New(fault.Invalid,
			"a series description prefix is at most "+strconv.Itoa(tenant.MaxSeriesDescriptionLength)+" characters, folding makes it longer")))
	}
	f := tenant.SeriesFilter{
		PatientLabel: parent.Patient, StudyLabel: parent.Study, LabelPrefix: req.GetLabelPrefix(),
		Modality: req.GetModality(), DescriptionPrefix: tenant.FoldDescriptionPrefix(req.GetSeriesDescriptionPrefix()),
		Receiver: req.GetReceiver(), WithoutDefacing: req.GetWithoutDefacingRecord(),
	}
	m, err := c.maskFor(ctx, d, st, req.GetTenant())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if f.Order, err = orderOf(req.GetOrder()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	// A prefix of descriptions, or an order by them, keeps and sorts rows
	// by their true descriptions.
	shown := true
	if f.DescriptionPrefix != "" || f.Order == tenant.OrderSeriesDescription {
		shown = m.keeps(tagSeriesDescription)
	}
	f.Originals = listOriginals(d, m, shown)
	if f.WithoutDefacing && d.Masked() {
		// The list would tell which of the series archived as received hold
		// a record withDefacing keeps from the caller.
		f.Originals = tenant.OriginalsOmitted
	}
	if f.Range, err = rangeOf(req.GetStartTime(), req.GetEndTime()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := m.timeFilter(!f.Range.IsZero()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := f.Validate(); err != nil {
		return nil, c.failIn(d, st, withFilter(err))
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	got, err := p.ListSeries(ctx, f, page)
	if err != nil {
		return nil, c.failIn(d, st, relabeled(ctx, st, filterPath(f.PatientLabel, f.StudyLabel), listError(err, page.Cursor)))
	}
	if err := describeSeries(ctx, p, got.Items); err != nil {
		return nil, c.failIn(d, st, err)
	}
	out := &v1.ListSeriesResponse{Series: make([]*v1.Series, 0, len(got.Items)), NextPageToken: got.Next, TotalCount: got.Total}
	for i, it := range got.Items {
		sm := seriesMessageFor(d.Masked(), m, it)
		sm.Topics = listedTopics(got.Topics, i, sm.GetCountsWithheld() || (d.Masked() && it.AsReceived))
		out.Series = append(out.Series, sm)
	}
	if m != nil {
		out.MaskNotice = m.notice()
	}
	if err := withDefacing(ctx, p, d.Masked(), got.Items, out.Series); err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.done(d, st)
	return out, nil
}

// GetSeries answers one series.
func (s catalogService) GetSeries(ctx context.Context, req *v1.GetSeriesRequest) (*v1.GetSeriesResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.CatalogServiceGetSeriesProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	path, err := byID(ctx, p, "id", req.GetId(), labelsOf(req.GetPatientLabel(), req.GetStudyLabel(), req.GetSeriesLabel()), seriesLevel...)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	named := namedByID(req.GetId(), nil, path)
	if err := tenant.ValidateSeriesPath(path); err != nil {
		return nil, c.failWith(d, st, named, err)
	}
	got, err := p.CatalogSeries(ctx, path)
	if err != nil {
		return nil, c.failWith(d, st, named, relabeled(ctx, st, path, err))
	}
	mask, err := c.maskFor(ctx, d, st, req.GetTenant())
	if err != nil {
		return nil, c.failWith(d, st, named, err)
	}
	rows := []tenant.CatalogSeries{got}
	if err := describeSeries(ctx, p, rows); err != nil {
		return nil, c.failWith(d, st, named, err)
	}
	m := seriesMessageFor(d.Masked(), mask, rows[0])
	if err := withDefacing(ctx, p, d.Masked(), rows, []*v1.Series{m}); err != nil {
		return nil, c.failWith(d, st, named, err)
	}
	c.record(d, st, master.OutcomeDone, "", named)
	out := &v1.GetSeriesResponse{Series: m}
	if mask != nil {
		out.MaskNotice = mask.notice()
	}
	return out, nil
}
