// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// pythonSearchEnv names the Python, with pydicom, that runs the search
// comparison; it is listed in docs/develop/testing.md.
const pythonSearchEnv = "NOPACS_CHECK_SEARCH_PYTHON"

// searchCases are the conditions the comparison runs, at the level that
// leads each: equality (folded, exact and in a list, on a value with
// several values too), ranges of numbers, dates and date-times, contains,
// prefix and like, present and absent, and, or and not, and has and every
// across the levels, down and up, to and from instances too, with facets of
// an instance's SOP Class UID and Image Type. Each is served by an index.
var searchCases = []struct {
	level v1.SearchLevel
	query string
	facet string
}{
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, "", "Modality"},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `Modality = "mr"`, "Manufacturer"},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `Modality == "MR"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `Modality == "mr"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `Modality nocase in ("ct", "pt")`, "Modality"},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `SeriesDescription = "t1_mprage"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `SeriesDescription = "muller strasse"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `SeriesDescription == "Müller Straße"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `Manufacturer = "SIEMENS"`, "Manufacturer"},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `PatientSex == "F"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `ImageType == "AXIAL"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `ImageType == "ORIGINAL" and ScanningSequence = "se"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `ScanningSequence in ("SE", "EP")`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `OperatorsName == "Roe^Ann"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `PatientName = "doe^peter"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `PatientName == "Müller^Hans"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `PatientName like "Roe*"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `PatientName present`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `PatientID == "SRCH-02"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `PatientID = "srch-03"`, "PatientID"},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `PatientID in ("SRCH-01", "SRCH-04")`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `AccessionNumber prefix "ACC-0" and StudyTime >= 06:00`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `AccessionNumber absent`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `StudyID = "s11"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `StudyTime >= 12:00:00`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `StudyTime between 06:00 and 18:00:00`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `StudyTime < 09:30`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `SliceThickness < 1.5`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `SliceThickness between 1 and 2.5`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `SliceThickness == 3.3`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `SeriesNumber >= 3`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `MagneticFieldStrength == 3`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `EchoTime > 20`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `RepetitionTime <= 500`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `FlipAngle != 90 and Modality == "MR"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `AcquisitionDate between 2023-06-01 and 2024-12-31`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `AcquisitionDate >= 2025-01-01`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `AcquisitionDateTime >= 2024-01-01T12:00:00`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `AcquisitionDateTime < 2023-12-01T00:00`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `SeriesDescription contains "mpr"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `ProtocolName contains "SAG"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `StudyDescription contains "brain"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `StudyDescription contains "cérébrale"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `ProtocolName like "T1W*"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `SeriesDescription nocase prefix "t1"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `ProtocolName present`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `Modality == "MR" and ProtocolName absent`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `OperatorsName present`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `Modality = "ct" or Manufacturer = "ge medical systems"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `Modality == "MR" and not SliceThickness < 1.5`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `Modality == "MR" and (BodyPartExamined = "head" or BodyPartExamined = "brain")`, "BodyPartExamined"},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `Modality == "MR" and has study (study.date between 2024-01-01 and 2025-12-31)`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `has study (every series (Modality == "MR")) and SliceThickness < 2`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `every study (study.date >= 2023-01-01) and Modality == "US"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, "", ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `study.date between 2023-06-01 and 2024-12-31`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `study.date > 2025-01-01`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `has series (Modality == "CT")`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `has series (AccessionNumber present) and has series (StudyTime >= 12:00:00)`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `has series (PatientName = "doe^peter")`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `every series (Modality == "MR")`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `every series (SeriesDescription present)`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `has series (Modality == "MR" and SliceThickness < 1.5)`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `has series (ImageType == "LOCALIZER") and study.date >= 2024-01-01`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `has series (SeriesDescription contains "fmri") and has series (Modality == "CT")`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `has series (Manufacturer = "siemens") or has series (Manufacturer = "philips")`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `has series (Modality == "MR") and not every series (Modality == "MR")`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `StudyDate between 2023-06-01 and 2024-12-31`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `ModalitiesInStudy == "CT"`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `ModalitiesInStudy in ("MR", "PT") and StudyDate >= 2024-01-01`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `Modality == "MR" and has study (StudyDate > 2024-01-01)`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_PATIENT, "", ""},
	{v1.SearchLevel_SEARCH_LEVEL_PATIENT, `has study (has series (Modality == "PT"))`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_PATIENT, `has series (SliceThickness > 4)`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_PATIENT, `every study (has series (Modality == "MR"))`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_PATIENT, `every study (every series (Manufacturer = "siemens"))`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_PATIENT, `has study (study.date < 2024-01-01)`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_PATIENT, `every study (study.date >= 2023-01-01) and has series (PatientSex == "F")`, ""},
	{instanceLevel, "", "SOPClassUID"},
	{instanceLevel, "", "ImageType"},
	{instanceLevel, `SOPClassUID == "1.2.840.10008.5.1.4.1.1.2"`, "ImageType"},
	{instanceLevel, `SOPClassUID in ("1.2.840.10008.5.1.4.1.1.4", "1.2.840.10008.5.1.4.1.1.7")`, "SOPClassUID"},
	{instanceLevel, `InstanceNumber == 2`, ""},
	{instanceLevel, `InstanceNumber absent`, "SOPClassUID"},
	{instanceLevel, `ContentDate >= 2025-01-01`, ""},
	{instanceLevel, `ContentDate between 2024-01-01 and 2024-12-31 and ImageType = "original"`, ""},
	{instanceLevel, `ImageType == "LOCALIZER" or ImageType == "DERIVED"`, "ImageType"},
	{instanceLevel, `has series (Modality == "CT")`, "SOPClassUID"},
	{instanceLevel, `has series (PatientSex == "F") and InstanceNumber == 1`, ""},
	{instanceLevel, `has study (study.date >= 2024-01-01) and not ImageType == "AXIAL"`, ""},
	{instanceLevel, `has series (every instance (InstanceNumber present))`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `has instance (InstanceNumber == 2)`, "Modality"},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `every instance (ContentDate >= 2024-01-01)`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_SERIES, `Modality == "MR" and has instance (SOPClassUID == "1.2.840.10008.5.1.4.1.1.2")`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `has instance (ImageType == "DERIVED")`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_STUDY, `every instance (SOPClassUID == "1.2.840.10008.5.1.4.1.1.2")`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_PATIENT, `has instance (ContentDate < 2025-01-01)`, ""},
	{v1.SearchLevel_SEARCH_LEVEL_PATIENT, `every instance (ContentDate >= 2024-06-01)`, ""},
}

// levelName is how the reference names a level.
var levelName = map[v1.SearchLevel]string{
	v1.SearchLevel_SEARCH_LEVEL_SERIES: "series", v1.SearchLevel_SEARCH_LEVEL_STUDY: "study", v1.SearchLevel_SEARCH_LEVEL_PATIENT: "patient",
	instanceLevel: "instance",
}

// TestSearchEqualsPydicom guards that what Search answers over a tenant
// archived by reception equals a reference filter that shares nothing with
// the archive: the files are made with go-dicom (values drawn from pools of
// case, accents, ranges, dates, lists and absences, the second file of a
// series with the lower SOP Instance UID and other values, each file its own
// Instance Number and Content Date), archived through
// the reception pipeline, and searched through the service by pages of
// seven rows with a count and, for some queries, a facet; then pydicom reads
// the same files and scripts/check/search-pydicom.py evaluates the same
// conditions, written from the grammar, and compares the rows, the counts
// and the facets. It fails on any difference.
func TestSearchEqualsPydicom(t *testing.T) {
	t.Parallel()
	python, asked := os.LookupEnv(pythonSearchEnv)
	if !asked {
		t.Skip(pythonSearchEnv + " is not set; `make check-search` runs this comparison with pydicom")
	}
	if python == "" {
		t.Fatal(pythonSearchEnv + " is empty; name an interpreter that has pydicom")
	}
	made := testkit.SearchFiles(t, filepath.Join("..", "receive", "testdata"), 1)
	files := make([][]byte, len(made))
	for i, f := range made {
		files[i] = f.Bytes
	}
	f := newPlaceFixture(t)
	a := receiveArchive(t, f, files)
	reader := f.as(f.lab1Reader)

	work := t.TempDir()
	var paths []string
	for id, b := range a.sent {
		name := filepath.Join(work, id+".dcm")
		if err := os.WriteFile(name, b, 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, name)
	}
	slices.Sort(paths)

	// A patient's key is its studies' Study Instance UIDs UIDs, sorted and joined.
	studies := mustCall[*v1.ListStudiesResponse](t, "ListStudies", call(reader.catalog.ListStudies,
		&v1.ListStudiesRequest{Tenant: "lab1", PageSize: 1000})).GetStudies()
	studiesOf := map[string][]string{}
	for _, s := range studies {
		studiesOf[s.GetPatientLabel()] = append(studiesOf[s.GetPatientLabel()], s.GetStudyInstanceUid())
	}
	for _, s := range studiesOf {
		slices.Sort(s)
	}
	// The UIDs the files hold, searched by their DICOM keywords: pydicom
	// reads each from the files, so each must find exactly its rows.
	seriesUIDs := mustCall[*v1.ListSeriesResponse](t, "ListSeries", call(reader.catalog.ListSeries,
		&v1.ListSeriesRequest{Tenant: "lab1", PageSize: 1000})).GetSeries()
	if len(studies) < 2 || len(seriesUIDs) < 2 {
		t.Fatalf("the files make %d studies and %d series, want at least 2 of each", len(studies), len(seriesUIDs))
	}
	st0, st1 := studies[0].GetStudyInstanceUid(), studies[1].GetStudyInstanceUid()
	se0, se1 := seriesUIDs[0].GetSeriesInstanceUid(), seriesUIDs[1].GetSeriesInstanceUid()
	cases := append(slices.Clip(searchCases), []struct {
		level v1.SearchLevel
		query string
		facet string
	}{
		{v1.SearchLevel_SEARCH_LEVEL_STUDY, `StudyInstanceUID == "` + st0 + `"`, ""},
		{v1.SearchLevel_SEARCH_LEVEL_STUDY, `StudyInstanceUID = "` + st1 + `"`, ""},
		{v1.SearchLevel_SEARCH_LEVEL_STUDY, `StudyInstanceUID in ("` + st0 + `", "` + st1 + `", "2.25.1")`, ""},
		{v1.SearchLevel_SEARCH_LEVEL_STUDY, `StudyInstanceUID prefix "` + st0[:strings.LastIndex(st0, ".")+1] + `"`, ""},
		{v1.SearchLevel_SEARCH_LEVEL_SERIES, `SeriesInstanceUID == "` + se0 + `"`, ""},
		{v1.SearchLevel_SEARCH_LEVEL_SERIES, `SeriesInstanceUID in ("` + se0 + `", "` + se1 + `")`, ""},
		{v1.SearchLevel_SEARCH_LEVEL_SERIES, `has study (StudyInstanceUID == "` + st1 + `")`, ""},
		{instanceLevel, `SOPInstanceUID == "` + made[0].SOP + `"`, ""},
		{instanceLevel, `SOPInstanceUID in ("` + made[0].SOP + `", "` + made[1].SOP + `") or has series (SeriesInstanceUID == "` + se1 + `")`, ""},
	}...)

	type facetCount = map[string]int64
	var queries []map[string]any
	for _, c := range cases {
		var keys []string
		var total *int64
		counts := facetCount{}
		token := ""
		for page := 0; ; page++ {
			if page > 200 {
				t.Fatalf("%s search %q: more than 200 pages of 7 rows", levelName[c.level], c.query)
			}
			r := mustCall[*v1.SearchResponse](t, "Search "+c.query, call(reader.search.Search, &v1.SearchRequest{
				Tenant: "lab1", Level: c.level, Query: c.query, PageSize: 7, PageToken: token, Count: page == 0, Facet: ifFirst(page == 0, c.facet)}))
			if page == 0 {
				total = r.TotalCount
				for _, fv := range r.GetFacet() {
					counts[fv.GetValue()] = fv.GetCount()
				}
			}
			for _, s := range r.GetSeries() {
				keys = append(keys, s.GetSeriesInstanceUid())
			}
			for _, s := range r.GetStudies() {
				keys = append(keys, s.GetStudyInstanceUid())
			}
			for _, s := range r.GetPatients() {
				keys = append(keys, strings.Join(studiesOf[s.GetLabel()], ","))
			}
			for _, s := range r.GetInstances() {
				keys = append(keys, s.GetSopInstanceUid())
			}
			if token = r.GetNextPageToken(); token == "" {
				break
			}
		}
		if total == nil {
			t.Fatalf("%s search %q: no count", levelName[c.level], c.query)
		}
		q := map[string]any{"level": levelName[c.level], "query": c.query, "keys": append([]string{}, keys...), "count": *total}
		if c.facet != "" {
			q["facet"], q["facet_counts"] = c.facet, counts
		}
		queries = append(queries, q)
	}

	manifest := filepath.Join(work, "answers.json")
	b, err := json.Marshal(map[string]any{"files": paths, "queries": queries})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, b, 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join("..", "..", "scripts", "check", "search-pydicom.py")
	res, err := exec.Command(python, "-I", script, manifest).CombinedOutput() // #nosec G204 -- the operator's interpreter.
	t.Logf("%s", res)
	if err != nil {
		t.Fatalf("the comparison with pydicom failed: %v", err)
	}
	if !strings.Contains(string(res), "0 differ") {
		t.Fatal("the comparison did not report that nothing differs")
	}
}

// ifFirst returns s on the first page and "" on the others, since a facet
// is asked once.
func ifFirst(first bool, s string) string {
	if first {
		return s
	}
	return ""
}
