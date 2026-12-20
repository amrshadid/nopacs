// SPDX-License-Identifier: Apache-2.0

package download_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// frozenRig is a fake archive holding patient pat-p's study stu-1 with series
// ser-1 to ser-n of per instances each, and a client for it.
type frozenRig struct {
	t     *testing.T
	fake  *fakeserver.Server
	c     *client.Client
	insts map[string]*fakeserver.Instance
}

// newFrozenRig seeds the archive and connects a client to it.
func newFrozenRig(t *testing.T, n, per int) *frozenRig {
	t.Helper()
	fake := fakeserver.New()
	fake.AddTenant(&v1.Tenant{Name: "lab1"})
	c, err := client.New(client.Config{DataDir: fake.ServeUnix(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	r := &frozenRig{t: t, fake: fake, c: c, insts: map[string]*fakeserver.Instance{}}
	for s := 1; s <= n; s++ {
		r.addSeries(s, per)
	}
	return r
}

// addSeries archives series ser-s with per instances.
func (r *frozenRig) addSeries(s, per int) {
	var list []*fakeserver.Instance
	for i := 1; i <= per; i++ {
		id := fmt.Sprintf("1.7.%d.%d", s, i)
		in := &fakeserver.Instance{ID: id, Data: bytes.Repeat([]byte{"abcdefgh"[s]}, 500+i*s)}
		list = append(list, in)
		r.insts[fmt.Sprintf("pat-p/stu-1/ser-%d/%s", s, id)] = in
	}
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-p", StudyLabel: "stu-1", Label: fmt.Sprintf("ser-%d", s), InstanceCount: int64(per), ArchiveTime: timestamppb.Now()}, list...)
}

// seriesRefs are the references of series ser-1 to ser-n, as a search lists them.
func seriesRefs(ns ...int) [][]string {
	var out [][]string
	for _, n := range ns {
		out = append(out, []string{"pat-p", "stu-1", fmt.Sprintf("ser-%d", n)})
	}
	return out
}

// sha is the hex SHA-256 of data.
func sha(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// readSelection reads the selection file as the JSON a person could read.
func readSelection(t *testing.T, path string) (doc struct {
	Search *download.SearchRecord `json:"search"`
	Frozen []download.FrozenFile  `json:"frozen"`
	Files  []map[string]any       `json:"files"`
	Refs   []string               `json:"refs"`
}) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// dcmFiles lists the finished files under dir, by path under it.
func dcmFiles(dir string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".dcm") {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// bytesRequested reads the ReadFiles requests that asked for file bytes.
func bytesRequested(fake *fakeserver.Server) []*v1.ReadFilesRequest {
	var out []*v1.ReadFilesRequest
	for _, q := range fake.ReadFilesRequests() {
		if !q.GetAnnounceOnly() {
			out = append(out, q)
		}
	}
	return out
}

// TestAFrozenSetIsOnDiskBeforeTheFirstByteAndIsAllAResumeFetches guards the
// freeze: the files a search finds are written to the selection file with
// their announced SHA-256 before any byte is fetched; a rerun then fetches
// that set only (a series archived since is not in it), names a file deleted
// since as removed while it fetches the rest, and names one edited since as
// changed.
func TestAFrozenSetIsOnDiskBeforeTheFirstByteAndIsAllAResumeFetches(t *testing.T) {
	r := newFrozenRig(t, 3, 2)
	dir, sel := filepath.Join(t.TempDir(), "out"), filepath.Join(t.TempDir(), "sel.json")
	at := time.Date(2026, 12, 4, 10, 21, 7, 0, time.UTC)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := download.Run(ctx, download.Options{Client: r.c, Tenant: "lab1", Refs: seriesRefs(1, 2, 3), Dir: dir, SelectionPath: sel,
		Search: &download.SearchRecord{Level: "series", Condition: `Modality == "MR"`, At: at},
		// The listing is done and the set recorded when this is called: the
		// run is stopped here, before any byte.
		OnPlan: func(download.Plan) { cancel() }})
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("the run stopped at the plan: %v", err)
	}
	if got := dcmFiles(dir); len(got) != 0 {
		t.Fatalf("files were written before the freeze was recorded: %v", got)
	}
	if n := len(bytesRequested(r.fake)); n != 0 {
		t.Fatalf("%d reads of file bytes before the freeze was recorded", n)
	}
	doc := readSelection(t, sel)
	if doc.Search == nil || doc.Search.Level != "series" || doc.Search.Condition != `Modality == "MR"` || !doc.Search.At.Equal(at) {
		t.Fatalf("the search record is %+v", doc.Search)
	}
	if len(doc.Frozen) != 6 || len(doc.Refs) != 0 {
		t.Fatalf("frozen %d files and %d references, want 6 and none", len(doc.Frozen), len(doc.Refs))
	}
	for _, f := range doc.Frozen {
		in := r.insts[f.Ref]
		if in == nil || f.SHA256 != sha(in.Data) || f.Bytes != int64(len(in.Data)) {
			t.Errorf("frozen %+v does not match the archive", f)
		}
	}

	// The archive changes: a series arrives, one is deleted, one instance of
	// another is deleted and one is edited.
	r.addSeries(4, 2)
	r.fake.RemoveSeries("lab1", "pat-p", "stu-1", "ser-3")
	r.fake.RemoveInstance("lab1", "pat-p", "stu-1", "ser-2", "1.7.2.2")
	r.insts["pat-p/stu-1/ser-1/1.7.1.1"].Data = []byte("edited after the freeze")

	var notes []string
	res, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Dir: dir, SelectionPath: sel,
		Search: doc.Search, Frozen: doc.Frozen, OnNote: func(m string) { notes = append(notes, m) }})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"pat-p/stu-1/ser-1/1.7.1.1.dcm", "pat-p/stu-1/ser-1/1.7.1.2.dcm", "pat-p/stu-1/ser-2/1.7.2.1.dcm"}
	if got := dcmFiles(dir); !slices.Equal(got, want) {
		t.Errorf("files %v, want %v (no file of the series archived since, none of the deleted)", got, want)
	}
	for _, q := range bytesRequested(r.fake) {
		if q.GetSeriesLabel() == "ser-4" {
			t.Errorf("a series archived after the freeze was read: %v", q)
		}
	}
	wantGone := []string{"pat-p/stu-1/ser-2/1.7.2.2", "pat-p/stu-1/ser-3/1.7.3.1", "pat-p/stu-1/ser-3/1.7.3.2"}
	gone := slices.Clone(res.Removed)
	sort.Strings(gone)
	if !slices.Equal(gone, wantGone) {
		t.Errorf("removed %v, want %v", gone, wantGone)
	}
	if res.Changed != 1 || res.Total != 3 || res.Files != 3 || len(res.Failures) != 0 {
		t.Errorf("changed %d, total %d, fetched %d, failures %v", res.Changed, res.Total, res.Files, res.Failures)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "pat-p/stu-1/ser-1/1.7.1.1.dcm")); string(got) != "edited after the freeze" {
		t.Errorf("the edited file holds %q, want it as the archive holds it now", got)
	}
	text := strings.Join(notes, "\n")
	for _, w := range append([]string{"changed since the set was frozen: pat-p/stu-1/ser-1/1.7.1.1"}, wantGone...) {
		if !strings.Contains(text, w) {
			t.Errorf("no note names %q:\n%s", w, text)
		}
	}
	if !res.Plan.Frozen || !res.Plan.FrozenAt.Equal(at) || res.Plan.RemovedFiles != 3 {
		t.Errorf("the plan says %+v", res.Plan)
	}
}

// TestAFrozenSetPastTheBoundIsRefusedBeforeAnyByte guards the bound on a
// frozen set: a search that finds more files than the bound is refused before
// a byte is read, with nothing written, naming the bound.
func TestAFrozenSetPastTheBoundIsRefusedBeforeAnyByte(t *testing.T) {
	r := newFrozenRig(t, 3, 2)
	dir, sel := filepath.Join(t.TempDir(), "out"), filepath.Join(t.TempDir(), "sel.json")
	_, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: seriesRefs(1, 2, 3), Dir: dir, SelectionPath: sel,
		Search: &download.SearchRecord{Level: "series", Condition: "x"}, MaxFrozen: 5})
	if err == nil || fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), "more than 5 files") {
		t.Fatalf("a set of 6 files over a bound of 5: %v", err)
	}
	if n := len(bytesRequested(r.fake)); n != 0 || len(dcmFiles(dir)) != 0 {
		t.Errorf("%d reads of bytes and files %v after a refusal", n, dcmFiles(dir))
	}
	if _, err := os.Stat(sel); err == nil {
		t.Error("a selection file was written for a refused set")
	}
	// Exactly at the bound is accepted.
	if _, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: seriesRefs(1, 2, 3), Dir: dir, SelectionPath: sel,
		Search: &download.SearchRecord{Level: "series", Condition: "x"}, MaxFrozen: 6}); err != nil {
		t.Errorf("a set of 6 files over a bound of 6: %v", err)
	}
}

// TestRefreshNamesTheFilesNoLongerInTheSet guards --refresh: a new freeze into
// a directory whose selection file holds an earlier set keeps the files still
// in it, fetches the new ones, and names the files that are not in the new
// set without deleting them.
func TestRefreshNamesTheFilesNoLongerInTheSet(t *testing.T) {
	r := newFrozenRig(t, 3, 2)
	dir, sel := filepath.Join(t.TempDir(), "out"), filepath.Join(t.TempDir(), "sel.json")
	search := &download.SearchRecord{Level: "series", Condition: "x"}
	if _, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: seriesRefs(1, 2, 3), Dir: dir, SelectionPath: sel, Search: search}); err != nil {
		t.Fatal(err)
	}
	r.addSeries(4, 1)
	before := len(bytesRequested(r.fake))
	res, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: seriesRefs(1, 2, 4), Dir: dir, SelectionPath: sel, Search: search, Refresh: true})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ser-3/1.7.3.1.dcm", "ser-3/1.7.3.2.dcm"}; len(res.NoLongerInSet) != 2 || !strings.HasSuffix(res.NoLongerInSet[0], want[0]) || !strings.HasSuffix(res.NoLongerInSet[1], want[1]) {
		t.Errorf("no longer in the set: %v, want the files of ser-3", res.NoLongerInSet)
	}
	if res.Files != 1 || res.Skipped != 4 || res.Total != 5 {
		t.Errorf("fetched %d, kept %d, total %d; want 1, 4 and 5", res.Files, res.Skipped, res.Total)
	}
	if len(bytesRequested(r.fake)) == before {
		t.Error("the new series was not fetched")
	}
	if len(dcmFiles(dir)) != 7 {
		t.Errorf("files %v: the files no longer in the set must stay on disk", dcmFiles(dir))
	}
	if doc := readSelection(t, sel); len(doc.Frozen) != 5 {
		t.Errorf("the selection file freezes %d files, want the new set of 5", len(doc.Frozen))
	}
}
