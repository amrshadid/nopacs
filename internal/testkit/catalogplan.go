// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// CatalogSample is what the catalog's plan checks draw their arguments
// from: rows of a tenant's catalog, read by the database driver's test.
type CatalogSample struct {
	// Patient is a patient's label and PatientID its id.
	Patient   string
	PatientID int64
	// Study is a study's labels and StudyID its id.
	Study   [2]string
	StudyID int64
	// Series is a series' labels and SeriesID its id; UID one of its instances.
	Series   label.Path
	SeriesID int64
	UID      string
	// Modality, Receiver and StudyDate are values rows hold.
	Modality, Receiver, StudyDate string
	// PatientKey, StudyKey and SeriesKey are the keys of rows near the
	// middle of their tables, where a page's cursor starts.
	PatientKey, StudyKey, SeriesKey sqlkit.CatalogKey
}

// CatalogIndexes names the indexes a database gives the catalog's unique
// constraints, which each database names its own way.
type CatalogIndexes struct {
	// PatientsFolded is patients (folded); StudiesFolded studies
	// (patient_id, folded); SeriesFolded series (study_id, folded);
	// InstancesKey the index that finds an instance by its SOP Instance
	// UID; InstancesBySeries the one that holds a series' instances in order
	// of UID.
	PatientsFolded, StudiesFolded, SeriesFolded, InstancesKey, InstancesBySeries string
}

// The values of a list's filter that the plan checks try beside a common
// one. A database driver's test catalog gives the rare ones to ten rows
// (ten series the modality, ten studies and their series the receiver) and
// the absent ones to none. A plan that walks another index and tests each
// row reads nearly all of it for a rare value and all of it for an absent
// one; the plan of either must still be a range of the index that begins
// with the filtered column.
const (
	RareModality   = "XA"
	RareReceiver   = "rare"
	AbsentModality = "NM"
	AbsentReceiver = "absent"
)

// CatalogPlanCase is one statement of the catalog's reads, the index it
// must read, whether it is a page after a cursor, which reads a range of
// that index rather than walking it from one end, and the column whose
// value the list keeps, if any, which the index must find rather than
// test row by row.
type CatalogPlanCase struct {
	// Name says what the statement reads.
	Name string
	// Read is the statement and its arguments.
	Read sqlkit.CatalogRead
	// Index is the index the plan must read.
	Index string
	// Also is another index the plan may read instead, one that answers
	// the statement as well, or "".
	Also string
	// Paged is a page after a cursor.
	Paged bool
	// Column is the column whose one value the list keeps, or "".
	Column string
}

// CatalogPlanCases returns every statement the catalog's reads send, built
// by c with arguments from v: each list in each combination of filter and
// order it serves, as its first page and as a page after a cursor, the
// gets by labels, and the reads of a series' instances. limit is the rows a
// page reads.
func CatalogPlanCases(c sqlkit.CatalogSQL, v CatalogSample, ix CatalogIndexes, limit int) []CatalogPlanCase {
	var out []CatalogPlanCase
	column := ""
	add := func(name, index string, paged bool, read sqlkit.CatalogRead) {
		out = append(out, CatalogPlanCase{Name: name, Read: read, Index: index, Paged: paged, Column: column})
	}
	patients := func(name, index string, f tenant.PatientFilter) {
		add(name, index, false, c.Patients(f, nil, limit))
		k := v.PatientKey
		add(name+", after a cursor", index, true, c.Patients(f, &k, limit))
	}
	start := tenant.TimeRange{Start: v.PatientKey.Created.Add(-1e12)}
	patients("patients newest first", "patients_by_created", tenant.PatientFilter{})
	patients("patients newest first in a time range", "patients_by_created", tenant.PatientFilter{Range: start})
	patients("patients by label", ix.PatientsFolded, tenant.PatientFilter{Order: tenant.OrderLabel})
	patients("patients by a label prefix", ix.PatientsFolded, tenant.PatientFilter{Order: tenant.OrderLabel, LabelPrefix: "pat-0"})

	studies := func(name, index string, f tenant.StudyFilter) {
		add(name, index, false, c.Studies(f, v.PatientID, nil, limit))
		k := v.StudyKey
		if k.Updated.IsZero() {
			k.Updated = k.Created
		}
		add(name+", after a cursor", index, true, c.Studies(f, v.PatientID, &k, limit))
	}
	studies("studies newest first", "studies_by_created", tenant.StudyFilter{})
	studies("studies changed since a time", "studies_by_updated",
		tenant.StudyFilter{ChangedSince: v.StudyKey.Created.Add(-1e12)})
	studies("studies by label", "studies_by_label", tenant.StudyFilter{Order: tenant.OrderLabel})
	studies("studies by study date", "studies_by_study_date", tenant.StudyFilter{Order: tenant.OrderStudyDate})
	studies("studies by study date in a range", "studies_by_study_date",
		tenant.StudyFilter{Order: tenant.OrderStudyDate, StudyDateStart: "20150101", StudyDateEnd: v.StudyDate})
	column = "patient_id"
	studies("a patient's studies newest first", "studies_by_patient_created", tenant.StudyFilter{PatientLabel: v.Patient})
	studies("a patient's studies by label", ix.StudiesFolded, tenant.StudyFilter{Order: tenant.OrderLabel, PatientLabel: v.Patient})
	studies("a patient's studies by a label prefix", ix.StudiesFolded,
		tenant.StudyFilter{Order: tenant.OrderLabel, PatientLabel: v.Patient, LabelPrefix: "stu"})
	studies("a patient's studies by study date", "studies_by_patient_study_date",
		tenant.StudyFilter{Order: tenant.OrderStudyDate, PatientLabel: v.Patient})
	studies("a patient's studies by study date in a range", "studies_by_patient_study_date",
		tenant.StudyFilter{Order: tenant.OrderStudyDate, PatientLabel: v.Patient, StudyDateStart: "20150101", StudyDateEnd: v.StudyDate})
	studies("a patient's studies in visit order", "studies_by_patient_visit",
		tenant.StudyFilter{Order: tenant.OrderVisit, PatientLabel: v.Patient})
	column = "receiver"
	for _, r := range []string{v.Receiver, RareReceiver, AbsentReceiver} {
		studies("the studies of receiver "+r, "studies_by_receiver", tenant.StudyFilter{Receiver: r})
		studies("the studies of receiver "+r+" in a time range", "studies_by_receiver",
			tenant.StudyFilter{Receiver: r, Range: start})
	}
	column = "modality"
	for _, m := range []string{v.Modality, RareModality, AbsentModality} {
		studies("the studies of modality "+m, "study_modalities_by_modality", tenant.StudyFilter{Modality: m})
	}
	column = ""

	seriesList := func(name, index string, f tenant.SeriesFilter) {
		add(name, index, false, c.Series(f, v.StudyID, nil, limit))
		k := v.SeriesKey
		add(name+", after a cursor", index, true, c.Series(f, v.StudyID, &k, limit))
	}
	seriesList("series newest first", "series_by_created", tenant.SeriesFilter{})
	seriesList("series by label", "series_by_label", tenant.SeriesFilter{Order: tenant.OrderLabel})
	seriesList("series by series description", "series_by_description", tenant.SeriesFilter{Order: tenant.OrderSeriesDescription})
	seriesList("series by a description prefix", "series_by_description",
		tenant.SeriesFilter{Order: tenant.OrderSeriesDescription, DescriptionPrefix: "T"})
	column = "patient_folded"
	seriesList("a patient's series by label", "series_by_label", tenant.SeriesFilter{Order: tenant.OrderLabel, PatientLabel: v.Patient})
	column = "study_id"
	seriesList("a study's series newest first", "series_by_study_created",
		tenant.SeriesFilter{PatientLabel: v.Study[0], StudyLabel: v.Study[1]})
	seriesList("a study's series by label", ix.SeriesFolded,
		tenant.SeriesFilter{Order: tenant.OrderLabel, PatientLabel: v.Study[0], StudyLabel: v.Study[1]})
	column = "modality"
	for _, m := range []string{v.Modality, RareModality, AbsentModality} {
		seriesList("the series of modality "+m, "series_by_modality", tenant.SeriesFilter{Modality: m})
		seriesList("the series of modality "+m+" in a time range", "series_by_modality", tenant.SeriesFilter{Modality: m, Range: start})
	}
	column = "receiver"
	for _, r := range []string{v.Receiver, RareReceiver, AbsentReceiver} {
		seriesList("the series of receiver "+r, "series_by_receiver", tenant.SeriesFilter{Receiver: r})
	}
	column = ""

	add("a patient by its label", ix.PatientsFolded, true, c.PatientByLabel(v.Patient))
	// Found by its folded label, or by the label itself: one row either way.
	out[len(out)-1].Also = "patients_by_exact_label"
	add("a study by its labels", "studies_by_label", true, c.StudyByLabels(v.Study[0], v.Study[1]))
	add("a series by its labels", "series_by_label", true, c.SeriesByLabels(v.Series))
	add("an instance of a series", ix.InstancesKey, true, c.HeldInstance(v.SeriesID, v.UID))
	// Found by its UID, or by its series and UID in the series' index: a
	// lookup of one row either way.
	out[len(out)-1].Also = ix.InstancesBySeries
	column = "series_id"
	add("a series' instances", ix.InstancesBySeries, false, c.HeldInstances(v.SeriesID, "", limit))
	add("a series' instances, after a cursor", ix.InstancesBySeries, true, c.HeldInstances(v.SeriesID, v.UID, limit))
	return out
}
