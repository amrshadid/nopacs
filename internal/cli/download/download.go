// SPDX-License-Identifier: Apache-2.0

package download

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// partSuffix marks a file that is still arriving.
const partSuffix = ".part"

// recordSuffix, after a .part's name, names the file that holds the
// SHA-256 of the file the .part is the start of.
const recordSuffix = partSuffix + ".sha256"

// maxStreamRetries is how many times in a row a stream that ended without
// progress is opened again before the download gives up.
const maxStreamRetries = 3

// reportEvery is the least time between two progress reports, so a fast
// download does not spend its time drawing.
const reportEvery = 100 * time.Millisecond

// Options say what to download and where to report.
type Options struct {
	// Client reaches the server.
	Client *client.Client
	// Tenant is the tenant's name.
	Tenant string
	// Ref is one reference: the patient, then optionally its study, the
	// study's series and one instance of the series, every part a valid
	// label. It is the same as a single entry in Refs.
	Ref []string
	// Refs are further references, each like Ref. A file named by more than
	// one of them is fetched once.
	Refs [][]string
	// Exclude are references, each like Ref, whose files are taken out of the
	// set Ref and Refs make: "these three patients but not that study" is
	// three references and one exclusion.
	Exclude [][]string
	// PlanOnly ends the run once the listing is done: Result.Plan says what
	// the set holds, and nothing is fetched, written or recorded.
	PlanOnly bool
	// OnPlan, when set, is told what the set holds once the listing is done,
	// before the first byte is fetched. It is serialized with OnProgress.
	OnPlan func(Plan)
	// Digest asks for Plan.Digest, so a caller can tell that a later run
	// names the very files an earlier plan showed.
	Digest bool
	// Search, when set, says the set is a search's: Refs are the rows the
	// search found. The run freezes the set before the first byte, lists
	// every file with the length and SHA-256 announced and records them with
	// the search in the selection file (SelectionPath is then required), so a
	// file archived or removed later does not change what a rerun fetches.
	Search *SearchRecord
	// Frozen, with Search, is a set frozen by an earlier run and read from its
	// selection file: Refs are ignored and the files fetched are these and no
	// others. A file no longer in the archive is named in Result.Removed and
	// the rest is fetched; one whose announced SHA-256 differs is fetched as
	// it is now and named.
	Frozen []FrozenFile
	// Refresh, with a fresh freeze, names in Result.NoLongerInSet the files
	// the selection file recorded as whole that the new set does not hold. It
	// deletes nothing.
	Refresh bool
	// MaxFrozen is the most files a frozen set may hold: DefaultMaxFrozen when
	// zero. A search that finds more is refused before any byte.
	MaxFrozen int
	// OnNote, when set, is told of each change in a frozen set (a file
	// removed or changed since the freeze), in a sentence that names it.
	// It is serialized with OnProgress.
	OnNote func(message string)
	// Dir is the directory to download into, made when missing.
	Dir string
	// Parallel is how many streams are held open at once: DefaultParallel
	// when zero, at most MaxParallel. The download lowers it by itself when
	// the server refuses a stream, so it never needs to be set to what a
	// server allows.
	Parallel int
	// LimitRate is the most bytes per second all streams receive together;
	// zero is no bound.
	LimitRate int64
	// SelectionPath, when set, is the file that records which files are
	// whole and checked, written atomically while the download runs. A run
	// with the same file skips what it records without reading it again,
	// as long as the file on disk is as it was when recorded.
	SelectionPath string
	// Layout is "" for <Dir>/<patient>/<study>/<series>/<id>.dcm,
	// LayoutBagIt for a bag (RFC 8493) in Dir, with the files under data/,
	// LayoutMedia for a DICOM file-set (PS3.10) with its DICOMDIR, or
	// LayoutBagItMedia for the file-set inside the bag's data/. The bag's
	// manifest and tag files and the DICOMDIR are written when every file of
	// the set is whole and none failed.
	Layout string
	// FileSetID is the File-set ID of a file-set (FileSetID makes one from a
	// name); NOPACS when empty.
	FileSetID string
	// MediaExplicit asks the server, for a file-set, for each instance in
	// Explicit VR Little Endian (a lossless copy, WADO-RS transfer-syntax)
	// when it is stored in another syntax, so the set meets the profile of
	// PS3.11 Annex D. An instance the server cannot convert stays as stored.
	MediaExplicit bool
	// MaxMedia is the most instances a file-set may hold: DefaultMaxMedia when
	// zero. A larger set is refused before any byte, since the DICOMDIR is
	// built whole in memory.
	MaxMedia int
	// ID names this download in the archive's audit: each read it makes
	// carries it. A random one is made when empty. At most 64 of A-Z, a-z,
	// 0-9, ".", "_" and "-"; the server ignores any other value.
	ID string
	// OnProgress, when set, is told how far the whole download is, at most
	// ten times a second and at each phase's end. It is never called by two
	// goroutines at once and must not block.
	OnProgress func(Progress)
	// OnFailure, when set, is told of each file removed because it did not
	// match its announcement, in a sentence that names it. It is serialized
	// with OnProgress.
	OnFailure func(message string)
	// OnThrottle, when set, is told that the server refused a stream, how
	// long the download waits before asking again and how many streams it
	// now holds open at most. It is serialized with OnProgress.
	OnThrottle func(wait time.Duration, streams int)
}

// Result is what a finished download did.
type Result struct {
	// ID is the download's id, as the audit entries of its reads carry it.
	ID string
	// Files is how many files this run fetched and checked.
	Files int64
	// Skipped is how many were already whole on disk.
	Skipped int64
	// Resumed is how many were finished from a partial copy.
	Resumed int64
	// Bytes is how many bytes this run received.
	Bytes int64
	// Total is how many files the set holds.
	Total int64
	// Failures names each file removed for not matching its announcement,
	// with why.
	Failures []string
	// Elapsed is how long the run took.
	Elapsed time.Duration
	// Bag is the directory of the bag written, or empty.
	Bag string
	// Plan is what the set held when it was listed.
	Plan Plan
	// Media is what a file-set is, once its DICOMDIR is written; nil for any
	// other layout, or when a file failed.
	Media *MediaReport
	// Removed names each file of a frozen set that the archive no longer holds
	// under its place, as patient/study/series/instance.
	Removed []string
	// Renamed counts the files moved on disk because their series was
	// relabeled since an earlier run, and so not fetched again.
	Renamed int64
	// Changed counts the files of a frozen set whose announced SHA-256
	// differs from the frozen one; each was fetched as it is now.
	Changed int64
	// NoLongerInSet names, under a refresh, the files recorded as whole that
	// the new set does not hold; they stay on disk.
	NoLongerInSet []string
}

// DefaultMaxFrozen is the most files a frozen set holds: it keeps the memory
// of the plan and the size of the selection file bounded.
const DefaultMaxFrozen = 1_000_000

// ErrTooManyFrozen is in the chain of the error of a search that finds more
// files than Options.MaxFrozen, so a caller with a bound of its own can say
// it in its own words.
var ErrTooManyFrozen = errors.New("the search finds more files than one frozen set holds")

// frozenRefs returns the references of a frozen set's files, each checked as
// ParseRef checks one.
func frozenRefs(files []FrozenFile) ([][]string, error) {
	refs := make([][]string, 0, len(files))
	for _, f := range files {
		ref, err := ParseRef(f.Ref)
		if err != nil || len(ref) != 4 {
			return nil, fault.New(fault.Invalid, "the selection file holds a frozen file that is not a reference to an instance: "+output.Clean(f.Ref))
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// refs returns the references and the exclusions of o, each checked as
// ParseRef checks one, and each named once.
func (o Options) refs() (refs, excludes [][]string, err error) {
	var all [][]string
	if len(o.Ref) > 0 {
		all = append(all, o.Ref)
	}
	all = append(all, o.Refs...)
	if refs, err = checkedRefs(all); err != nil {
		return nil, nil, err
	}
	if len(refs) == 0 {
		return nil, nil, fault.New(fault.Invalid, "name what to download: a patient, a study, a series or an instance")
	}
	if excludes, err = checkedRefs(o.Exclude); err != nil {
		return nil, nil, err
	}
	return refs, excludes, nil
}

// checkedRefs returns refs without repeats, each checked as ParseRef checks
// a reference written as text.
func checkedRefs(refs [][]string) ([][]string, error) {
	seen := map[string]bool{}
	var out [][]string
	for _, ref := range refs {
		if len(ref) < 1 || len(ref) > 4 {
			return nil, fault.New(fault.Invalid, fmt.Sprintf("%q is not a patient, study, series or instance: use %s", output.Clean(refText(ref)), refForm))
		}
		if _, err := ParseRef(refText(ref)); err != nil {
			return nil, err
		}
		if k := refText(ref); !seen[k] {
			seen[k] = true
			out = append(out, ref)
		}
	}
	return out, nil
}

// Run downloads and returns what it did. It returns an error when the
// download could not finish (the server refused or stopped for good, the
// context ended, the disk failed); files that did not match are not an error
// here but are in Result.Failures, so the caller decides how to say it. After
// an error the files already whole stay, and running again continues.
func Run(ctx context.Context, o Options) (*Result, error) {
	return start(ctx, o, realClock())
}

// start is Run with the clock it waits by.
func start(ctx context.Context, o Options, clk clock) (*Result, error) {
	// Every read of the run says which download it is for, so the archive's
	// audit can tell its reads from a person's.
	if o.ID != "" && !client.ValidDownloadID(o.ID) {
		return nil, fault.New(fault.Invalid, "a download's id is 1 to 64 letters, digits, dots, underscores and hyphens")
	}
	refs, excludes, err := o.refs()
	if o.Frozen != nil {
		if o.Search == nil {
			return nil, fault.New(fault.Internal, "a frozen set needs the search it was made by")
		}
		if refs, err = frozenRefs(o.Frozen); err == nil {
			excludes, err = checkedRefs(o.Exclude)
		}
	}
	if err != nil {
		return nil, err
	}
	if o.Search != nil && o.SelectionPath == "" && !o.PlanOnly {
		return nil, fault.New(fault.Invalid, "a set made by a search is frozen in a selection file: name one")
	}
	bag, media, err := layoutOf(o.Layout)
	if err != nil {
		return nil, err
	}
	if o.MediaExplicit && !media {
		return nil, fault.New(fault.Invalid, "a conversion to Explicit VR Little Endian is for a file-set: use the media layout")
	}
	parallel := o.Parallel
	switch {
	case parallel == 0:
		parallel = DefaultParallel
	case parallel < 0 || parallel > MaxParallel:
		return nil, fault.New(fault.Invalid, fmt.Sprintf("parallel must be from 1 to %d", MaxParallel))
	}
	root := o.Dir
	if bag {
		root = filepath.Join(o.Dir, bagPayloadDir)
	}
	// A plan only looks: it makes no directory and writes no selection file,
	// though it reads one to know what is already whole.
	if !o.PlanOnly {
		if err := os.MkdirAll(root, 0o700); err != nil {
			return nil, fault.Wrap(fault.Invalid, err, "cannot make the directory "+root+": "+err.Error())
		}
	}
	// A frozen set is recorded by its files, not by the references it was
	// found with.
	chosen := refTexts(refs)
	if o.Search != nil {
		chosen = nil
	}
	sel, err := loadSelection(o.SelectionPath, o.Tenant, o.Layout, chosen, refTexts(excludes))
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, err.Error())
	}
	if o.PlanOnly {
		sel.path = ""
	}
	// A download continued from its selection file keeps its id, so every
	// read of it, in whichever run, carries one.
	if o.ID == "" {
		o.ID = sel.id
	}
	if o.ID == "" {
		o.ID = newID()
	}
	if sel.id != o.ID {
		sel.id = o.ID
	}
	ctx = client.WithDownload(ctx, o.ID)
	r := &run{o: o, c: o.Client, tenant: o.Tenant, root: root, clk: clk, sel: sel, phase: PhaseListing,
		lim: newLimiter(o.LimitRate, clk), gate: newGate(parallel, clk), started: clk.now(), count: newCount(excludes, o.Digest), media: media}
	if o.Search != nil {
		sel.search, sel.frozen = o.Search, o.Frozen
		if o.Frozen == nil {
			r.freezing, r.maxFrozen = true, cmp.Or(o.MaxFrozen, DefaultMaxFrozen)
		} else {
			r.frozen = make(map[string]string, len(o.Frozen))
			r.frozenSeries = map[string]string{}
			for _, f := range o.Frozen {
				r.frozen[f.Ref] = f.SHA256
				if ref := strings.Split(f.Ref, "/"); f.SeriesID != "" && len(ref) == 4 {
					r.frozenSeries[refText(ref[:3])] = f.SeriesID
				}
			}
		}
	}
	lanes, err := r.list(ctx, refs)
	if err != nil {
		_ = sel.save()
		return nil, r.interrupted(ctx, err)
	}
	plan := r.plan()
	if media && plan.Files > int64(cmp.Or(o.MaxMedia, DefaultMaxMedia)) {
		return nil, fault.New(fault.Invalid, fmt.Sprintf("the set holds %d instances, more than the %d a file-set takes (the DICOMDIR is built whole in memory); nothing was fetched: split the set, or raise --media-max-instances", plan.Files, cmp.Or(o.MaxMedia, DefaultMaxMedia)))
	}
	if o.Search != nil {
		at := o.Search.At
		if r.freezing {
			if at.IsZero() {
				at = clk.now()
			}
			at = at.UTC().Truncate(time.Second)
			if len(r.frozenList) == 0 {
				return nil, fault.New(fault.NotFound, "the search finds rows that hold no file")
			}
			sel.freeze(SearchRecord{Level: o.Search.Level, Condition: o.Search.Condition, At: at}, r.frozenList)
			// The set is on disk before the first byte, so a rerun fetches
			// this set whatever the archive holds by then.
			if err := sel.save(); err != nil {
				return nil, fault.Wrap(fault.Internal, err, err.Error())
			}
		}
		plan.Frozen = true
		plan.FrozenAt = at
		r.mu.Lock()
		plan.RemovedFiles, plan.ChangedFiles = int64(len(r.removed)), r.changed
		r.mu.Unlock()
	}
	if plan.Files == 0 && plan.ExcludedFiles > 0 {
		return nil, fault.New(fault.Invalid, "the exclusions take out every file the references name: nothing is left to download")
	}
	if o.OnPlan != nil {
		r.repMu.Lock()
		o.OnPlan(plan)
		r.repMu.Unlock()
	}
	if o.PlanOnly {
		res := r.result()
		res.Plan = plan
		return res, nil
	}
	if media {
		// An index from an earlier run names a set this run may change.
		r.removeIndex()
	}
	r.setPhase(PhaseDownloading)
	r.report(true)
	err = r.work(ctx, lanes, parallel)
	if err != nil {
		return nil, r.interrupted(ctx, err)
	}
	r.setPhase(PhaseDone)
	r.report(true)
	if err := sel.save(); err != nil {
		return nil, fault.Wrap(fault.Internal, err, "the files are whole, but "+err.Error())
	}
	res := r.result()
	res.Plan = plan
	if media && len(res.Failures) == 0 {
		if res.Media, err = r.mediaFinish(ctx); err != nil {
			return nil, err
		}
		if err := r.sel.save(); err != nil {
			return nil, fault.Wrap(fault.Internal, err, err.Error())
		}
	}
	if bag && len(res.Failures) == 0 {
		if err := r.bag(); err != nil {
			return nil, fault.Wrap(fault.Internal, err, err.Error())
		}
		res.Bag = o.Dir
	}
	return res, nil
}

// run is one run of Run: what the streams share.
type run struct {
	o       Options
	c       *client.Client
	tenant  string
	root    string
	clk     clock
	lim     *limiter
	gate    *gate
	sel     *selection
	started time.Time
	// media says the set is laid out as a file-set; index is the DICOMDIR
	// written, for a bag's manifest.
	media bool
	index *BagFile

	mu                      sync.Mutex
	phase                   string
	files, skipped, resumed int64
	failed, bytes           int64
	filesTotal, bytesTotal  int64
	// seriesIDs maps a series' labels to its stable id, from the markers of
	// the streams; renamed counts the files moved on disk because their
	// series was relabeled.
	seriesIDs map[string]string
	renamed   int64
	failures  []string
	current   string
	tr        tracker
	count     *count

	// The frozen set: frozen maps a frozen file's reference to its announced
	// SHA-256 when a set frozen earlier is resumed; freezing says this run
	// freezes one, collecting frozenList up to maxFrozen files. removed names
	// the files of the frozen set no longer in the archive, changed counts
	// those whose checksum differs, noLonger the files a refresh drops.
	frozen map[string]string
	// frozenSeries maps the labels a frozen set knew a series by to its stable
	// id, to find it again when it was relabeled.
	frozenSeries map[string]string
	freezing     bool
	frozenList   []FrozenFile
	maxFrozen    int
	removed      []string
	changed      int64
	noLonger     []string

	// repMu serializes the caller's callbacks.
	repMu      sync.Mutex
	lastReport time.Time
	seq        uint64
	lastSeq    uint64
}

// result is what the run did.
func (r *run) result() *Result {
	r.mu.Lock()
	defer r.mu.Unlock()
	return &Result{ID: r.o.ID, Files: r.files, Skipped: r.skipped, Resumed: r.resumed, Bytes: r.bytes, Total: r.filesTotal, Failures: append([]string(nil), r.failures...), Elapsed: r.clk.now().Sub(r.started),
		Removed: append([]string(nil), r.removed...), Changed: r.changed, Renamed: r.renamed, NoLongerInSet: append([]string(nil), r.noLonger...)}
}

// setPhase moves the run to a phase.
func (r *run) setPhase(p string) {
	r.mu.Lock()
	r.phase = p
	r.mu.Unlock()
}

// snapshot is the progress now; the caller holds the lock.
func (r *run) snapshot(now time.Time) Progress {
	p := Progress{
		Phase: r.phase, Files: r.files, Skipped: r.skipped, Failed: r.failed, FilesTotal: r.filesTotal,
		Bytes: r.bytes, BytesTotal: r.bytesTotal, Elapsed: now.Sub(r.started), Current: r.current,
	}
	p.Rate = r.tr.rate()
	p.Remaining = remaining(r.bytesTotal-r.bytes, p.Rate)
	return p
}

// report tells the caller how far the run is, at most every reportEvery
// unless forced.
func (r *run) report(force bool) {
	if r.o.OnProgress == nil {
		return
	}
	now := r.clk.now()
	r.repMu.Lock()
	skip := !force && now.Sub(r.lastReport) < reportEvery
	r.repMu.Unlock()
	if skip {
		return
	}
	r.mu.Lock()
	r.seq++
	seq := r.seq
	r.tr.add(now, r.bytes)
	p := r.snapshot(now)
	r.mu.Unlock()
	r.repMu.Lock()
	defer r.repMu.Unlock()
	if seq < r.lastSeq {
		return
	}
	r.lastSeq, r.lastReport = seq, now
	r.o.OnProgress(p)
}

// addBytes counts bytes received.
func (r *run) addBytes(n int64, current string) {
	r.mu.Lock()
	r.bytes += n
	r.current = current
	r.mu.Unlock()
}

// interrupted says where the download stopped and keeps what is on disk.
func (r *run) interrupted(ctx context.Context, err error) error {
	_ = r.sel.save()
	if ctx.Err() != nil {
		err = fault.New(fault.Unavailable, "the download was interrupted")
	}
	r.mu.Lock()
	done := r.files + r.skipped
	r.mu.Unlock()
	return fault.Wrap(fault.KindOf(err), err, fmt.Sprintf("%s; %d files are complete in %s, and running the same download again continues", fault.Message(err), done, r.root))
}

// target is a file's place on disk, or an error when a name the server sent
// could not be a label or an instance id. A "../" in it must never leave the
// directory.
func (r *run) target(f *v1.ArchivedFile) (final string, err error) {
	for _, p := range []string{f.GetPatientLabel(), f.GetStudyLabel(), f.GetSeriesLabel()} {
		if label.Check(p) != nil {
			return "", fault.New(fault.Internal, fmt.Sprintf("the server announced a file under a name that is not a label (%q); nothing was written for it", output.Clean(p)))
		}
	}
	id := f.GetInstanceId()
	if label.Check(id) != nil || len(id) > 64 {
		return "", fault.New(fault.Internal, fmt.Sprintf("the server announced a file with an id that is not one (%q); nothing was written for it", output.Clean(id)))
	}
	if f.GetLength() < 0 || len(f.GetSha256()) != 64 {
		return "", fault.New(fault.Internal, "the server announced a file with no usable length or SHA-256: "+output.Clean(id))
	}
	if r.media {
		// The files of a file-set are named by File IDs, which the selection
		// keeps so a rerun puts each where the first run did (PS3.10 8.2).
		return filepath.Join(r.root, filepath.FromSlash(r.sel.fileID(parts(f)))), nil
	}
	return filepath.Join(r.root, f.GetPatientLabel(), f.GetStudyLabel(), f.GetSeriesLabel(), id+".dcm"), nil
}

// rel is a file's path under the download's file directory, with slashes,
// the form the selection file records.
func (r *run) rel(final string) string {
	p, err := filepath.Rel(r.root, final)
	if err != nil {
		return filepath.ToSlash(final)
	}
	return filepath.ToSlash(p)
}

// whole records a file as fetched, checked and in place.
func (r *run) whole(final string, f *v1.ArchivedFile) {
	st, _ := os.Stat(final)
	r.sel.record(r.rel(final), f.GetSha256(), f.GetLength(), st, r.seriesOf(f))
	r.mu.Lock()
	r.files++
	r.current = final
	r.mu.Unlock()
}

// passed records a file that was already whole and not fetched.
func (r *run) passed(final string, f *v1.ArchivedFile, st os.FileInfo) {
	r.sel.record(r.rel(final), f.GetSha256(), f.GetLength(), st, r.seriesOf(f))
	r.mu.Lock()
	r.skipped++
	r.current = final
	r.mu.Unlock()
}

// bag writes the bag's tag files from what the selection records.
func (r *run) bag() error {
	var files []BagFile
	for _, e := range r.sel.entries() {
		sum, n := e.stored()
		files = append(files, BagFile{Path: bagPayloadDir + "/" + e.Path, SHA256: sum, Bytes: n})
	}
	if r.index != nil {
		files = append(files, *r.index)
	}
	return writeBag(filepath.Dir(r.root), files, bagInfo{date: r.clk.now(), description: "DICOM files of tenant " + r.tenant + " from a nopacs archive, each checked against the SHA-256 the archive announced"})
}

// newID makes the id of a download: "dl-" and 12 random hexadecimal digits.
func newID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "dl-" + hex.EncodeToString(b[:])
}
