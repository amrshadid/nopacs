// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
)

// refusals runs a catalog method as callers that must be refused, and as
// callers who ask for a tenant that does not exist, and checks what the
// entries of the refusals say: a refused request is recorded refused in the
// installation's log and leaves nothing in the tenant's.
func (d *catalogData) refusals(t *testing.T, name string, do func(c clients, tenant string) outcome) {
	t.Helper()
	f := d.f
	for _, c := range []struct {
		name   string
		as     caller
		tenant string
		code   connect.Code
	}{
		{"no key", nobody, "lab1", connect.CodeUnauthenticated},
		{"no grant", f.noGrant, "lab1", connect.CodePermissionDenied},
		{"a grant on another tenant", f.lab2Admin, "lab1", connect.CodePermissionDenied},
		{"a tenant that does not exist, for a reader", f.lab1Reader, "nolab", connect.CodePermissionDenied},
		{"a tenant name that is not one", f.lab1Reader, "Lab 1", connect.CodePermissionDenied},
		{"a tenant that does not exist, for an installation admin", f.instAdmin, "nolab", connect.CodeNotFound},
	} {
		o := do(f.as(c.as), c.tenant)
		if o.code() != c.code {
			t.Errorf("%s, %s: %v, want %v", name, c.name, o.err, c.code)
			continue
		}
		if c.code == connect.CodePermissionDenied && c.as.key != "" && !strings.Contains(o.message(), access.MessageDenied) {
			t.Errorf("%s, %s: message %q", name, c.name, o.message())
		}
		if c.name == "no grant" || c.name == "a grant on another tenant" {
			f.refusedNotInTenant(t, name+", "+c.name, "lab1", o)
		}
	}
}

// testListPatients guards what ListPatients refuses and records: no key,
// no grant, a combination of filters and order no index serves, a value
// that is not valid, a page token another list made; and that an answer is
// audited in the tenant's log with its filters and its order, a label
// prefix that is not the start of a label recorded as "invalid".
func testListPatients(t *testing.T) {
	d := newCatalogData(t)
	req := func(mod func(*v1.ListPatientsRequest)) func(clients) outcome {
		return func(c clients) outcome {
			r := &v1.ListPatientsRequest{Tenant: "lab1"}
			mod(r)
			return call(c.catalog.ListPatients, r)
		}
	}
	d.refusals(t, "ListPatients", func(c clients, tenant string) outcome {
		return call(c.catalog.ListPatients, &v1.ListPatientsRequest{Tenant: tenant})
	})
	const label, newest = v1.CatalogOrder_CATALOG_ORDER_LABEL, v1.CatalogOrder_CATALOG_ORDER_NEWEST
	first := mustCall[*v1.ListPatientsResponse](t, "first", req(func(r *v1.ListPatientsRequest) { r.PageSize = 1 })(d.f.as(d.f.lab1Reader)))
	bad := func(name string, mod func(*v1.ListPatientsRequest), msg string) tcase {
		return tcase{name: name, as: d.f.lab1Reader, call: req(mod), code: connect.CodeInvalidArgument, msg: msg, audit: inTenant("lab1", master.OutcomeFailed)}
	}
	start := timestamppb.New(d.patients[0].GetArchiveTime().AsTime())
	d.f.run(t, []tcase{
		{name: "audited with its order and prefix", as: d.f.lab1Reader,
			call:  req(func(r *v1.ListPatientsRequest) { r.Order = label; r.LabelPrefix = "pat-" }),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, tenant: "lab1", object: "-", details: map[string]string{"order": "CATALOG_ORDER_LABEL", "label_prefix": "pat-"}}},
		{name: "a prefix that is not a start of a label is recorded invalid", as: d.f.lab1Reader,
			call: req(func(r *v1.ListPatientsRequest) { r.Order = label; r.LabelPrefix = "Smith John" }), code: connect.CodeInvalidArgument, msg: "label prefix",
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, details: map[string]string{"label_prefix": "invalid"}}},
		{name: "audited with its time range", as: d.f.lab1Reader, call: req(func(r *v1.ListPatientsRequest) { r.StartTime = start }),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"start_time": "*"}}},
		bad("newest with a label prefix", func(r *v1.ListPatientsRequest) { r.Order = newest; r.LabelPrefix = "pat" }, "patients are listed"),
		bad("label with a time range", func(r *v1.ListPatientsRequest) { r.Order = label; r.StartTime = start }, "patients are listed"),
		bad("study date order", func(r *v1.ListPatientsRequest) { r.Order = v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE }, "patients are listed"),
		bad("series description order", func(r *v1.ListPatientsRequest) { r.Order = v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION }, "patients are listed"),
		bad("an order the contract does not define", func(r *v1.ListPatientsRequest) { r.Order = 99 }, "order"),
		bad("an end that is not after the start", func(r *v1.ListPatientsRequest) { r.StartTime = start; r.EndTime = start }, "end_time"),
		bad("a start outside the years the log holds", func(r *v1.ListPatientsRequest) { r.StartTime = &timestamppb.Timestamp{Seconds: -1 << 40} }, "start_time"),
		bad("a prefix with a character no label has", func(r *v1.ListPatientsRequest) { r.Order = label; r.LabelPrefix = "a^b" }, "label prefix"),
		bad("a prefix of 129 bytes", func(r *v1.ListPatientsRequest) { r.Order = label; r.LabelPrefix = strings.Repeat("a", 129) }, "label prefix"),
		bad("a negative page size", func(r *v1.ListPatientsRequest) { r.PageSize = -1 }, "page_size"),
		bad("a page size of 1001", func(r *v1.ListPatientsRequest) { r.PageSize = 1001 }, "page_size"),
		bad("a token that is not one", func(r *v1.ListPatientsRequest) { r.PageToken = "x" }, "page_token"),
		bad("a token over 1 KiB", func(r *v1.ListPatientsRequest) { r.PageToken = strings.Repeat("x", 1025) }, "page_token"),
		bad("a token with another order", func(r *v1.ListPatientsRequest) { r.Order = label; r.PageToken = first.GetNextPageToken() }, "page_token"),
		bad("a token with another filter", func(r *v1.ListPatientsRequest) { r.StartTime = start; r.PageToken = first.GetNextPageToken() }, "page_token"),
		{name: "a page of 1000", as: d.f.lab1Reader, call: req(func(r *v1.ListPatientsRequest) { r.PageSize = 1000 })},
	})
}

// testGetPatient guards GetPatient: a patient read by its label, one that
// is not there, a label in another case (not found, never another's), a
// value that is not a label, and the entry's object.
func testGetPatient(t *testing.T) {
	d := newCatalogData(t)
	s := d.patients[0]
	get := func(label string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.catalog.GetPatient, &v1.GetPatientRequest{Tenant: "lab1", PatientLabel: label})
		}
	}
	d.refusals(t, "GetPatient", func(c clients, tenant string) outcome {
		return call(c.catalog.GetPatient, &v1.GetPatientRequest{Tenant: tenant, PatientLabel: s.GetLabel()})
	})
	d.f.run(t, []tcase{
		{name: "by label", as: d.f.lab1Reader, call: get(s.GetLabel()),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, tenant: "lab1", object: s.GetLabel()},
			check: func(t *testing.T, o outcome) {
				got := o.res.(*v1.GetPatientResponse).GetPatient()
				if got.GetLabel() != s.GetLabel() || got.GetStudyCount() != s.GetStudyCount() || got.GetInstanceCount() != s.GetInstanceCount() ||
					got.GetSizeBytes() != s.GetSizeBytes() || !got.GetArchiveTime().AsTime().Equal(s.GetArchiveTime().AsTime()) {
					t.Errorf("got %v, listed %v", got, s)
				}
			}},
		{name: "not there", as: d.f.lab1Reader, call: get("nothere"), code: connect.CodeNotFound, msg: "no patient", audit: inTenant("lab1", master.OutcomeFailed)},
		{name: "in another case", as: d.f.lab1Reader, call: get(strings.ToUpper(s.GetLabel())), code: connect.CodeNotFound, msg: "no patient"},
		{name: "not a label", as: d.f.lab1Reader, call: get("Smith^John"), code: connect.CodeInvalidArgument, msg: "patient_label",
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, object: "invalid"}},
		{name: "no label", as: d.f.lab1Reader, call: get(""), code: connect.CodeInvalidArgument, msg: "patient_label"},
		{name: "a label of 129 bytes", as: d.f.lab1Reader, call: get(strings.Repeat("a", 129)), code: connect.CodeInvalidArgument, msg: "patient_label"},
	})
}

// testListStudies guards what ListStudies refuses and records: a patient
// that is not there, filters no index serves, values that are not valid,
// and the entry's object and details.
func testListStudies(t *testing.T) {
	d := newCatalogData(t)
	s := d.studies[0]
	req := func(mod func(*v1.ListStudiesRequest)) func(clients) outcome {
		return func(c clients) outcome {
			r := &v1.ListStudiesRequest{Tenant: "lab1"}
			mod(r)
			return call(c.catalog.ListStudies, r)
		}
	}
	d.refusals(t, "ListStudies", func(c clients, tenant string) outcome {
		return call(c.catalog.ListStudies, &v1.ListStudiesRequest{Tenant: tenant})
	})
	const label, newest, date = v1.CatalogOrder_CATALOG_ORDER_LABEL, v1.CatalogOrder_CATALOG_ORDER_NEWEST, v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE
	first := mustCall[*v1.ListStudiesResponse](t, "first", req(func(r *v1.ListStudiesRequest) { r.PageSize = 1 })(d.f.as(d.f.lab1Reader)))
	bad := func(name string, mod func(*v1.ListStudiesRequest), msg string) tcase {
		return tcase{name: name, as: d.f.lab1Reader, call: req(mod), code: connect.CodeInvalidArgument, msg: msg, audit: inTenant("lab1", master.OutcomeFailed)}
	}
	when := timestamppb.New(s.GetArchiveTime().AsTime())
	d.f.run(t, []tcase{
		{name: "audited with its patient and filters", as: d.f.lab1Reader,
			call: req(func(r *v1.ListStudiesRequest) {
				r.PatientLabel = s.GetPatientLabel()
				r.Order = date
				r.StudyDateStart = "19000101"
			}),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: s.GetPatientLabel(), details: map[string]string{"order": "CATALOG_ORDER_STUDY_DATE", "study_date_start": "19000101"}}},
		{name: "audited with a modality and no patient", as: d.f.lab1Reader, call: req(func(r *v1.ListStudiesRequest) { r.Modality = "MR" }),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "-", details: map[string]string{"modality": "MR"}}},
		{name: "audited with its changed-since time", as: d.f.lab1Reader, call: req(func(r *v1.ListStudiesRequest) { r.ChangedSince = timestamppb.New(time.Unix(1700000000, 0)) }),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "-", details: map[string]string{"changed_since": "2023-11-14T22:13:20Z"}}},
		{name: "a patient that is not there", as: d.f.lab1Reader, call: req(func(r *v1.ListStudiesRequest) { r.PatientLabel = "nothere" }),
			code: connect.CodeNotFound, msg: "no patient", audit: inTenant("lab1", master.OutcomeFailed)},
		{name: "a patient in another case", as: d.f.lab1Reader, call: req(func(r *v1.ListStudiesRequest) { r.PatientLabel = strings.ToUpper(s.GetPatientLabel()) }), code: connect.CodeNotFound},
		{name: "a receiver no receiver holds is not invalid", as: d.f.lab1Reader, call: req(func(r *v1.ListStudiesRequest) { r.Receiver = "removed" })},
		bad("a patient that is not a label", func(r *v1.ListStudiesRequest) { r.PatientLabel = "Smith^John" }, "label"),
		bad("a patient and a modality", func(r *v1.ListStudiesRequest) { r.PatientLabel = s.GetPatientLabel(); r.Modality = "MR" }, "studies are listed"),
		bad("a modality and a receiver", func(r *v1.ListStudiesRequest) { r.Modality = "MR"; r.Receiver = "scanner1" }, "studies are listed"),
		bad("a patient and a receiver", func(r *v1.ListStudiesRequest) { r.PatientLabel = s.GetPatientLabel(); r.Receiver = "scanner1" }, "studies are listed"),
		bad("label with a modality", func(r *v1.ListStudiesRequest) { r.Order = label; r.Modality = "MR" }, "studies are listed"),
		bad("label with a prefix and no patient", func(r *v1.ListStudiesRequest) { r.Order = label; r.LabelPrefix = "stu" }, "studies are listed"),
		bad("newest with a prefix", func(r *v1.ListStudiesRequest) {
			r.Order = newest
			r.LabelPrefix = "stu"
			r.PatientLabel = s.GetPatientLabel()
		}, "studies are listed"),
		bad("newest with a study date", func(r *v1.ListStudiesRequest) { r.StudyDateStart = "20000101" }, "studies are listed"),
		bad("label with a study date", func(r *v1.ListStudiesRequest) { r.Order = label; r.StudyDateEnd = "20000101" }, "studies are listed"),
		bad("study date with a time range", func(r *v1.ListStudiesRequest) { r.Order = date; r.StartTime = when }, "studies are listed"),
		bad("study date with a modality", func(r *v1.ListStudiesRequest) { r.Order = date; r.Modality = "MR" }, "studies are listed"),
		bad("label with a time range", func(r *v1.ListStudiesRequest) { r.Order = label; r.EndTime = when }, "studies are listed"),
		bad("changed since with a modality", func(r *v1.ListStudiesRequest) { r.ChangedSince = when; r.Modality = "MR" }, "changed_since"),
		bad("changed since with a time range", func(r *v1.ListStudiesRequest) { r.ChangedSince = when; r.StartTime = when }, "changed_since"),
		bad("changed since with label order", func(r *v1.ListStudiesRequest) { r.ChangedSince = when; r.Order = label }, "studies are listed"),
		bad("a changed-since time before 1970", func(r *v1.ListStudiesRequest) { r.ChangedSince = timestamppb.New(time.Unix(-1, 0)) }, "changed_since"),
		bad("a modality in lower case", func(r *v1.ListStudiesRequest) { r.Modality = "mr" }, "modality"),
		bad("a modality of 17 characters", func(r *v1.ListStudiesRequest) { r.Modality = strings.Repeat("M", 17) }, "modality"),
		bad("a receiver that is not a name", func(r *v1.ListStudiesRequest) { r.Receiver = "Smith John" }, "receiver"),
		bad("a date that is not one", func(r *v1.ListStudiesRequest) { r.Order = date; r.StudyDateStart = "2003-04-17" }, "study date"),
		bad("a date that does not exist", func(r *v1.ListStudiesRequest) { r.Order = date; r.StudyDateEnd = "20030230" }, "study date"),
		bad("a date range that ends before it starts", func(r *v1.ListStudiesRequest) {
			r.Order = date
			r.StudyDateStart, r.StudyDateEnd = "20030418", "20030417"
		}, "range"),
		bad("an end that is not after the start", func(r *v1.ListStudiesRequest) { r.StartTime = when; r.EndTime = when }, "end_time"),
		bad("an order the contract does not define", func(r *v1.ListStudiesRequest) { r.Order = 99 }, "order"),
		bad("series description order", func(r *v1.ListStudiesRequest) { r.Order = v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION }, "studies are listed"),
		bad("a page size of 1001", func(r *v1.ListStudiesRequest) { r.PageSize = 1001 }, "page_size"),
		bad("a token that is not one", func(r *v1.ListStudiesRequest) { r.PageToken = "x" }, "page_token"),
		bad("a token with another order", func(r *v1.ListStudiesRequest) { r.Order = label; r.PageToken = first.GetNextPageToken() }, "page_token"),
		bad("a token with another filter", func(r *v1.ListStudiesRequest) { r.Modality = "MR"; r.PageToken = first.GetNextPageToken() }, "page_token"),
	})
}

// testGetStudy guards GetStudy: a study read by its two labels, a
// missing patient or study, labels in another case, values that are not
// labels, and the entry's object, "<patient>/<study>".
func testGetStudy(t *testing.T) {
	d := newCatalogData(t)
	s := d.studies[0]
	get := func(patient, study string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.catalog.GetStudy, &v1.GetStudyRequest{Tenant: "lab1", PatientLabel: patient, StudyLabel: study})
		}
	}
	d.refusals(t, "GetStudy", func(c clients, tenant string) outcome {
		return call(c.catalog.GetStudy, &v1.GetStudyRequest{Tenant: tenant, PatientLabel: s.GetPatientLabel(), StudyLabel: s.GetLabel()})
	})
	other := d.studies[1].GetPatientLabel()
	d.f.run(t, []tcase{
		{name: "by labels", as: d.f.lab1Reader, call: get(s.GetPatientLabel(), s.GetLabel()),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, tenant: "lab1", object: studyKey(s)},
			check: func(t *testing.T, o outcome) {
				got := o.res.(*v1.GetStudyResponse).GetStudy()
				if got.GetStudyInstanceUid() == "" || got.GetStorage() != "main" || got.GetReceiver() != "scanner1" || got.GetSeriesCount() < 1 || len(got.GetModalities()) == 0 {
					t.Errorf("got %v", got)
				}
			}},
		{name: "a patient that is not there", as: d.f.lab1Reader, call: get("nothere", s.GetLabel()), code: connect.CodeNotFound, msg: "no study", audit: inTenant("lab1", master.OutcomeFailed)},
		{name: "a study that is not there", as: d.f.lab1Reader, call: get(s.GetPatientLabel(), "nothere"), code: connect.CodeNotFound, msg: "no study"},
		{name: "a study of another patient", as: d.f.lab1Reader, call: get(other, s.GetLabel()), code: connect.CodeNotFound, msg: "no study"},
		{name: "in another case", as: d.f.lab1Reader, call: get(s.GetPatientLabel(), strings.ToUpper(s.GetLabel())), code: connect.CodeNotFound},
		{name: "a patient that is not a label", as: d.f.lab1Reader, call: get("Smith^John", s.GetLabel()), code: connect.CodeInvalidArgument, msg: "patient_label",
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, object: "invalid/" + s.GetLabel()}},
		{name: "a study that is not a label", as: d.f.lab1Reader, call: get(s.GetPatientLabel(), "../x"), code: connect.CodeInvalidArgument, msg: "study_label"},
		{name: "no patient", as: d.f.lab1Reader, call: get("", s.GetLabel()), code: connect.CodeInvalidArgument, msg: "patient_label"},
		{name: "no study", as: d.f.lab1Reader, call: get(s.GetPatientLabel(), ""), code: connect.CodeInvalidArgument, msg: "study_label"},
	})
}

// testListSeries guards what ListSeries refuses and records: a patient or a
// study that is not there, a study with no patient, filters no index
// serves, values that are not valid, and the entry's object and details,
// a series description prefix recorded only as present.
func testListSeries(t *testing.T) {
	d := newCatalogData(t)
	sc := d.seriesList[0]
	req := func(mod func(*v1.ListSeriesRequest)) func(clients) outcome {
		return func(c clients) outcome {
			r := &v1.ListSeriesRequest{Tenant: "lab1"}
			mod(r)
			return call(c.catalog.ListSeries, r)
		}
	}
	d.refusals(t, "ListSeries", func(c clients, tenant string) outcome {
		return call(c.catalog.ListSeries, &v1.ListSeriesRequest{Tenant: tenant})
	})
	const label, newest, seriesUID = v1.CatalogOrder_CATALOG_ORDER_LABEL, v1.CatalogOrder_CATALOG_ORDER_NEWEST, v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION
	first := mustCall[*v1.ListSeriesResponse](t, "first", req(func(r *v1.ListSeriesRequest) { r.PageSize = 1 })(d.f.as(d.f.lab1Reader)))
	bad := func(name string, mod func(*v1.ListSeriesRequest), msg string) tcase {
		return tcase{name: name, as: d.f.lab1Reader, call: req(mod), code: connect.CodeInvalidArgument, msg: msg, audit: inTenant("lab1", master.OutcomeFailed)}
	}
	study := func(r *v1.ListSeriesRequest) {
		r.PatientLabel, r.StudyLabel = sc.GetPatientLabel(), sc.GetStudyLabel()
	}
	when := timestamppb.New(sc.GetArchiveTime().AsTime())
	d.f.run(t, []tcase{
		{name: "audited with its study and filters", as: d.f.lab1Reader, call: req(func(r *v1.ListSeriesRequest) { study(r); r.Order = label; r.LabelPrefix = "ser" }),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: sc.GetPatientLabel() + "/" + sc.GetStudyLabel(),
				details: map[string]string{"order": "CATALOG_ORDER_LABEL", "label_prefix": "ser"}}},
		{name: "the series without a defacing record", as: d.f.lab1Reader, call: req(func(r *v1.ListSeriesRequest) { r.WithoutDefacingRecord = true }),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "-", details: map[string]string{"without_defacing_record": "true"}}},
		bad("without a defacing record, by label", func(r *v1.ListSeriesRequest) { r.Order = label; r.WithoutDefacingRecord = true }, "newest first"),
		{name: "a series description prefix is recorded only as present", as: d.f.lab1Reader,
			call:  req(func(r *v1.ListSeriesRequest) { r.Order = seriesUID; r.SeriesDescriptionPrefix = "Smith^John" }),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "-", details: map[string]string{"series_description_prefix": "present"}},
			check: func(t *testing.T, o outcome) {
				for _, en := range d.f.tenantLog("lab1") {
					for k, v := range en.Details {
						if strings.Contains(v, "Smith") {
							t.Errorf("the detail %s holds the prefix: %q", k, v)
						}
					}
				}
			}},
		{name: "a patient that is not there", as: d.f.lab1Reader, call: req(func(r *v1.ListSeriesRequest) { r.Order = label; r.PatientLabel = "nothere" }),
			code: connect.CodeNotFound, msg: "no patient", audit: inTenant("lab1", master.OutcomeFailed)},
		{name: "a study that is not there", as: d.f.lab1Reader, call: req(func(r *v1.ListSeriesRequest) { study(r); r.StudyLabel = "nothere" }), code: connect.CodeNotFound, msg: "no study"},
		{name: "a patient in another case", as: d.f.lab1Reader, call: req(func(r *v1.ListSeriesRequest) { r.Order = label; r.PatientLabel = strings.ToUpper(sc.GetPatientLabel()) }), code: connect.CodeNotFound},
		bad("a study with no patient", func(r *v1.ListSeriesRequest) { r.StudyLabel = sc.GetStudyLabel() }, "patient"),
		bad("a patient that is not a label", func(r *v1.ListSeriesRequest) { r.Order = label; r.PatientLabel = "Smith^John" }, "label"),
		bad("newest of a patient alone", func(r *v1.ListSeriesRequest) { r.Order = newest; r.PatientLabel = sc.GetPatientLabel() }, "series are listed"),
		bad("a study and a modality", func(r *v1.ListSeriesRequest) { study(r); r.Modality = "MR" }, "series are listed"),
		bad("a modality and a receiver", func(r *v1.ListSeriesRequest) { r.Modality = "MR"; r.Receiver = "scanner1" }, "series are listed"),
		bad("newest with a label prefix", func(r *v1.ListSeriesRequest) { study(r); r.LabelPrefix = "ser" }, "series are listed"),
		bad("newest with a description prefix", func(r *v1.ListSeriesRequest) { r.SeriesDescriptionPrefix = "s" }, "series are listed"),
		bad("label with a prefix and no study", func(r *v1.ListSeriesRequest) {
			r.Order = label
			r.LabelPrefix = "ser"
			r.PatientLabel = sc.GetPatientLabel()
		}, "series are listed"),
		bad("label with a modality", func(r *v1.ListSeriesRequest) { r.Order = label; r.Modality = "MR" }, "series are listed"),
		bad("label with a time range", func(r *v1.ListSeriesRequest) { r.Order = label; r.StartTime = when }, "series are listed"),
		bad("series description with a patient", func(r *v1.ListSeriesRequest) { r.Order = seriesUID; r.PatientLabel = sc.GetPatientLabel() }, "series are listed"),
		bad("series description with a modality", func(r *v1.ListSeriesRequest) { r.Order = seriesUID; r.Modality = "CT" }, "series are listed"),
		bad("series description with a label prefix", func(r *v1.ListSeriesRequest) { r.Order = seriesUID; r.LabelPrefix = "ser" }, "series are listed"),
		bad("series description with a time range", func(r *v1.ListSeriesRequest) { r.Order = seriesUID; r.EndTime = when }, "series are listed"),
		bad("a series description prefix of 65 characters", func(r *v1.ListSeriesRequest) {
			r.Order = seriesUID
			r.SeriesDescriptionPrefix = strings.Repeat("a", 65)
		}, "series description prefix"),
		bad("a modality in lower case", func(r *v1.ListSeriesRequest) { r.Modality = "ct" }, "modality"),
		bad("a modality with a space at its end", func(r *v1.ListSeriesRequest) { r.Modality = "CT " }, "modality"),
		bad("a receiver that is not a name", func(r *v1.ListSeriesRequest) { r.Receiver = "../x" }, "receiver"),
		bad("an end that is not after the start", func(r *v1.ListSeriesRequest) { r.StartTime = when; r.EndTime = when }, "end_time"),
		bad("an order the contract does not define", func(r *v1.ListSeriesRequest) { r.Order = 99 }, "order"),
		bad("study date order", func(r *v1.ListSeriesRequest) { r.Order = v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE }, "series are listed"),
		bad("a page size of 1001", func(r *v1.ListSeriesRequest) { r.PageSize = 1001 }, "page_size"),
		bad("a token that is not one", func(r *v1.ListSeriesRequest) { r.PageToken = "x" }, "page_token"),
		bad("a token with another order", func(r *v1.ListSeriesRequest) { r.Order = label; r.PageToken = first.GetNextPageToken() }, "page_token"),
		bad("a token with another filter", func(r *v1.ListSeriesRequest) { r.Modality = "MR"; r.PageToken = first.GetNextPageToken() }, "page_token"),
		{name: "a series description prefix of 64 characters", as: d.f.lab1Reader, call: req(func(r *v1.ListSeriesRequest) {
			r.Order = seriesUID
			r.SeriesDescriptionPrefix = strings.Repeat("a", 64)
		})},
	})
}

// testGetSeries guards GetSeries: a series read by its three labels with the
// values of its files, a missing level, labels in another case, values that
// are not labels, and the entry's object, "<patient>/<study>/<series>".
func testGetSeries(t *testing.T) {
	d := newCatalogData(t)
	sc := d.seriesList[0]
	get := func(patient, study, series string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.catalog.GetSeries, &v1.GetSeriesRequest{Tenant: "lab1", PatientLabel: patient, StudyLabel: study, SeriesLabel: series})
		}
	}
	d.refusals(t, "GetSeries", func(c clients, tenant string) outcome {
		return call(c.catalog.GetSeries, &v1.GetSeriesRequest{Tenant: tenant, PatientLabel: sc.GetPatientLabel(), StudyLabel: sc.GetStudyLabel(), SeriesLabel: sc.GetLabel()})
	})
	d.f.run(t, []tcase{
		{name: "by labels", as: d.f.lab1Reader, call: get(sc.GetPatientLabel(), sc.GetStudyLabel(), sc.GetLabel()),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, tenant: "lab1", object: seriesKey(sc)},
			check: func(t *testing.T, o outcome) {
				got := o.res.(*v1.GetSeriesResponse).GetSeries()
				if got.GetSeriesInstanceUid() == "" || got.GetStorage() != "main" || got.GetReceiver() != "scanner1" || len(got.GetManifestSha256()) != 64 || got.GetInstanceCount() < 1 {
					t.Errorf("got %v", got)
				}
			}},
		{name: "every series by its labels", as: d.f.lab1Reader, call: func(c clients) outcome {
			for _, s := range d.seriesList {
				o := get(s.GetPatientLabel(), s.GetStudyLabel(), s.GetLabel())(c)
				if o.err != nil || seriesKey(o.res.(*v1.GetSeriesResponse).GetSeries()) != seriesKey(s) {
					t.Errorf("%s: %v", seriesKey(s), o.err)
				}
			}
			return get(sc.GetPatientLabel(), sc.GetStudyLabel(), sc.GetLabel())(c)
		}},
		{name: "a patient that is not there", as: d.f.lab1Reader, call: get("nothere", sc.GetStudyLabel(), sc.GetLabel()), code: connect.CodeNotFound, msg: "no series", audit: inTenant("lab1", master.OutcomeFailed)},
		{name: "a study that is not there", as: d.f.lab1Reader, call: get(sc.GetPatientLabel(), "nothere", sc.GetLabel()), code: connect.CodeNotFound, msg: "no series"},
		{name: "a series that is not there", as: d.f.lab1Reader, call: get(sc.GetPatientLabel(), sc.GetStudyLabel(), "nothere"), code: connect.CodeNotFound, msg: "no series"},
		{name: "in another case", as: d.f.lab1Reader, call: get(sc.GetPatientLabel(), sc.GetStudyLabel(), strings.ToUpper(sc.GetLabel())), code: connect.CodeNotFound},
		{name: "values that are not labels", as: d.f.lab1Reader, call: get("Smith^John", "../x", strings.Repeat("a", 129)), code: connect.CodeInvalidArgument, msg: "label",
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, object: "invalid/invalid/invalid"}},
		{name: "no series label", as: d.f.lab1Reader, call: get(sc.GetPatientLabel(), sc.GetStudyLabel(), ""), code: connect.CodeInvalidArgument, msg: "label"},
		{name: "no patient label", as: d.f.lab1Reader, call: get("", sc.GetStudyLabel(), sc.GetLabel()), code: connect.CodeInvalidArgument, msg: "label"},
	})
}
