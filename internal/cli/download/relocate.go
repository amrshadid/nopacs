// SPDX-License-Identifier: Apache-2.0

package download

import (
	"os"
	"path"
	"path/filepath"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// seriesPlace is the key of a series by its labels, as the stream names them.
func seriesPlace(patient, study, series string) string {
	return patient + "/" + study + "/" + series
}

// noteSeries remembers the archive's stable id of the series a marker of the
// stream names. The id survives a relabel and a move, which the labels do
// not, so a later run knows the series it is told of again.
func (r *run) noteSeries(m *v1.SeriesMarker) {
	if m.GetSeriesId() == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seriesIDs == nil {
		r.seriesIDs = map[string]string{}
	}
	r.seriesIDs[seriesPlace(m.GetPatientLabel(), m.GetStudyLabel(), m.GetSeriesLabel())] = m.GetSeriesId()
}

// seriesOf returns the stable id of the series that holds f, "" when no marker
// has named it.
func (r *run) seriesOf(f *v1.ArchivedFile) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seriesIDs[seriesPlace(f.GetPatientLabel(), f.GetStudyLabel(), f.GetSeriesLabel())]
}

// relocate moves, on disk and in the selection file, the files an earlier run
// fetched of a series that has been relabeled since, to the place the series'
// labels now give them. Without it a relabeled series is a set of files the
// run has never seen: each is fetched again and the old ones are left behind
// under a name the archive no longer has. A file moves only when the old
// copy is the one recorded as whole, its place is under the download's own
// directory, and nothing is at the new place; any other is left for the run
// to fetch as it does a new file. The layouts that name files by File ID keep
// their names, which do not depend on the labels' spelling.
func (r *run) relocate(files []*v1.ArchivedFile) {
	if r.media {
		return
	}
	noted := map[string]bool{}
	for _, f := range files {
		id := r.seriesOf(f)
		if id == "" {
			continue
		}
		final, err := r.target(f)
		if err != nil {
			continue
		}
		rel := r.rel(final)
		old, ok := r.sel.priorPath(id, path.Base(rel), rel)
		if !ok || !filepath.IsLocal(filepath.FromSlash(old)) {
			continue
		}
		from := filepath.Join(r.root, filepath.FromSlash(old))
		if st, err := os.Lstat(from); err != nil || !st.Mode().IsRegular() {
			continue
		}
		if _, err := os.Lstat(final); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(final), 0o700); err != nil {
			continue
		}
		if err := os.Rename(from, final); err != nil {
			continue
		}
		r.sel.moved(old, rel)
		// The old series' folder goes when it is empty; a folder with
		// anything else in it stays.
		_ = os.Remove(filepath.Dir(from))
		r.mu.Lock()
		r.renamed++
		r.mu.Unlock()
		if place := path.Dir(old); !noted[place] {
			noted[place] = true
			r.note("relabeled since an earlier run, moved on disk and not fetched again: " + output.Clean(place) + " is now " + output.Clean(path.Dir(rel)))
		}
	}
}

// priorPath returns where the selection file records the file named base of
// the series with stable id seriesID, when that is not now: the place the
// file had before its series was relabeled.
func (s *selection) priorPath(seriesID, base, now string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A file recorded where it belongs has not moved; the index of every
	// recorded file is built only for the first one that is not.
	if _, ok := s.files[now]; ok {
		return "", false
	}
	if s.byID == nil {
		s.byID = map[string]map[string]string{}
		for p, e := range s.files {
			if e.SeriesID != "" {
				s.indexLocked(e.SeriesID, p)
			}
		}
	}
	old, ok := s.byID[seriesID][base]
	if !ok || old == now {
		return "", false
	}
	return old, true
}

// indexLocked adds the file at p of series id to the index; the caller holds
// the lock.
func (s *selection) indexLocked(id, p string) {
	m := s.byID[id]
	if m == nil {
		m = map[string]string{}
		s.byID[id] = m
	}
	m[path.Base(p)] = p
}

// moved records that the file recorded at from now lies at to.
func (s *selection) moved(from, to string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.files[from]
	if !ok {
		return
	}
	delete(s.files, from)
	e.Path = to
	s.files[to] = e
	s.dirty = true
	if s.byID != nil && e.SeriesID != "" {
		s.indexLocked(e.SeriesID, to)
	}
}
