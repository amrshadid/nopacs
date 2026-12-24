// SPDX-License-Identifier: Apache-2.0

package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

const (
	// laneFiles and laneBytes cut a long run of files still to fetch into
	// pieces that separate streams can take: a series of ten thousand
	// instances is no longer one stream. A piece ends at the first bound
	// reached.
	laneFiles = 256
	laneBytes = 256 << 20

	// listAttempts is how many times in a row the listing of one reference
	// is begun again after the server stopped answering.
	listAttempts = 3
)

// listing is one listing a download asks for: a reference of one to three
// labels, or a series and the instances of it that references name, so a
// thousand instances of one series are one listing, not a thousand.
type listing struct {
	ref       []string
	instances map[string]bool
	order     []string
}

// listings groups the references into what is listed: each reference of a
// patient, study or series as it is, and the instances named of one series
// together, in the order they are first named.
func listings(refs [][]string) []*listing {
	var out []*listing
	bySeries := map[string]*listing{}
	for _, ref := range refs {
		if len(ref) < 4 {
			out = append(out, &listing{ref: ref})
			continue
		}
		key := refText(ref[:3])
		l := bySeries[key]
		if l == nil {
			l = &listing{ref: ref[:3], instances: map[string]bool{}}
			bySeries[key] = l
			out = append(out, l)
		}
		if !l.instances[ref[3]] {
			l.instances[ref[3]] = true
			l.order = append(l.order, ref[3])
		}
	}
	return out
}

// list asks the archive, with announcements only (no file bytes), what each
// reference holds, takes out what an exclusion names, drops what is already
// whole on disk, and cuts the rest into lanes: runs of consecutive files of
// one series that one stream will fetch. A set is what the archive held when
// the listing ran; a file archived later is fetched by the next run.
func (r *run) list(ctx context.Context, refs [][]string) ([]*lane, error) {
	seen := map[string]bool{}
	var lanes []*lane
	for _, l := range listings(refs) {
		files, err := r.announce(ctx, l.ref, "")
		if err != nil && r.frozen != nil && l.instances != nil && fault.KindOf(err) == fault.NotFound {
			// The series is not under the labels the set was frozen with. It
			// may have been relabeled or moved, which its stable id survives.
			if id := r.frozenSeries[refText(l.ref)]; id != "" {
				files, err = r.announce(ctx, l.ref, id)
			}
		}
		if err != nil {
			if r.frozen != nil && l.instances != nil && fault.KindOf(err) == fault.NotFound {
				// The whole series is gone.
				for _, id := range l.order {
					r.gone(l.ref, id)
				}
				continue
			}
			return nil, err
		}
		r.relocate(files)
		if l.instances != nil {
			held := map[string]bool{}
			for _, f := range files {
				held[f.GetInstanceId()] = true
				if want, ok := r.frozen[refText(append(append([]string(nil), l.ref...), f.GetInstanceId()))]; ok && want != f.GetSha256() {
					// A file already fetched as it is now is recorded as whole
					// with the announced checksum: the run that fetched it
					// named it, and a later run does not name it again.
					if !r.fetchedAsChanged(f) {
						r.note("changed since the set was frozen: " + output.Clean(refText(l.ref)+"/"+f.GetInstanceId()) + "; fetched as it is now")
						r.mu.Lock()
						r.changed++
						r.mu.Unlock()
					}
				}
			}
			for _, id := range l.order {
				if held[id] {
					continue
				}
				if r.frozen == nil {
					return nil, fault.New(fault.NotFound, fmt.Sprintf("the series %s holds no instance %s", output.Clean(refText(l.ref)), output.Clean(id)))
				}
				r.gone(l.ref, id)
			}
		}
		more, err := r.cut(files, seen, l.instances)
		if err != nil {
			return nil, err
		}
		lanes = append(lanes, more...)
	}
	// A frozen set being resumed is the set: what the archive no longer holds
	// stays recorded as whole on disk, so a later refresh can name it.
	if r.frozen == nil {
		if gone := r.sel.prune(seen); r.o.Refresh {
			r.noLonger = gone
		}
	}
	return lanes, nil
}

// gone records that a file of the frozen set is no longer in the archive
// under its place: deleted, or its series relabeled or moved. It is named
// and the rest of the set goes on.
func (r *run) gone(series []string, id string) {
	name := refText(series) + "/" + id
	r.note("removed since the set was frozen: " + output.Clean(name) + " (deleted, or its series relabeled or moved; --refresh searches again)")
	r.mu.Lock()
	r.removed = append(r.removed, name)
	r.mu.Unlock()
}

// note tells the caller of a change in the set, in a sentence that names it.
func (r *run) note(message string) {
	if r.o.OnNote == nil {
		return
	}
	r.repMu.Lock()
	defer r.repMu.Unlock()
	r.o.OnNote(message)
}

// announce returns the announcements of a reference, in the stream's order.
// A server that stops answering is asked again; one that refuses is waited
// for as a stream is.
// seriesID, when not empty, names the series by its stable id in place of the
// labels of ref.
func (r *run) announce(ctx context.Context, ref []string, seriesID string) ([]*v1.ArchivedFile, error) {
	refusals, stalls := 0, 0
	var since time.Time
	for {
		files, err := r.announceOnce(ctx, ref, seriesID)
		if err == nil {
			return files, nil
		}
		if ctx.Err() != nil {
			return nil, err
		}
		if rf, ok := refusalOf(err); ok {
			if refusals == 0 {
				since = r.clk.now()
			}
			refusals++
			if r.clk.now().Sub(since) > refusalPatience {
				return nil, err
			}
			if e := r.throttled(ctx, backoff(refusals, rf.after)); e != nil {
				return nil, e
			}
			continue
		}
		if fault.KindOf(err) != fault.Unavailable {
			return nil, err
		}
		stalls++
		if stalls >= listAttempts {
			return nil, err
		}
		if e := r.clk.sleep(ctx, time.Duration(stalls)*250*time.Millisecond); e != nil {
			return nil, e
		}
	}
}

// announceOnce reads one reference's announcements from one stream.
func (r *run) announceOnce(ctx context.Context, ref []string, seriesID string) ([]*v1.ArchivedFile, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req := &v1.ReadFilesRequest{Tenant: r.tenant, PatientLabel: ref[0], AnnounceOnly: true}
	if len(ref) > 1 {
		req.StudyLabel = ref[1]
	}
	if len(ref) > 2 {
		req.SeriesLabel = ref[2]
	}
	if seriesID != "" {
		req = &v1.ReadFilesRequest{Tenant: r.tenant, Id: seriesID, AnnounceOnly: true}
	}
	st, err := r.c.Data.ReadFiles(ctx, req)
	if err != nil {
		return nil, r.c.StreamError(ctx, "download", err)
	}
	defer func() { _ = st.Close() }()
	var files []*v1.ArchivedFile
	for {
		m, err := st.Receive()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, r.c.StreamError(ctx, "download", err)
		}
		if f := m.GetFile(); f != nil {
			files = append(files, f)
		}
		if s := m.GetSeries(); s != nil {
			r.noteSeries(s)
		}
	}
}

// cut turns the announcements of one listing into lanes, counting every file
// of the set and skipping the files already whole and those an exclusion
// takes out. seen holds the files of the listings before, so a file two
// references name is fetched once. instances, when not nil, are the only
// instances of the listing the set holds. A file left out ends the lane in
// hand, so every lane stays a run of consecutive files.
func (r *run) cut(files []*v1.ArchivedFile, seen map[string]bool, instances map[string]bool) ([]*lane, error) {
	var lanes []*lane
	var cur []*v1.ArchivedFile
	var start, prev *v1.ArchivedFile
	var curBytes int64
	flush := func() {
		if len(cur) == 0 {
			return
		}
		l := &lane{r: r, files: cur, tried: map[string]bool{}}
		if start != nil {
			l.pos = position(start)
		}
		lanes = append(lanes, l)
		cur, curBytes = nil, 0
	}
	for _, f := range files {
		// A lane is one series: a change of series ends the run in hand.
		if prev != nil && (prev.GetStudyLabel() != f.GetStudyLabel() || prev.GetSeriesLabel() != f.GetSeriesLabel()) {
			flush()
			prev = nil
		}
		if instances != nil && !instances[f.GetInstanceId()] {
			flush()
			prev = f
			continue
		}
		final, err := r.target(f)
		if err != nil {
			return nil, err
		}
		rel := r.rel(final)
		r.mu.Lock()
		out := !seen[rel] && r.count.takenOut(f, rel)
		r.mu.Unlock()
		if seen[rel] || out {
			flush()
			prev = f
			continue
		}
		seen[rel] = true
		if r.freezing {
			if len(r.frozenList) >= r.maxFrozen {
				return nil, fault.Wrap(fault.Invalid, ErrTooManyFrozen, fmt.Sprintf("the search finds more than %d files, the most one frozen set holds; nothing was fetched: narrow the condition, or search at a higher level", r.maxFrozen))
			}
			r.frozenList = append(r.frozenList, FrozenFile{Ref: refText(parts4(f)), Bytes: f.GetLength(), SHA256: f.GetSha256(), SeriesID: r.seriesOf(f)})
		}
		r.mu.Lock()
		r.filesTotal++
		r.count.add(f)
		r.mu.Unlock()
		if r.alreadyWhole(final, f) {
			flush()
			prev = f
			continue
		}
		if len(cur) == 0 {
			start = prev
		}
		cur = append(cur, f)
		curBytes += f.GetLength()
		r.mu.Lock()
		r.bytesTotal += f.GetLength()
		r.mu.Unlock()
		prev = f
		if len(cur) >= laneFiles || curBytes >= laneBytes {
			flush()
		}
	}
	flush()
	r.report(false)
	return lanes, nil
}

// alreadyWhole says whether the file is on disk, whole and the announced one,
// and counts it as skipped when it is. The selection file's record, with the
// file's size and time as recorded, answers without reading the file; without
// it the file is read and hashed.
func (r *run) alreadyWhole(final string, f *v1.ArchivedFile) bool {
	st, err := os.Stat(final)
	if err != nil || !st.Mode().IsRegular() || st.Size() != r.sel.storedSize(r.rel(final), f.GetSha256(), f.GetLength()) {
		return false
	}
	if !r.sel.vouches(r.rel(final), f.GetSha256(), f.GetLength(), st) {
		// A converted copy is checked against the checksum recorded for it,
		// not the announced one, which it no longer has: a copy whose time
		// changed only is kept, one whose bytes changed is fetched again.
		if local := r.sel.localSum(r.rel(final), f.GetSha256()); local != "" {
			h := sha256.New()
			if _, err := hashFile(final, h); err != nil || hex.EncodeToString(h.Sum(nil)) != local {
				return false
			}
		} else if !complete(final, f) {
			return false
		}
	}
	r.passed(final, f, st)
	r.mu.Lock()
	r.count.whole(f)
	r.mu.Unlock()
	return true
}

// parts4 is the four names of an announced file as a reference.
func parts4(f *v1.ArchivedFile) []string {
	p := parts(f)
	return p[:]
}

// position is the place of an announced file in the stream's order.
func position(f *v1.ArchivedFile) *v1.ReadPosition {
	return &v1.ReadPosition{StudyLabel: f.GetStudyLabel(), SeriesLabel: f.GetSeriesLabel(), InstanceId: f.GetInstanceId()}
}

// complete says whether a file already on disk is the announced one: the
// same length and the same SHA-256.
func complete(path string, f *v1.ArchivedFile) bool {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() != f.GetLength() {
		return false
	}
	h := sha256.New()
	if _, err := hashFile(path, h); err != nil {
		return false
	}
	return hex.EncodeToString(h.Sum(nil)) == f.GetSha256()
}

// fetchedAsChanged says whether the selection file records f as whole with the
// checksum the archive announces now: a file of a frozen set that an earlier
// run fetched as it had become.
func (r *run) fetchedAsChanged(f *v1.ArchivedFile) bool {
	final, err := r.target(f)
	if err != nil {
		return false
	}
	return r.sel.records(r.rel(final), f.GetSha256())
}
