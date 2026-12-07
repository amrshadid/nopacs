// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// searchRows makes the search answer with series ser-n of pat-p/stu-1 for
// each n, as the archive's search would find them.
func searchRows(r *rig, ns ...int) {
	var rows []*v1.Series
	for _, n := range ns {
		rows = append(rows, &v1.Series{PatientLabel: "pat-p", StudyLabel: "stu-1", Label: fmt.Sprintf("ser-%d", n), Modality: "MR"})
	}
	r.fake.SetSearchRows(nil, nil, rows)
}

// bytesReads counts the ReadFiles requests that asked for file bytes.
func bytesReads(r *rig) (n int, series []string) {
	for _, q := range r.fake.ReadFilesRequests() {
		if !q.GetAnnounceOnly() {
			n++
			series = append(series, q.GetSeriesLabel())
		}
	}
	return n, series
}

// archiveSeries archives series ser-n of pat-p/stu-1 with per instances and
// returns the bytes of each by the path a download writes it to.
func archiveSeries(r *rig, n, per int) map[string][]byte {
	want := map[string][]byte{}
	var insts []*fakeserver.Instance
	for i := 1; i <= per; i++ {
		in := inst(fmt.Sprintf("1.7.%d.%d", n, i), 1500+i)
		insts = append(insts, in)
		want[fmt.Sprintf("pat-p/stu-1/ser-%d/%s.dcm", n, in.ID)] = in.Data
	}
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-p", StudyLabel: "stu-1", Label: fmt.Sprintf("ser-%d", n), InstanceCount: int64(per), Modality: "MR", ArchiveTime: timestamppb.New(fixedNow)}, insts...)
	return want
}

// TestDownloadBySearchFreezesTheSetAndResumesIt guards the download of a
// search's rows: the set is frozen in the selection file (by default beside
// the directory) and the plan says so; after a series is archived and another
// deleted, a rerun with the selection file alone, or with the same search,
// fetches no byte, does not touch the new series, names the deleted one as
// removed and exits 4; another search on that file is refused naming it,
// before any request; --refresh searches again, fetches the new series and
// names the files no longer in the set without deleting them.
func TestDownloadBySearchFreezesTheSetAndResumesIt(t *testing.T) {
	r := newArchiveRig(t)
	want := seedMany(r, 3, 2, 2000)
	searchRows(r, 1, 2, 3)
	out := filepath.Join(t.TempDir(), "out")
	sel := out + ".selection.json"

	res := r.must("dataset", "download", "lab1", "--search", `Modality == "MR"`, "--out", out, "--progress", "text")
	checkTree(t, out, want)
	if !strings.Contains(res.stderr, "frozen at 2026-11-17T12:00:00Z: ") || !strings.Contains(res.stderr, "6 files") || !strings.Contains(res.stderr, "a file archived after this is not in the set") {
		t.Errorf("the plan does not say the set is frozen: %q", res.stderr)
	}
	if _, err := os.Stat(sel); err != nil {
		t.Fatalf("no selection file beside the directory: %v", err)
	}
	doc, _ := os.ReadFile(sel)
	for _, w := range []string{`"condition":"Modality == \"MR\""`, `"level":"series"`, `"ref":"pat-p/stu-1/ser-3/1.7.3.2"`} {
		if !strings.Contains(string(doc), w) {
			t.Errorf("the selection file lacks %s", w)
		}
	}

	// The archive changes: ser-4 arrives, ser-3 is deleted. The search now
	// finds ser-1, ser-2 and ser-4.
	archiveSeries(r, 4, 2)
	r.fake.RemoveSeries("lab1", "pat-p", "stu-1", "ser-3")
	searchRows(r, 1, 2, 4)
	readsBefore, _ := bytesReads(r)

	for _, args := range [][]string{
		{"dataset", "download", "lab1", "--selection", sel, "--out", out, "--quiet"},
		{"dataset", "download", "lab1", "--search", `Modality == "MR"`, "--out", out, "--quiet"},
	} {
		searches := len(r.fake.SearchRequests())
		res = r.run(args...)
		if res.code != 4 {
			t.Fatalf("%v: exit %d, want 4 (not found): %s", args, res.code, res.stderr)
		}
		for _, w := range []string{"removed since the set was frozen: pat-p/stu-1/ser-3/1.7.3.1", "pat-p/stu-1/ser-3/1.7.3.2", "2 files were removed"} {
			if !strings.Contains(res.stderr, w) {
				t.Errorf("%v: standard error lacks %q:\n%s", args, w, res.stderr)
			}
		}
		if n, _ := bytesReads(r); n != readsBefore {
			t.Errorf("%v: %d reads of file bytes on a rerun of a whole set", args, n-readsBefore)
		}
		if _, err := os.Stat(filepath.Join(out, "pat-p/stu-1/ser-4")); err == nil {
			t.Errorf("%v: a series archived after the freeze was fetched", args)
		}
		if len(r.fake.SearchRequests()) != searches {
			t.Errorf("%v: a rerun of a frozen set searched again", args)
		}
	}
	if _, series := bytesReads(r); strings.Contains(strings.Join(series, ","), "ser-4") {
		t.Errorf("reads of file bytes named ser-4: %v", series)
	}

	// Another search on the same file is refused, naming the file, before any
	// request is made.
	requests, searches := r.fake.Requests(), len(r.fake.SearchRequests())
	res = r.run("dataset", "download", "lab1", "--search", `Modality == "CT"`, "--out", out, "--quiet")
	if res.code != 2 || !strings.Contains(res.stderr, sel) || !strings.Contains(res.stderr, "holds another search") || !strings.Contains(res.stderr, "--refresh") {
		t.Errorf("another search on the selection file: exit %d, %q", res.code, res.stderr)
	}
	if r.fake.Requests() != requests || len(r.fake.SearchRequests()) != searches {
		t.Error("a refused search made requests")
	}

	// --refresh freezes a new set into the directory.
	res = r.must("dataset", "download", "lab1", "--search", `Modality == "CT"`, "--refresh", "--out", out, "--quiet")
	if n, series := bytesReads(r); n == readsBefore || !strings.Contains(strings.Join(series, ","), "ser-4") {
		t.Errorf("--refresh did not fetch the new series: %v", series)
	}
	for _, w := range []string{"2 files are no longer in the set and kept in", "ser-3/1.7.3.1.dcm", "ser-3/1.7.3.2.dcm"} {
		if !strings.Contains(res.stderr, w) {
			t.Errorf("--refresh standard error lacks %q:\n%s", w, res.stderr)
		}
	}
	for path := range want {
		if _, err := os.Stat(filepath.Join(out, path)); err != nil {
			t.Errorf("%s was removed by --refresh: %v", path, err)
		}
	}
	checkTree(t, out, mergeBytes(want, archiveBytes(r, 4, 2)))
}

// archiveBytes returns the bytes of ser-n's instances by download path, from
// the archive as it is.
func archiveBytes(r *rig, n, per int) map[string][]byte {
	out := map[string][]byte{}
	for i := 1; i <= per; i++ {
		in := inst(fmt.Sprintf("1.7.%d.%d", n, i), 1500+i)
		out[fmt.Sprintf("pat-p/stu-1/ser-%d/%s.dcm", n, in.ID)] = in.Data
	}
	return out
}

// mergeBytes returns the union of two sets of files.
func mergeBytes(a, b map[string][]byte) map[string][]byte {
	out := map[string][]byte{}
	for _, m := range []map[string][]byte{a, b} {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// TestDownloadBySearchRefusesWhatItCannotChoose guards the flags of a search
// download: references and series filters are another way of choosing the
// set, --level takes series, study or patient, --refresh and --level mean
// nothing without --search, and a search that finds nothing is not found
// (exit 4); each is answered before a file is read.
func TestDownloadBySearchRefusesWhatItCannotChoose(t *testing.T) {
	r := newArchiveRig(t)
	seedMany(r, 1, 1, 1000)
	searchRows(r, 1)
	out := filepath.Join(t.TempDir(), "out")
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"pat-p", "--search", "x"}, 2, "name no references"},
		{[]string{"--search", "x", "--modality", "MR"}, 2, "two ways of choosing"},
		{[]string{"--search", "x", "--level", "frame"}, 2, "instance, series, study or patient"},
		{[]string{"--refresh", "--selection", filepath.Join(out, "s.json")}, 2, "needs --search"},
		{[]string{"--level", "study"}, 2, "give --search too"},
	} {
		res := r.run(append(append([]string{"dataset", "download", "lab1"}, c.args...), "--out", out, "--quiet")...)
		if res.code != c.code || !strings.Contains(res.stderr, c.want) {
			t.Errorf("%v: exit %d, %q; want exit %d naming %q", c.args, res.code, res.stderr, c.code, c.want)
		}
	}
	if n, _ := bytesReads(r); n != 0 {
		t.Errorf("%d reads of file bytes after refusals", n)
	}
	r.fake.SetSearchRows(nil, nil, nil)
	if res := r.run("dataset", "download", "lab1", "--search", "x", "--out", out, "--quiet"); res.code != 4 || !strings.Contains(res.stderr, "finds no series") {
		t.Errorf("a search that finds nothing: exit %d, %q", res.code, res.stderr)
	}
	if _, err := os.Stat(out + ".selection.json"); err == nil {
		t.Error("a selection file was written for a search that found nothing")
	}
}
