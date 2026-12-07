// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"path/filepath"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// instanceSetup is a tenant whose search answers two instances of one series,
// the second with no Instance Number, with the series archived so a download
// has files to fetch, and the instance rows built.
func instanceSetup(building bool) func(f *fakeserver.Server) {
	return func(f *fakeserver.Server) {
		addTenants(f, 1)
		n := int64(2)
		f.SetSearchInstances([]*v1.SearchInstance{
			{PatientLabel: "pat-a", StudyLabel: "stu-1", SeriesLabel: "ser-1", SopInstanceUid: "ser-1-i001", SopClassUid: "1.2.840.10008.5.1.4.1.1.4", InstanceNumber: &n, SizeBytes: 1200},
			{PatientLabel: "pat-a", StudyLabel: "stu-1", SeriesLabel: "ser-1", SopInstanceUid: "ser-1-i002", SopClassUid: "1.2.840.10008.5.1.4.1.1.4", SizeBytes: 1200},
		}, []*v1.SearchAttribute{{Field: "ImageType", Ready: true, Kind: "code", Multi: true}}, building)
		f.SetSearchCount(2, false)
		f.AddSeries("t000", &v1.Series{PatientLabel: "pat-a", StudyLabel: "stu-1", Label: "ser-1", Modality: "MR", InstanceCount: 3, SizeBytes: 3600, ArchiveTime: timestamp(-1)},
			mrInstance("ser-1", 1), mrInstance("ser-1", 2), mrInstance("ser-1", 3))
	}
}

// TestSearchInstancesFromTheScreen guards the instance level in the program:
// the attributes list shows the instance rows and whether they are built; the
// search form offers the level; the rows show each file's labels, number and
// UID (a dash for no number) at 80 columns; the command shown says the level;
// and enter opens the file's own header screen.
func TestSearchInstancesFromTheScreen(t *testing.T) {
	forSizes2(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, instanceSetup(false))
		r.key("enter", "enter", "m")
		r.expect("Search attributes of t000", "instance", "yes")
		r.key("s")
		r.expect("Search t000", "Level", "[series]")
		r.key("right", "right", "right")
		r.expect("[instance]")
		r.key("enter", "enter", "enter", "enter")
		r.expect("Search of t000: instances", "pat-a", "stu-1", "ser-1", "ser-1-i001", "ser-1-i002")
		r.expect("$ nopacs search t000 --level instance")
		reqs := r.fake.SearchRequests()
		if q := reqs[len(reqs)-1]; q.GetLevel() != v1.SearchLevel_SEARCH_LEVEL_INSTANCE {
			t.Fatalf("the search asked: %v", q)
		}
		r.key("enter")
		r.expect("Header of ser-1-i001")
	})
}

// TestSearchInstanceRowsNotBuiltAreRefusedOnTheForm guards the level before
// the instance rows are built: the server's refusal is on the form, no
// results open, and the attributes list says the rows are filling.
func TestSearchInstanceRowsNotBuiltAreRefusedOnTheForm(t *testing.T) {
	r := newRig(t, 120, 30, instanceSetup(true))
	r.key("enter", "enter", "m")
	r.expect("Search attributes of t000", "instance", "no: filling")
	r.key("s", "right", "right", "right", "enter", "enter", "enter", "enter")
	r.expect("Search t000", "instance rows are still being built")
	r.refuse("Search of t000: instances")
}

// TestSearchDownloadsEveryInstanceFound guards the download of a search from
// the screen: A reads every row found, asks for a directory, plans first (two
// files, the third instance of the series left out) and fetches nothing until
// the plan is chosen; then exactly the two instances arrive, one file each.
func TestSearchDownloadsEveryInstanceFound(t *testing.T) {
	r := newRig(t, 100, 30, instanceSetup(false))
	r.key("enter", "enter", "m", "s", "right", "right", "right", "enter", "enter", "enter", "enter")
	r.expect("Search of t000: instances")
	r.key("A")
	r.expect("Download the 2 instances found", "Directory")
	r.expect("nopacs dataset download t000 --search '' --level instance --out")
	dir := filepath.Join(t.TempDir(), "out")
	for range len("./nopacs-download") {
		r.key("backspace")
	}
	r.typeText(dir)
	r.key("enter")
	r.expect("Download plan for t000", "Files", "To fetch", "2")
	if _, err := os.Stat(dir); err == nil {
		t.Error("the plan wrote the directory before the download was chosen")
	}
	r.key("D")
	r.expect("2 files fetched", "done")
	for _, id := range []string{"ser-1-i001", "ser-1-i002"} {
		if _, err := os.Stat(filepath.Join(dir, "pat-a", "stu-1", "ser-1", id+".dcm")); err != nil {
			t.Errorf("%s was not downloaded: %v", id, err)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "pat-a", "stu-1", "ser-1"))
	if len(entries) != 2 {
		t.Errorf("the series directory holds %d files, want the two instances found", len(entries))
	}
}
