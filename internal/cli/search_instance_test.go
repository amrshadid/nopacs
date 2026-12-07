// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// instanceRows are two instances of one series, the second with no Instance
// Number, as a search at the instance level answers them.
func instanceRows() []*v1.SearchInstance {
	n := int64(2)
	return []*v1.SearchInstance{
		{PatientLabel: "pat-p", StudyLabel: "stu-1", SeriesLabel: "ser-1", SopInstanceUid: "1.7.1.1", SopClassUid: "1.2.840.10008.5.1.4.1.1.4", SizeBytes: 1501},
		{PatientLabel: "pat-p", StudyLabel: "stu-1", SeriesLabel: "ser-1", SopInstanceUid: "1.7.1.2", SopClassUid: "1.2.840.10008.5.1.4.1.1.4", InstanceNumber: &n, SizeBytes: 1502},
	}
}

// TestSearchListsInstances guards "search --level instance": the table holds
// each instance's labels, SOP Instance UID, number (a dash for none), SOP
// Class UID and size, the JSON names the rows "instances" and carries the
// count, an order by Instance Number reaches the request and sorts the
// rows, --refs writes the four-part reference a download reads, the facet
// and the count are shown, and a level the server cannot answer yet is
// refused with its reason.
func TestSearchListsInstances(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.fake.SetSearchInstances(instanceRows(), nil, false)
	r.fake.SetSearchCount(2, false, &v1.FacetValue{Value: "1.2.840.10008.5.1.4.1.1.4", Count: 2})

	out := mustOut(r, "search", "lab1", `has series (Modality == "MR")`, "--level", "instance", "--order", "InstanceNumber desc", "--count", "--facet", "SOPClassUID")
	lines := strings.Split(out, "\n")
	for i, want := range []string{
		"PATIENT STUDY SERIES SOP INSTANCE UID NUMBER SOP CLASS UID SIZE",
		"pat-p stu-1 ser-1 1.7.1.2 2 1.2.840.10008.5.1.4.1.1.4 1.5 KiB",
		"pat-p stu-1 ser-1 1.7.1.1 - 1.2.840.10008.5.1.4.1.1.4 1.5 KiB",
	} {
		if i >= len(lines) || strings.Join(strings.Fields(lines[i]), " ") != want {
			t.Errorf("line %d of the table is not %q:\n%s", i, want, out)
		}
	}
	if !strings.Contains(out, "1.2.840.10008.5.1.4.1.1.4  2") {
		t.Errorf("the facet's table is missing:\n%s", out)
	}
	if strings.Index(out, "1.7.1.2") > strings.Index(out, "1.7.1.1") {
		t.Errorf("the rows are not in the order asked (number descending):\n%s", out)
	}
	reqs := r.fake.SearchRequests()
	if last := reqs[len(reqs)-1]; last.GetLevel() != v1.SearchLevel_SEARCH_LEVEL_INSTANCE || orderOf(last) != "InstanceNumber desc" {
		t.Errorf("the request is %v, want the instance level ordered by InstanceNumber desc", last)
	}

	res := r.run("search", "lab1", "--level", "instance", "--json", "--count")
	var doc struct {
		Instances []map[string]any `json:"instances"`
		Total     *int64           `json:"totalCount"`
	}
	if res.code != 0 || json.Unmarshal([]byte(res.stdout), &doc) != nil || len(doc.Instances) != 2 ||
		doc.Instances[0]["sopInstanceUid"] != "1.7.1.1" || doc.Instances[1]["instanceNumber"] != "2" || doc.Total == nil || *doc.Total != 2 {
		t.Errorf("--json: exit %d, %q", res.code, res.stdout)
	}

	if got := mustOut(r, "search", "lab1", "--level", "instance", "--refs"); got != "pat-p/stu-1/ser-1/1.7.1.1\npat-p/stu-1/ser-1/1.7.1.2\n" {
		t.Errorf("--refs: %q", got)
	}
	if res := r.run("search", "lab1", "--level", "frame"); res.code != 2 || !strings.Contains(res.stderr, "--level is instance, series, study or patient") {
		t.Errorf("a level that is not one: %+v", res)
	}

	r.fake.SetSearchInstances(nil, nil, true)
	if res := r.run("search", "lab1", "--level", "instance"); res.code == 0 || !strings.Contains(res.stderr, "instance rows are still being built") {
		t.Errorf("instance rows not built: %+v, want the server's reason", res)
	}
}

// TestSearchAttributesListsInstanceAttributes guards "search attributes": the
// attributes of an instance row are listed apart, with their own state, which
// says "filling" while the instance rows are built, so a person sees why a
// search at that level is refused.
func TestSearchAttributesListsInstanceAttributes(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	attrs := []*v1.SearchAttribute{{Field: "ImageType", Ready: true, Kind: "code", Multi: true, Description: "how the image was made"}}
	r.fake.SetSearchInstances(nil, attrs, false)
	out := mustOut(r, "search", "attributes", "lab1")
	i := strings.Index(out, "INSTANCE ATTRIBUTES")
	if i < 0 || !strings.Contains(out[i:], "ImageType") || !strings.Contains(out[i:], "ready") {
		t.Errorf("the instance attributes are not listed ready:\n%s", out)
	}
	r.fake.SetSearchInstances(nil, attrs, true)
	out = mustOut(r, "search", "attributes", "lab1")
	if i := strings.Index(out, "INSTANCE ATTRIBUTES"); i < 0 || !strings.Contains(out[i:], "filling") {
		t.Errorf("the instance attributes are not listed filling while the rows are built:\n%s", out)
	}
}

// TestSearchExportAtTheInstanceLevel guards "search export --level instance":
// the level reaches the export route as the level parameter, and a level that
// is not one is refused before any request.
func TestSearchExportAtTheInstanceLevel(t *testing.T) {
	var got string
	h := wholeExport("patient,study,series,sop_instance_uid\r\npat-p,stu-1,ser-1,1.7.1.1\r\n", "1")
	r := exportRig(t, func(w http.ResponseWriter, req *http.Request) {
		got = req.URL.RawQuery
		h(w, req)
	})
	res := r.run("search", "export", "lab1", `has series (Modality == "MR")`, "--level", "instance")
	if res.code != 0 || !strings.Contains(res.stdout, "sop_instance_uid\r\npat-p,stu-1,ser-1,1.7.1.1") || !strings.Contains(got, "level=instance") {
		t.Errorf("exit %d, stdout %q, query %q", res.code, res.stdout, got)
	}
	before := r.fake.Requests()
	if res := r.run("search", "export", "lab1", "--level", "frame"); res.code != 2 || r.fake.Requests() != before {
		t.Errorf("a level that is not one: %+v", res)
	}
}

// TestDownloadBySearchAtTheInstanceLevel guards "dataset download --search
// --level instance": exactly the instances the search finds are downloaded
// (one file each, the other instance of their series left alone), the set is
// frozen as instance references with the level recorded, and the same
// instances reach a download through search --refs piped to --refs-file.
func TestDownloadBySearchAtTheInstanceLevel(t *testing.T) {
	r := newArchiveRig(t)
	want := seedMany(r, 1, 3, 2000)
	r.fake.SetSearchInstances([]*v1.SearchInstance{
		{PatientLabel: "pat-p", StudyLabel: "stu-1", SeriesLabel: "ser-1", SopInstanceUid: "1.7.1.1"},
		{PatientLabel: "pat-p", StudyLabel: "stu-1", SeriesLabel: "ser-1", SopInstanceUid: "1.7.1.3"},
	}, nil, false)
	out := filepath.Join(t.TempDir(), "out")
	res := r.must("dataset", "download", "lab1", "--search", `ImageType == "LOCALIZER"`, "--level", "instance", "--out", out, "--progress", "text")
	delete(want, "pat-p/stu-1/ser-1/1.7.1.2.dcm")
	checkTree(t, out, want, out+".selection.json")
	if got := readTree(t, out); len(got) != 2 {
		t.Errorf("the directory holds %d files, want the two instances found", len(got))
	}
	if !strings.Contains(res.stderr, "2 files") {
		t.Errorf("the plan does not say two files: %q", res.stderr)
	}
	doc, _ := os.ReadFile(out + ".selection.json")
	for _, w := range []string{`"level":"instance"`, `"ref":"pat-p/stu-1/ser-1/1.7.1.3"`} {
		if !strings.Contains(string(doc), w) {
			t.Errorf("the selection file lacks %s", w)
		}
	}
	if res := r.run("dataset", "download", "lab1", "--search", "x", "--level", "frame", "--out", filepath.Join(t.TempDir(), "o")); res.code != 2 || !strings.Contains(res.stderr, "--level is instance, series, study or patient") {
		t.Errorf("a level that is not one: %+v", res)
	}
}

// TestSavedSearchAtTheInstanceLevel guards a saved search of instances: the
// level reaches the server, the list names it "instance", and a run answers
// the instance rows as a table of instances, the level being the saved
// search's own.
func TestSavedSearchAtTheInstanceLevel(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.fake.SetSearchInstances(instanceRows(), nil, false)
	r.must("search", "save", "lab1", "ct-files", `has series (Modality == "CT")`, "--level", "instance")
	if got := r.fake.SavedSearches("lab1"); len(got) != 1 || got[0].GetLevel() != v1.SearchLevel_SEARCH_LEVEL_INSTANCE {
		t.Fatalf("the server holds %v, want one search at the instance level", got)
	}
	if list := mustOut(r, "search", "saved", "lab1"); !strings.Contains(list, "ct-files") || !strings.Contains(list, "instance") {
		t.Errorf("the list is %q, want the name and the instance level", list)
	}
	run := r.run("search", "lab1", "--saved", "ct-files")
	if run.code != 0 || !strings.Contains(run.stdout, "SOP INSTANCE UID") || !strings.Contains(run.stdout, "1.7.1.2") {
		t.Errorf("the run: exit %d, stdout %q, want a table of instances", run.code, run.stdout)
	}
}
