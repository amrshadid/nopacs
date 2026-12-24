// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"slices"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestCatalogListsCarryTheRowsTopics guards the topics in the answers of
// ListPatients, ListStudies and ListSeries: each row has its own, in order
// of name; a masked key is answered none for a row archived as received,
// whose counts are withheld and which its search never lists, and the
// topics of the rows it may see; a Get answer carries none.
func TestCatalogListsCarryTheRowsTopics(t *testing.T) {
	t.Parallel()
	f, _, raw, clean := mixedSeries(t)
	writer, _ := f.key(f.onTenant("lab1", master.RoleWriter))
	maskedReader, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	for _, p := range []struct {
		path   *v1.TopicTarget
		topics []string
	}{
		{&v1.TopicTarget{PatientLabel: raw.Patient}, []string{"raw-b", "raw-a"}},
		{&v1.TopicTarget{PatientLabel: raw.Patient, StudyLabel: raw.Study}, []string{"raw-study"}},
		{&v1.TopicTarget{PatientLabel: raw.Patient, StudyLabel: raw.Study, SeriesLabel: raw.Series}, []string{"raw-series"}},
		{&v1.TopicTarget{PatientLabel: clean.Patient}, []string{"clean-b", "clean-a"}},
		{&v1.TopicTarget{PatientLabel: clean.Patient, StudyLabel: clean.Study}, []string{"clean-study"}},
		{&v1.TopicTarget{PatientLabel: clean.Patient, StudyLabel: clean.Study, SeriesLabel: clean.Series}, []string{"clean-series"}},
	} {
		mustCall[*v1.AddTopicsResponse](t, "AddTopics", addTopicsReq(p.path, p.topics...)(f.as(writer)))
	}

	patients := func(who caller) map[string]*v1.Patient {
		out := map[string]*v1.Patient{}
		for _, p := range mustCall[*v1.ListPatientsResponse](t, "ListPatients", call(f.as(who).catalog.ListPatients, &v1.ListPatientsRequest{Tenant: "lab1"})).GetPatients() {
			out[p.GetLabel()] = p
		}
		return out
	}
	studies := func(who caller, patient string) map[string]*v1.Study {
		out := map[string]*v1.Study{}
		for _, s := range mustCall[*v1.ListStudiesResponse](t, "ListStudies", call(f.as(who).catalog.ListStudies, &v1.ListStudiesRequest{Tenant: "lab1", PatientLabel: patient})).GetStudies() {
			out[s.GetLabel()] = s
		}
		return out
	}
	series := func(who caller, patient, study string) map[string]*v1.Series {
		out := map[string]*v1.Series{}
		for _, s := range mustCall[*v1.ListSeriesResponse](t, "ListSeries", call(f.as(who).catalog.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1", PatientLabel: patient, StudyLabel: study})).GetSeries() {
			out[s.GetLabel()] = s
		}
		return out
	}
	want := func(what string, got, want []string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s: topics %v, want %v", what, got, want)
		}
	}

	pr := patients(f.lab1Reader)
	want("a reader's patient archived as received", pr[raw.Patient].GetTopics(), []string{"raw-a", "raw-b"})
	want("a reader's de-identified patient", pr[clean.Patient].GetTopics(), []string{"clean-a", "clean-b"})
	want("a reader's study archived as received", studies(f.lab1Reader, raw.Patient)[raw.Study].GetTopics(), []string{"raw-study"})
	want("a reader's series archived as received", series(f.lab1Reader, raw.Patient, raw.Study)[raw.Series].GetTopics(), []string{"raw-series"})
	want("a reader's de-identified series", series(f.lab1Reader, clean.Patient, clean.Study)[clean.Series].GetTopics(), []string{"clean-series"})

	pm := patients(maskedReader)
	if got := pm[raw.Patient]; got != nil && (len(got.GetTopics()) != 0 || !got.GetCountsWithheld()) {
		t.Errorf("a masked key's patient archived as received: topics %v, counts withheld %v, want none and true", got.GetTopics(), got.GetCountsWithheld())
	}
	want("a masked key's de-identified patient", pm[clean.Patient].GetTopics(), []string{"clean-a", "clean-b"})
	want("a masked key's de-identified study", studies(maskedReader, clean.Patient)[clean.Study].GetTopics(), []string{"clean-study"})
	want("a masked key's de-identified series", series(maskedReader, clean.Patient, clean.Study)[clean.Series].GetTopics(), []string{"clean-series"})
	for what, s := range map[string]*v1.Study{"study": studies(maskedReader, raw.Patient)[raw.Study]} {
		if s != nil && len(s.GetTopics()) != 0 {
			t.Errorf("a masked key's %s archived as received carries topics %v", what, s.GetTopics())
		}
	}
	for _, s := range series(maskedReader, raw.Patient, raw.Study) {
		if len(s.GetTopics()) != 0 {
			t.Errorf("a masked key's series archived as received carries topics %v", s.GetTopics())
		}
	}

	// With the tenant's mask on, the rows archived as received are listed to
	// the masked key with their values masked, and GetTopics still answers
	// them not found: their topics are not listed either.
	f.setSetting(tenantScope("lab1"), settings.Mask, "on")
	if got := patients(maskedReader)[raw.Patient]; got != nil && len(got.GetTopics()) != 0 {
		t.Errorf("mask on: a masked key's patient archived as received carries topics %v", got.GetTopics())
	}
	if s := studies(maskedReader, raw.Patient)[raw.Study]; s != nil && len(s.GetTopics()) != 0 {
		t.Errorf("mask on: a masked key's study archived as received carries topics %v", s.GetTopics())
	}
	for _, s := range series(maskedReader, raw.Patient, raw.Study) {
		if len(s.GetTopics()) != 0 {
			t.Errorf("mask on: a masked key's series archived as received carries topics %v", s.GetTopics())
		}
	}
	want("mask on: a masked key's de-identified series", series(maskedReader, clean.Patient, clean.Study)[clean.Series].GetTopics(), []string{"clean-series"})
	want("mask on: a reader's series archived as received", series(f.lab1Reader, raw.Patient, raw.Study)[raw.Series].GetTopics(), []string{"raw-series"})

	got := mustCall[*v1.GetPatientResponse](t, "GetPatient", call(f.as(f.lab1Reader).catalog.GetPatient,
		&v1.GetPatientRequest{Tenant: "lab1", PatientLabel: clean.Patient})).GetPatient()
	if len(got.GetTopics()) != 0 {
		t.Errorf("GetPatient carries topics %v, want none: only the lists and the search fill them", got.GetTopics())
	}
}
