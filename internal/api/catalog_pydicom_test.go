// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// pythonCatalogEnv names the Python, with pydicom, that runs the catalog
// comparison; it is listed in docs/develop/testing.md. The corpus variable of the
// metadata comparison adds files to the archive.
const pythonCatalogEnv = "NOPACS_CHECK_CATALOG_PYTHON"

// TestCatalogEqualsPydicom guards that what the catalog answers for an
// archive made by reception (its patients, studies and series, with study
// dates, modalities, series descriptions and numbers, instance counts and
// bytes, and the lists in the study date and series description orders and
// by modality) equals what pydicom reads of the files that were received.
// It runs scripts/check/catalog-pydicom.py and fails on any difference.
func TestCatalogEqualsPydicom(t *testing.T) {
	t.Parallel()
	python, asked := os.LookupEnv(pythonCatalogEnv)
	if !asked {
		t.Skip(pythonCatalogEnv + " is not set; it runs the comparison with pydicom")
	}
	if python == "" {
		t.Fatal(pythonCatalogEnv + " is empty; name an interpreter that has pydicom")
	}
	files, _ := metaFiles(t)
	if dirName := os.Getenv(corpusEnv); dirName != "" {
		for _, c := range moreCorpus {
			b, err := os.ReadFile(filepath.Join(dirName, c.name)) // #nosec G304 G703 -- the operator's corpus.
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, reUID(t, b, c.last))
		}
	}
	d := newCatalogDataOf(t, files)
	work := t.TempDir()
	var paths []string
	for id, b := range d.a.sent {
		name := filepath.Join(work, id+".dcm")
		if err := os.WriteFile(name, b, 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, name)
	}
	out := map[string]any{"files": paths}
	var patients, studies, seriesList []map[string]any
	for _, s := range d.patients {
		patients = append(patients, map[string]any{"label": s.GetLabel(), "study_count": s.GetStudyCount(), "instance_count": s.GetInstanceCount(), "size_bytes": s.GetSizeBytes()})
	}
	for _, s := range d.studies {
		studies = append(studies, map[string]any{"patient_label": s.GetPatientLabel(), "label": s.GetLabel(), "study_instance_uid": s.GetStudyInstanceUid(),
			"study_date": s.GetStudyDate(), "modalities": s.GetModalities(), "series_count": s.GetSeriesCount(), "instance_count": s.GetInstanceCount(), "size_bytes": s.GetSizeBytes()})
	}
	for _, s := range d.seriesList {
		m := map[string]any{"patient_label": s.GetPatientLabel(), "study_label": s.GetStudyLabel(), "label": s.GetLabel(), "series_instance_uid": s.GetSeriesInstanceUid(),
			"modality": s.GetModality(), "series_description": s.GetSeriesDescription(), "instance_count": s.GetInstanceCount(), "size_bytes": s.GetSizeBytes()}
		if s.SeriesNumber != nil {
			m["series_number"] = s.GetSeriesNumber()
		}
		seriesList = append(seriesList, m)
	}
	out["patients"], out["studies"], out["series"] = patients, studies, seriesList
	// The orders and filters, read through the service by pages of one row.
	studyOrder, _ := pageAll(t, "study date order", &v1.ListStudiesRequest{Tenant: "lab1", Order: v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE}, d.cat.ListStudies,
		func(r *v1.ListStudiesRequest, n int32, tok string) { r.PageSize, r.PageToken = n, tok },
		func(s *v1.ListStudiesResponse) ([]*v1.Study, string, *int64) {
			return s.GetStudies(), s.GetNextPageToken(), s.TotalCount
		})
	seriesOrder, _ := pageAll(t, "series description order", &v1.ListSeriesRequest{Tenant: "lab1", Order: v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION}, d.cat.ListSeries,
		func(r *v1.ListSeriesRequest, n int32, tok string) { r.PageSize, r.PageToken = n, tok },
		func(s *v1.ListSeriesResponse) ([]*v1.Series, string, *int64) {
			return s.GetSeries(), s.GetNextPageToken(), s.TotalCount
		})
	var byDate, bySeries []string
	for _, s := range studyOrder {
		byDate = append(byDate, s.GetStudyInstanceUid())
	}
	for _, s := range seriesOrder {
		bySeries = append(bySeries, s.GetSeriesInstanceUid())
	}
	out["studies_by_study_date"], out["series_by_series_description"] = byDate, bySeries
	studiesBy, seriesBy := map[string][]string{}, map[string][]string{}
	for _, m := range []string{"MR", "CT", "SEG", "US"} {
		ss, _ := pageAll(t, "studies of "+m, &v1.ListStudiesRequest{Tenant: "lab1", Modality: m}, d.cat.ListStudies,
			func(r *v1.ListStudiesRequest, n int32, tok string) { r.PageSize, r.PageToken = n, tok },
			func(s *v1.ListStudiesResponse) ([]*v1.Study, string, *int64) {
				return s.GetStudies(), s.GetNextPageToken(), s.TotalCount
			})
		studiesBy[m] = []string{}
		for _, s := range ss {
			studiesBy[m] = append(studiesBy[m], s.GetStudyInstanceUid())
		}
		sc, _ := pageAll(t, "series of "+m, &v1.ListSeriesRequest{Tenant: "lab1", Modality: m}, d.cat.ListSeries,
			func(r *v1.ListSeriesRequest, n int32, tok string) { r.PageSize, r.PageToken = n, tok },
			func(s *v1.ListSeriesResponse) ([]*v1.Series, string, *int64) {
				return s.GetSeries(), s.GetNextPageToken(), s.TotalCount
			})
		seriesBy[m] = []string{}
		for _, s := range sc {
			seriesBy[m] = append(seriesBy[m], s.GetSeriesInstanceUid())
		}
	}
	out["studies_by_modality"], out["series_by_modality"] = studiesBy, seriesBy
	manifest := filepath.Join(work, "answers.json")
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, b, 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join("..", "..", "scripts", "check", "catalog-pydicom.py")
	res, err := exec.Command(python, "-I", script, manifest).CombinedOutput() // #nosec G204 -- the operator's interpreter.
	t.Logf("%s", res)
	if err != nil {
		t.Fatalf("the comparison with pydicom failed: %v", err)
	}
	if !strings.Contains(string(res), "0 differ") {
		t.Fatal("the comparison did not report that nothing differs")
	}
}
