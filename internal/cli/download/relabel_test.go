// SPDX-License-Identifier: Apache-2.0

package download_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// idRig is a fake archive holding patient pat-p, study stu-1 and series
// ser-1 to ser-n of per instances each, every series with its stable id as the
// archive gives it, and a client for it.
func idRig(t *testing.T, n, per int) *frozenRig {
	t.Helper()
	r := newFrozenRig(t, 0, 0)
	for s := 1; s <= n; s++ {
		var list []*fakeserver.Instance
		for i := 1; i <= per; i++ {
			id := fmt.Sprintf("1.7.%d.%d", s, i)
			in := &fakeserver.Instance{ID: id, Data: bytes.Repeat([]byte{"abcdefgh"[s]}, 500+i*s)}
			list = append(list, in)
			r.insts[fmt.Sprintf("pat-p/stu-1/ser-%d/%s", s, id)] = in
		}
		r.fake.AddSeries("lab1", &v1.Series{Id: fmt.Sprintf("ser_%d", s), PatientLabel: "pat-p", StudyLabel: "stu-1", Label: fmt.Sprintf("ser-%d", s),
			InstanceCount: int64(per), ArchiveTime: timestamppb.Now()}, list...)
	}
	return r
}

// TestARelabeledSeriesIsMovedOnDiskAndNotFetchedAgain guards a resume after
// a series was relabeled: the series is found again by its stable id, the
// files already fetched are moved to the place its new label gives them, and
// not one byte is read again. A set frozen by a search names the series by its
// old label, and one chosen by a patient reference by the new one; both are
// moved, and neither is told the series was removed.
func TestARelabeledSeriesIsMovedOnDiskAndNotFetchedAgain(t *testing.T) {
	for _, frozen := range []bool{true, false} {
		t.Run(fmt.Sprintf("frozen=%v", frozen), func(t *testing.T) {
			r := idRig(t, 2, 3)
			dir, sel := filepath.Join(t.TempDir(), "out"), filepath.Join(t.TempDir(), "sel.json")
			opts := download.Options{Client: r.c, Tenant: "lab1", Dir: dir, SelectionPath: sel, Refs: seriesRefs(1, 2)}
			if frozen {
				opts.Search = &download.SearchRecord{Level: "series", Condition: "x"}
			} else {
				opts.Refs = [][]string{{"pat-p"}}
			}
			if _, err := download.Run(context.Background(), opts); err != nil {
				t.Fatal(err)
			}
			before := len(bytesRequested(r.fake))
			r.fake.RelabelSeries("lab1", "pat-p", "stu-1", "ser-2", "ser-2-new")

			var notes []string
			opts.OnNote = func(m string) { notes = append(notes, m) }
			if frozen {
				doc := readSelection(t, sel)
				opts.Refs, opts.Frozen = nil, doc.Frozen
			}
			res, err := download.Run(context.Background(), opts)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"pat-p/stu-1/ser-1/1.7.1.1.dcm", "pat-p/stu-1/ser-1/1.7.1.2.dcm", "pat-p/stu-1/ser-1/1.7.1.3.dcm",
				"pat-p/stu-1/ser-2-new/1.7.2.1.dcm", "pat-p/stu-1/ser-2-new/1.7.2.2.dcm", "pat-p/stu-1/ser-2-new/1.7.2.3.dcm"}
			if got := dcmFiles(dir); !slices.Equal(got, want) {
				t.Errorf("files %v, want %v: the old label's files must be moved, not left behind", got, want)
			}
			if n := len(bytesRequested(r.fake)); n != before {
				t.Errorf("%d reads of file bytes after the relabel, want none", n-before)
			}
			if res.Renamed != 3 || res.Files != 0 || res.Skipped != 6 || len(res.Removed) != 0 {
				t.Errorf("renamed %d, fetched %d, kept %d, removed %v; want 3, 0, 6 and none", res.Renamed, res.Files, res.Skipped, res.Removed)
			}
			if !strings.Contains(strings.Join(notes, "\n"), "pat-p/stu-1/ser-2 is now pat-p/stu-1/ser-2-new") {
				t.Errorf("no note says the series was moved: %v", notes)
			}
			for _, name := range want[3:] {
				if got, _ := os.ReadFile(filepath.Join(dir, name)); !bytes.Equal(got, r.insts[strings.Replace(strings.TrimSuffix(name, ".dcm"), "ser-2-new", "ser-2", 1)].Data) {
					t.Errorf("%s holds other bytes than the archive's", name)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, "pat-p/stu-1/ser-2")); err == nil {
				t.Error("the emptied folder of the old label is still there")
			}
		})
	}
}

// TestAChangedFileOfAFrozenSetIsNamedOnce guards the notes of a resumed
// frozen set: a file edited after the freeze is named as changed by the run
// that fetches it as it is now, and a run after that, which finds it whole,
// does not name it again.
func TestAChangedFileOfAFrozenSetIsNamedOnce(t *testing.T) {
	r := idRig(t, 1, 2)
	dir, sel := filepath.Join(t.TempDir(), "out"), filepath.Join(t.TempDir(), "sel.json")
	search := &download.SearchRecord{Level: "series", Condition: "x"}
	if _, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: seriesRefs(1), Dir: dir, SelectionPath: sel, Search: search}); err != nil {
		t.Fatal(err)
	}
	frozen := readSelection(t, sel).Frozen
	r.insts["pat-p/stu-1/ser-1/1.7.1.1"].Data = []byte("edited after the freeze")
	for run := 1; run <= 3; run++ {
		var notes []string
		res, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Dir: dir, SelectionPath: sel, Search: search, Frozen: frozen,
			OnNote: func(m string) { notes = append(notes, m) }})
		if err != nil {
			t.Fatal(err)
		}
		if want := map[bool]int64{true: 1}[run == 1]; res.Changed != want {
			t.Errorf("run %d counts %d changed files, want %d", run, res.Changed, want)
		}
		named := strings.Contains(strings.Join(notes, "\n"), "changed since the set was frozen: pat-p/stu-1/ser-1/1.7.1.1")
		if named != (run == 1) {
			t.Errorf("run %d names the changed file: %v, want %v (%v)", run, named, run == 1, notes)
		}
	}
}

// TestEveryReadOfADownloadCarriesItsId guards the audit mark: the listing, the
// stream of bytes and the plain HTTP retrieve of a resumed partial file all
// send the download's id in Nopacs-Download, the id the result returns, and a
// second download has another.
func TestEveryReadOfADownloadCarriesItsId(t *testing.T) {
	r := idRig(t, 1, 2)
	dir := filepath.Join(t.TempDir(), "out")
	res, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: seriesRefs(1), Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.ID == "" {
		t.Fatal("the result names no download id")
	}
	reads := 0
	for _, s := range r.fake.SeenRequests() {
		if strings.HasSuffix(s.URL, "/nopacs.v1.DataService/ReadFiles") {
			reads++
			if got := s.Header.Get(client.DownloadHeader); got != res.ID {
				t.Errorf("a ReadFiles request carries %q, want %q", got, res.ID)
			}
		}
	}
	if reads < 2 {
		t.Errorf("%d ReadFiles requests seen, want the listing and the stream", reads)
	}
	res2, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: seriesRefs(1), Dir: filepath.Join(t.TempDir(), "again"), ID: "my-download-1"})
	if err != nil || res2.ID != "my-download-1" || res2.ID == res.ID {
		t.Errorf("a download named by the caller: %v %q", err, res2.ID)
	}
}
