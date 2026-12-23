// SPDX-License-Identifier: Apache-2.0

package dirimport

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/importpath"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// wideNames is how many names the wide directories of the paging tests
// hold, read under a limit of widePage: five pages, the last one short.
const (
	wideNames = 23
	widePage  = 5
)

// seriesCorpus are the DICOM files of a wide series folder, by the index
// of the name each is written under: five instances of one series. Every
// other name is a text file, and two (wideFolders) are folders of one
// text file each, so the walk enters a directory in the middle of a page
// and comes back to read the next one.
var seriesCorpus = map[int]string{
	1: "ct5n-2062.dcm", 4: "ct5n-2392.dcm", 9: "ct5n-2693.dcm", 12: "ct5n-3023.dcm", 19: "ct5n-3353.dcm",
}

// unitCorpus are the DICOM files of a wide unit folder, by the index of
// the series folder each is written in: two instances of two series of
// one study, so each series folder names one series.
var unitCorpus = map[int]string{1: "ct2n-6293.dcm", 12: "ct5n-2062.dcm"}

// wideFolders are the indexes of a wide series folder's names that are
// folders.
var wideFolders = []int{7, 16}

// buildWide writes the wide directory at dir, under e.tree: wideNames
// names "e00" to "e22", the DICOM files corpus names and text files, and
// returns the paths of the entries a walk judges, in importpath.Compare's
// order. With entries set, each name is a folder of the layout's series
// level holding the entry instead.
func (e *env) buildWide(dir string, entries bool, corpus map[int]string) []string {
	e.t.Helper()
	var want []string
	for i := range wideNames {
		name := fmt.Sprintf("e%02d", i)
		p := dir + "/" + name
		switch {
		case entries:
			p += "/f.dcm"
		case slices.Contains(wideFolders, i):
			p += "/x.txt"
		default:
			p += ".dcm"
		}
		full := filepath.Join(e.tree, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			e.t.Fatal(err)
		}
		body := []byte("not DICOM\n")
		if c, ok := corpus[i]; ok {
			b, err := os.ReadFile(filepath.Join(corpusDir, c)) // #nosec G304 -- a test's own file names.
			if err != nil {
				e.t.Fatal(err)
			}
			body = b
		}
		if err := os.WriteFile(full, body, 0o600); err != nil { // #nosec G703 -- a test's own paths under its temporary directory.
			e.t.Fatal(err)
		}
		want = append(want, p)
	}
	slices.SortFunc(want, importpath.Compare)
	return want
}

// wideRun is what one import of a wide tree gave: the entries judged in
// order, the job's counts and its listed skips.
type wideRun struct {
	seen   []string
	counts tenant.ImportCounts
	skips  map[string]tenant.ImportSkipCode
}

// importWide imports the env's tree with import.max-dir-entries at limit,
// one unit at a time, and returns what it gave.
func (e *env) importWide(limit int) wideRun {
	e.t.Helper()
	e.settings.maxEntries.Store(int64(limit))
	e.settings.maxUnits.Store(1)
	j := e.createJob()
	cfg := e.config()
	var mu sync.Mutex
	var run wideRun
	cfg.seams.judged = func(p string) {
		mu.Lock()
		run.seen = append(run.seen, p)
		mu.Unlock()
	}
	s := e.start(cfg)
	ended := e.waitEnded(s, j.ID, importBound)
	if ended.State != tenant.JobDone {
		e.t.Errorf("job %s (%q), want done: a wide directory is walked, nothing in it hides DICOM", ended.State, ended.Reason)
	}
	run.counts = ended.Import.Counts
	run.skips = e.listedSkips(j.ID)
	mu.Lock()
	defer mu.Unlock()
	run.seen = slices.Clone(run.seen)
	return run
}

// checkWide checks an import of a wide tree against the entries it holds:
// each judged once, in order, its dicom DICOM files handed in and
// archived, a text file deeper than the layout skipped as outside_layout
// and every other one as not_part10.
func checkWide(t *testing.T, run wideRun, want []string, dicom int64) {
	t.Helper()
	if !slices.Equal(run.seen, want) {
		t.Errorf("the walk judged\n%v\nwant every entry once, in the walk's order:\n%v", run.seen, want)
	}
	c := run.counts
	if c.Found != wideNames || c.HandedIn != dicom || c.Archived != dicom || c.Reconcile() != "" ||
		c.Skipped[tenant.SkipDirectoryTooWide] != 0 {
		t.Errorf("counts %+v, want %d found, %d handed in and archived, none too wide", c, wideNames, dicom)
	}
	if n := int64(len(run.skips)); n != wideNames-dicom {
		t.Errorf("%d listed skips, want %d: %v", n, wideNames-dicom, run.skips)
	}
	for p, code := range run.skips {
		want := tenant.SkipNotPart10
		if strings.HasSuffix(p, "/x.txt") {
			want = tenant.SkipOutsideLayout
		}
		if code != want {
			t.Errorf("%s skipped as %s, want %s", p, code, want)
		}
	}
}

// TestADirectoryWiderThanTheSettingIsWalkedInPages guards a directory
// holding more names than import.max-dir-entries: read a page of at most
// that many names at a time, it is imported whole, in the same order and
// with the same rows as under a limit above its width, the walk entering
// a folder in the middle of a page and reading the next page after it.
// Read whole, such a directory was skipped as directory_too_wide, its
// files never handed in.
func TestADirectoryWiderThanTheSettingIsWalkedInPages(t *testing.T) {
	paged := newEnv(t, "")
	want := paged.buildWide("proj1/sessA/ct", false, seriesCorpus)
	got := paged.importWide(widePage)
	checkWide(t, got, want, int64(len(seriesCorpus)))
	whole := newEnv(t, "")
	whole.buildWide("proj1/sessA/ct", false, seriesCorpus)
	ref := whole.importWide(1000)
	if !slices.Equal(got.seen, ref.seen) || !maps.Equal(got.skips, ref.skips) || !maps.Equal(got.counts.Skipped, ref.counts.Skipped) {
		t.Errorf("paged by %d, the walk judged %v with skips %v; read whole, %v with %v", widePage, got.seen, got.skips,
			ref.seen, ref.skips)
	}
}

// TestAUnitFolderWiderThanTheSettingIsImported guards a unit's folder,
// at the layout's unit depth, holding more series folders than
// import.max-dir-entries: the listing queues it without reading its
// names, and its own unit walks it in pages, every file judged once.
// Read whole by the listing, it was skipped as directory_too_wide.
func TestAUnitFolderWiderThanTheSettingIsImported(t *testing.T) {
	e := newEnv(t, "")
	want := e.buildWide("proj1/sessA", true, unitCorpus)
	checkWide(t, e.importWide(widePage), want, int64(len(unitCorpus)))
}

// TestAWalkStoppedInALaterPageResumesAfterItsCursor guards resuming in a
// wide directory: a supervisor killed after the walk judged an entry of
// its third page, and a new one started, the new walk starts at its
// cursor's page, judges only what comes after the cursor, and no file is
// handed in twice.
func TestAWalkStoppedInALaterPageResumesAfterItsCursor(t *testing.T) {
	const at = 13 // e12, the third name of the third page of five
	e := newEnv(t, "")
	want := e.buildWide("proj1/sessA/ct", false, seriesCorpus)
	e.settings.maxEntries.Store(widePage)
	e.settings.maxUnits.Store(1)
	j := e.createJob()
	cfg := e.config()
	cfg.Interval = time.Hour    // the first supervisor reads its tenant once
	cfg.seams.renew = time.Hour // a lease the killed process held stays held
	reached, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var first, second []string
	var n atomic.Int64
	cfg.seams.judged = func(p string) {
		mu.Lock()
		first = append(first, p)
		mu.Unlock()
		if n.Add(1) == at {
			close(reached)
			<-release // held until the supervisor is killed
		}
	}
	sup, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := sup.Start(e.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reached:
	case <-time.After(importBound):
		close(release)
		t.Fatal("the first walk did not reach its entry")
	}
	killed, cancel := context.WithCancel(context.Background())
	cancel()
	_ = sup.Stop(killed)
	close(release)
	e.settings.maxUnits.Store(4)
	cfg2 := e.config()
	cfg2.seams.judged = func(p string) {
		mu.Lock()
		second = append(second, p)
		mu.Unlock()
	}
	ended := e.waitEnded(e.start(cfg2), j.ID, importBound)
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(first, want[:at]) {
		t.Errorf("the first walk judged %v, want %v", first, want[:at])
	}
	if !slices.Equal(second, want[at:]) {
		t.Errorf("the resumed walk judged %v, want only what follows the cursor: %v", second, want[at:])
	}
	if twice := e.sink.twice(); len(twice) > 0 {
		t.Errorf("files handed in more than once across the kill: %v", twice)
	}
	c := ended.Import.Counts
	if c.Found != wideNames || c.HandedIn != int64(len(seriesCorpus)) || c.Reconcile() != "" {
		t.Errorf("counts %+v, want %d found and %d handed in, each once", c, wideNames, len(seriesCorpus))
	}
}

// TestAnEntryWithABadNameIsSkippedUnderItsFolder guards a name the rule of
// a segment refuses (here a folder named with ":"): it is skipped whole as
// bad_name, counted once as found, listed under the folder that holds it
// (the name kept nowhere), and makes the job partial, since what is under
// it may be DICOM the archive lacks. Passed over silently, its subtree
// would leave the job done with its files uncounted. On SQLite.
func TestAnEntryWithABadNameIsSkippedUnderItsFolder(t *testing.T) {
	runBadName(t, "")
}

// TestAnEntryWithABadNameIsSkippedUnderItsFolderOnPostgres guards the same
// on Postgres, whose cursor then holds a name no path rule takes.
func TestAnEntryWithABadNameIsSkippedUnderItsFolderOnPostgres(t *testing.T) {
	runBadName(t, postgresAddress(t))
}

// runBadName imports a tree with a folder named with ":" into a tenant on
// the database given and checks what became of it.
func runBadName(t *testing.T, postgres string) {
	if runtime.GOOS == "windows" {
		t.Skip("\":\" cannot be in a name on Windows")
	}
	e := newEnv(t, postgres)
	e.writeFiles(map[string]string{
		"proj1/sessA/ct2/ct2n-6293.dcm":  "ct2n-6293.dcm",
		"proj1/sessA/ct:9/ct2n-6924.dcm": "ct2n-6924.dcm",
	})
	j := e.createJob()
	s := e.start(e.config())
	ended := e.waitEnded(s, j.ID, importBound)
	c := ended.Import.Counts
	if msg := c.Reconcile(); msg != "" {
		t.Errorf("the counts do not reconcile: %s: %+v", msg, c)
	}
	if ended.State != tenant.JobPartial {
		t.Errorf("job %s (%q), want partial: a name the archive cannot keep may hide DICOM", ended.State, ended.Reason)
	}
	if c.Found != 2 || c.HandedIn != 1 || c.Skipped[tenant.SkipBadName] != 1 {
		t.Errorf("counts %+v, want 2 found, 1 handed in, 1 skipped as bad_name", c)
	}
	if got := e.listedSkips(j.ID); len(got) != 1 || got["proj1/sessA"] != tenant.SkipBadName {
		t.Errorf("listed skips %v, want one bad_name row under proj1/sessA", got)
	}
}

// TestAFileWithAnotherNameIsSkipped guards hard links: a file with two
// names, one of which may lie outside the root, is skipped as not_regular
// under each name, never handed in.
func TestAFileWithAnotherNameIsSkipped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the count of a file's names is not read on Windows")
	}
	e := newEnv(t, "")
	e.writeFiles(map[string]string{"proj1/sessA/ct2/ct2n-6293.dcm": "ct2n-6293.dcm"})
	dir := filepath.Join(e.tree, "proj1", "sessA", "ct2")
	if err := os.Link(filepath.Join(dir, "ct2n-6293.dcm"), filepath.Join(dir, "again.dcm")); err != nil {
		t.Fatal(err)
	}
	j := e.createJob()
	s := e.start(e.config())
	ended := e.waitEnded(s, j.ID, importBound)
	c := ended.Import.Counts
	if c.Found != 2 || c.HandedIn != 0 || c.Skipped[tenant.SkipNotRegular] != 2 {
		t.Errorf("counts %+v, want 2 found, both skipped as not_regular", c)
	}
	got := e.listedSkips(j.ID)
	if got["proj1/sessA/ct2/again.dcm"] != tenant.SkipNotRegular || got["proj1/sessA/ct2/ct2n-6293.dcm"] != tenant.SkipNotRegular {
		t.Errorf("listed skips %v, want both names as not_regular", got)
	}
}

// TestAWalkHoldsOneDirectorysNames guards the memory of a deep walk: with
// wide directories at every level, the names the walk holds are at most
// one directory's whole and a bounded part of each directory above it,
// not every level's whole list, and every entry is still judged once.
func TestAWalkHoldsOneDirectorysNames(t *testing.T) {
	const (
		depth = 5
		wide  = 40
		keep  = 1024
	)
	e := newEnv(t, "")
	e.settings.maxEntries.Store(1000)
	// Each level holds the next one first ("0" sorts before the names)
	// and wide files of 100-byte names after it.
	level := filepath.Join(e.tree, "proj1", "sessA")
	var names []string
	for i := range wide {
		names = append(names, strconv.Itoa(1000+i)+strings.Repeat("n", 96))
	}
	for range depth {
		if err := os.MkdirAll(level, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			if err := os.WriteFile(filepath.Join(level, n), []byte("not DICOM\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		level = filepath.Join(level, "0")
	}
	j := e.createJob()
	cfg := e.config()
	cfg.seams.keep = keep
	var mu sync.Mutex
	most := 0
	cfg.seams.held = func(n int) {
		mu.Lock()
		most = max(most, n)
		mu.Unlock()
	}
	s := e.start(cfg)
	ended := e.waitEnded(s, j.ID, importBound)
	if c := ended.Import.Counts; c.Found != depth*wide || c.Reconcile() != "" {
		t.Errorf("counts %+v, want %d found, each once", c, depth*wide)
	}
	one := namesBytes(append(names, "0"))
	mu.Lock()
	defer mu.Unlock()
	if bound := one + depth*keep; most > bound {
		t.Errorf("the walk held %d bytes of names at most, want at most %d: one directory's %d and %d above each of %d levels",
			most, bound, one, keep, depth)
	}
}
