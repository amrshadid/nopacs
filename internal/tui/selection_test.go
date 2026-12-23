// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/testkit"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestSelectionMarkOutcomes guards what a mark does at each level: a mark
// joins, a second one leaves, a mark inside an included branch leaves that
// part out of it, a second one takes it again, a mark inside an excluded part
// is blocked and names the exclusion, and an exclusion whose branch left goes
// with it.
func TestSelectionMarkOutcomes(t *testing.T) {
	var s selection
	steps := []struct {
		ref  string
		want markResult
		with string
	}{
		{"pat-a", markedNow, ""},
		{"pat-a/stu-1", excludedNow, "pat-a"},
		{"pat-a/stu-1/ser-1", blocked, "pat-a/stu-1"},
		{"pat-a/stu-1", includedAgain, ""},
		{"pat-a/stu-2/ser-1", excludedNow, "pat-a"},
		{"pat-a", unmarkedNow, ""},
	}
	for _, st := range steps {
		got, with := s.mark("lab1", st.ref, refInfo{})
		if got != st.want || with != st.with {
			t.Fatalf("marking %s: got %v %q, want %v %q", st.ref, got, with, st.want, st.with)
		}
	}
	if len(s.entries) != 0 {
		t.Errorf("an exclusion stayed with no branch to leave a part out of: %v", s.entries)
	}
	s.mark("lab1", "pat-a", refInfo{})
	if got, _ := s.mark("lab2", "pat-z", refInfo{}); got != markedNow || len(s.entries) != 1 || s.tenant != "lab2" {
		t.Errorf("a mark under another tenant did not start the selection afresh: %v", s)
	}
}

// TestSelectionStatesAndRefsFile guards how rows are drawn and how the
// selection is written: selected, inside, left out and holds each have their
// sign, and the file written has one reference a line with "!" before an
// exclusion, the form "dataset download --refs-file" reads back.
func TestSelectionStatesAndRefsFile(t *testing.T) {
	var s selection
	s.mark("lab1", "pat-a", refInfo{})
	s.mark("lab1", "pat-a/stu-1", refInfo{})
	s.mark("lab1", "pat-b/stu-3", refInfo{})
	for ref, want := range map[string]string{"pat-a": "[x]", "pat-a/stu-2": "(x)", "pat-a/stu-1/ser-1": "[-]", "pat-b": "[~]", "pat-c": ""} {
		if got := markText(s.stateOf("lab1", ref)); got != want {
			t.Errorf("%s is drawn %q, want %q", ref, got, want)
		}
	}
	if got, want := s.refsFileText("lab1"), "pat-a\n!pat-a/stu-1\npat-b/stu-3\n"; got != want {
		t.Errorf("the refs file is %q, want %q", got, want)
	}
	refs, excludes := s.refsOf("lab1")
	if len(refs) != 2 || len(excludes) != 1 || strings.Join(excludes[0], "/") != "pat-a/stu-1" {
		t.Errorf("refsOf gave %v and %v", refs, excludes)
	}
}

// TestDownloadCommandNamesTheRefsFilePastSix guards the command shown over a
// download: up to six references are written out with their exclusions, and
// past that it names a file of them, since a line of dozens could not be
// pasted.
func TestDownloadCommandNamesTheRefsFilePastSix(t *testing.T) {
	set := downloadSet{tenant: "lab1", refs: [][]string{{"p1"}, {"p2", "s1"}}, excludes: [][]string{{"p1", "s3"}}}
	if got, want := downloadCommand(set, "out", true, false), "nopacs dataset download lab1 p1 p2/s1 --exclude p1/s3 --out out --plan"; got != want {
		t.Errorf("the command is %q, want %q", got, want)
	}
	for _, r := range []string{"p3", "p4", "p5", "p6"} {
		set.refs = append(set.refs, []string{r})
	}
	set.refs = append(set.refs, []string{"p7"})
	got := downloadCommand(set, "out", true, false)
	if !strings.Contains(got, "--refs-file REFS") || strings.Contains(got, "p2/s1") {
		t.Errorf("past six references the command is %q", got)
	}
}

// TestDownloadPlanSaysWhatAnExclusionDidNotTake guards the plan's wording: the
// files an exclusion left out are counted, and an exclusion that matched
// nothing is named, since a mistyped label would otherwise download what the
// person meant to leave out.
func TestDownloadPlanSaysWhatAnExclusionDidNotTake(t *testing.T) {
	m := downloadPlanMsg{dir: "out", plan: download.Plan{Files: 4, Bytes: 4000, ExcludedFiles: 2, ExcludedBytes: 2000, WholeFiles: 1, Unmatched: []string{"p1/s9"}}}
	var all string
	for _, n := range downloadPlanView(m).notes {
		all += n + "\n"
	}
	for _, want := range []string{"2 files", "left out by an exclusion", "The exclusion p1/s9 took nothing out", "already whole"} {
		if !strings.Contains(all, want) {
			t.Errorf("the plan's notes lack %q: %s", want, all)
		}
	}
}

// TestRefsFileIsMadeForTheCallerAlone guards the file the plan offers: it is
// readable by its maker only and is never written over a file that exists.
func TestRefsFileIsMadeForTheCallerAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "refs.txt")
	if err := writeNewFile(path, "p1\n!p1/s3\n"); err != nil {
		t.Fatal(err)
	}
	if err := testkit.CheckPrivateFile(path); err != nil {
		t.Errorf("the file is not readable by its maker alone: %v", err)
	}
	if err := writeNewFile(path, "other\n"); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Errorf("a file that exists was written over: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "p1\n!p1/s3\n" {
		t.Errorf("the file holds %q", b)
	}
}

// TestSelectionScreenPlansAnExclusionThenFetchesNothingOnEsc guards the walk
// from marks to a plan: a patient is marked, its study is left out by a
// second mark, the selection screen shows the exclusion under its branch, the
// plan counts the left-out files and the command shown is the plan command,
// and leaving at the plan has written nothing.
func TestSelectionScreenPlansAnExclusionThenFetchesNothingOnEsc(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		data := seedReading(f)
		f.AddStudy("t000", &v1.Study{PatientLabel: "pat-a", Label: "stu-2", StudyDate: "20240106", SeriesCount: 1, InstanceCount: 1, SizeBytes: 1200, ArchiveTime: timestamp(-30)})
		f.AddSeries("t000", &v1.Series{PatientLabel: "pat-a", StudyLabel: "stu-2", Label: "ser-9", Modality: "CT", InstanceCount: 1, SizeBytes: 1200, ArchiveTime: timestamp(-30)},
			&fakeserver.Instance{ID: "1.2.3.9", Data: data, TransferSyntax: "1.2.840.10008.1.2.1"})
	})
	r.key("enter", "enter", "c")
	r.expect("Patients of t000", "pat-a")
	r.key("space")
	r.expect("pat-a marked (1 marked)")
	r.key("enter")
	r.expect("Studies of pat-a", "(x)")
	r.key("space")
	r.expect("pat-a/stu-1 is left out of pat-a")
	r.key("V")
	r.expect("Selection of t000", "[x] pat-a", "[-] pat-a/stu-1", "left out of pat-a", "$ nopacs dataset download t000 pat-a --exclude pat-a/stu-1 --out DIR --plan")
	r.key("D")
	r.expect("Download the selection")
	r.focus("Directory")
	for range len("./nopacs-download") {
		r.key("backspace")
	}
	r.typeText(dir)
	r.key("enter")
	r.expect("Download plan for t000", "Excluded", "2 files", "To fetch", "1 file", "--exclude pat-a/stu-1")
	r.key("esc")
	if _, err := os.Stat(dir); err == nil {
		t.Error("leaving the plan left a directory behind")
	}
	r.refuse("Download plan for t000")
}

// TestSearchResultsAreMarkedAndExported guards the search results: space marks
// a row and it appears on the selection screen, and E offers the export of
// the rows to a file, as the command does, without the condition in view.
func TestSearchResultsAreMarkedAndExported(t *testing.T) {
	r := newRig(t, 120, 40, searchSetup)
	r.key("enter", "enter", "m")
	r.key("s")
	r.expect("Search t000")
	r.key("tab")
	r.typeText(`Modality == "MR"`)
	r.key("tab", "tab", "enter")
	r.expect("Search of t000: series", "ser-000")
	r.key("space")
	r.expect("pat-a/stu-1/ser-000 marked (1 marked)", "[x]")
	r.key("V")
	r.expect("Selection of t000", "pat-a/stu-1/ser-000", "series")
	r.key("esc")
	r.key("E")
	r.expect("Export the rows of the search of t000", "File", "Format", `$ nopacs search export t000 'Modality == "MR"' --level series --format csv --out ./nopacs-search.csv`)
}

// TestExportIsKeptOnlyWhenTheServerProvedItWhole guards the export's check:
// a stream the server ends with trailers that say complete and give the row
// count is kept as a file, and one that ends without them is refused with the
// sentence that says what was written is incomplete and leaves no file.
func TestExportIsKeptOnlyWhenTheServerProvedItWhole(t *testing.T) {
	for _, tc := range []struct {
		name     string
		trailers bool
	}{{"proved", true}, {"cut", false}} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.trailers {
					w.Header().Set("Trailer", client.ExportCompleteTrailer+", "+client.ExportRowsTrailer)
				}
				_, _ = w.Write([]byte("level,label\nseries,ser-1\nseries,ser-2\n"))
				if tc.trailers {
					w.Header().Set(client.ExportCompleteTrailer, "true")
					w.Header().Set(client.ExportRowsTrailer, "2")
				}
			}))
			defer srv.Close()
			cl, err := client.New(client.Config{Server: srv.URL, Getenv: func(k string) string {
				if k == client.EnvKey {
					return "test-key"
				}
				return ""
			}})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "rows.csv")
			rows, err := exportToFile(t.Context(), cl, "lab1", searchParams{level: v1.SearchLevel_SEARCH_LEVEL_SERIES}, "csv", path)
			if tc.trailers {
				if err != nil || rows != 2 {
					t.Fatalf("a proved export: %d rows, %v", rows, err)
				}
				if got, _ := os.ReadFile(path); !strings.Contains(string(got), "ser-2") {
					t.Errorf("the file holds %q", got)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "so what was written is incomplete; run it again") {
				t.Fatalf("a cut export: %d rows, %v", rows, err)
			}
			if _, statErr := os.Lstat(path); statErr == nil {
				t.Error("a cut export left its file")
			}
		})
	}
}

// TestHeaderTooLargeIsSaidNotCut guards the header screen: an instance whose
// header the server left out as too large says so and names the way to get
// the file.
func TestHeaderTooLargeIsSaidNotCut(t *testing.T) {
	var all string
	for _, p := range headerPairs(&v1.InstanceMetadata{InstanceId: "1.2.3.2", JsonTooLarge: true}) {
		all += p.label + " " + p.value + "\n"
	}
	if !strings.Contains(all, "not shown: it is longer than 1 MiB") {
		t.Errorf("the header says %q", all)
	}
}

// TestInstanceHeaderReadsItsMetadata guards where the header comes from: the
// metadata service answers for the instance, once, and the screen shows its
// attributes.
func TestInstanceHeaderReadsItsMetadata(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) { seedReading(f) })
	r.key("enter", "enter", "c", "enter", "enter", "i", "m")
	r.expect("Instances of ser-1", "1.2.3.1")
	r.key("enter")
	r.expect("Header of 1.2.3.1", "(0008,0060)", "CS: MR", "$ nopacs series show t000 pat-a/stu-1/ser-1 --metadata")
	if got := r.calls("GetInstanceMetadata"); got != 1 {
		t.Errorf("the header asked the metadata service %d times, want once", got)
	}
}

// TestRefsFileNoteKeepsReadableByYouOnlyBeforeALongPath guards the status line
// after the references are written: at eighty columns with a path of two
// hundred characters the line that cuts at its end still says the file is
// readable by its owner only.
func TestRefsFileNoteKeepsReadableByYouOnlyBeforeALongPath(t *testing.T) {
	c := &ctx{w: 80}
	f, ok := newRefsFileForm(c, downloadSet{tenant: "lab1", refs: [][]string{{"p1"}}}).(formScreen)
	if !ok {
		t.Fatal("the references form is not a form")
	}
	dir := t.TempDir()
	for len(dir) < 200 {
		dir = filepath.Join(dir, strings.Repeat("d", 40))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Skipf("the system takes no path this long: %v", err)
	}
	f.fields[0].in = f.fields[0].in.set(filepath.Join(dir, "refs.txt"))
	cmd, err := f.submit(c, f)
	if err != nil || cmd == nil {
		t.Fatalf("submit: %v", err)
	}
	back, ok := cmd().(backMsg)
	if !ok {
		t.Fatal("the form did not go back")
	}
	if line := trunc(clean(back.note), 80); !strings.Contains(line, "(readable by you only)") || !strings.Contains(line, "refs.txt") {
		t.Errorf("the status line at 80 columns is %q", line)
	}
}
