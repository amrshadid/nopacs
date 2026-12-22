// SPDX-License-Identifier: Apache-2.0

package download

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/client"
)

// SelectionFormat is the value of "format" in a selection file. A file that
// names another is never read, so a later layout cannot be mistaken for
// this one.
const SelectionFormat = "nopacs-download-selection/1"

// maxSelectionBytes bounds a selection file that is read, so a damaged or
// planted file cannot take the memory of the machine.
const maxSelectionBytes = 1 << 30

// selectionDoc is the JSON a selection file holds.
type selectionDoc struct {
	Format string `json:"format"`
	Tenant string `json:"tenant"`
	// Layout is "" for the plain layout, "bagit", "media" or "bagit,media".
	Layout string `json:"layout,omitempty"`
	// Refs are the references the set was chosen by, as
	// patient[/study[/series[/instance]]].
	Refs []string `json:"refs"`
	// Exclude are the references taken out of the set, written as Refs.
	Exclude []string `json:"exclude,omitempty"`
	// Search is the search a frozen set was made by, and Frozen the files that
	// search found when it ran, each with the length and SHA-256 the archive
	// announced. Both are absent from a set chosen by references.
	Search *SearchRecord `json:"search,omitempty"`
	Frozen []FrozenFile  `json:"frozen,omitempty"`
	// Media gives each instance of a file-set its File ID, kept so a run
	// continued after the catalog changed names every file as the first did.
	Media []mediaEntry `json:"media,omitempty"`
	// DownloadID is the id the download's reads carry, kept so a run
	// continued from this file carries the same one.
	DownloadID string `json:"downloadId,omitempty"`
	// Files are the files known to be whole and checked, in path order.
	Files []selFile `json:"files"`
}

// SearchRecord is the search a frozen set was made by: what a later run
// compares a search with, so a selection file never mixes the files of two
// searches.
type SearchRecord struct {
	// Level is "patient", "study", "series" or "instance", the level the search listed.
	Level string `json:"level"`
	// Condition is the search condition as the person wrote it.
	Condition string `json:"condition"`
	// At is when the set was frozen, in UTC.
	At time.Time `json:"at"`
}

// FrozenFile is one file of a frozen set: its place, as
// patient/study/series/instance, and the length and SHA-256 the archive
// announced when the set was frozen.
type FrozenFile struct {
	// Ref is the file's reference, four labels joined by slashes.
	Ref string `json:"ref"`
	// Bytes and SHA256 are the announced length and checksum.
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	// SeriesID is the archive's stable id of the file's series, which a
	// relabel and a move keep: a later run that finds the series under other
	// labels moves the files already fetched instead of fetching them again.
	// Empty when the archive did not say.
	SeriesID string `json:"seriesId,omitempty"`
}

// selFile records one file that was whole and matched what the server
// announced.
type selFile struct {
	// Path is the file's path under the download's file directory, with
	// slashes.
	Path string `json:"path"`
	// Bytes and SHA256 are the length and checksum the server announced and
	// the file matched.
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	// SeriesID is the archive's stable id of the file's series (FrozenFile).
	SeriesID string `json:"seriesId,omitempty"`
	// ModTime is the file's modification time when it was recorded, in UTC;
	// a file whose size and time are as recorded is taken as unchanged
	// without being read again.
	ModTime string `json:"modTime,omitempty"`
	// LocalBytes and LocalSHA256, when set, are the length and checksum of
	// the copy on disk, which is not the archived bytes: the server converted
	// it to Explicit VR Little Endian for a file-set. Bytes and SHA256 stay
	// what the archive announced, so the record still says which version of
	// the instance the copy is of.
	LocalBytes  int64  `json:"localBytes,omitempty"`
	LocalSHA256 string `json:"localSha256,omitempty"`
}

// stored returns the length and checksum of what is on disk for e: the copy
// the server converted when there is one, the archived bytes otherwise.
func (e selFile) stored() (string, int64) {
	if e.LocalBytes > 0 {
		return e.LocalSHA256, e.LocalBytes
	}
	return e.SHA256, e.Bytes
}

// selection is the record of what a download has finished. It is kept in
// memory for every download, because the BagIt manifest is written from it,
// and saved to a file only when the caller names one.
type selection struct {
	path     string
	tenant   string
	layout   string
	refs     []string
	excludes []string
	// search and frozen are the frozen set the file holds, when it holds one.
	search *SearchRecord
	frozen []FrozenFile
	// media numbers the files of a file-set; nil for any other layout.
	media *mediaIDs
	// id is the download's id, kept in the file.
	id string

	mu    sync.Mutex
	files map[string]selFile
	// byID indexes the recorded files by their series' stable id and name, to
	// find where a relabeled series' files were; built when first asked.
	byID  map[string]map[string]string
	dirty bool
	// lastSave and lastCost pace the saves: a set of a million files makes a
	// large file, so the next save waits at least twenty times as long as
	// the last one took.
	lastSave time.Time
	lastCost time.Duration
}

// saveEvery is the least time between two saves while a download runs.
const saveEvery = 5 * time.Second

// loadSelection reads the selection file at path, or starts an empty one when
// path names no file yet. A file of another tenant or layout, or one that is
// not a selection file, is an error, never replaced: the person decides.
func loadSelection(path, tenant, layout string, refs, excludes []string) (*selection, error) {
	s := &selection{path: path, tenant: tenant, layout: layout, refs: refs, excludes: excludes, files: map[string]selFile{}}
	if _, media, _ := layoutOf(layout); media {
		s.media = newMediaIDs()
	}
	if path == "" {
		return s, nil
	}
	f, err := os.Open(path) // #nosec G304 -- the path the person named with --selection
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read the selection file %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	var doc selectionDoc
	dec := json.NewDecoder(io.LimitReader(f, maxSelectionBytes))
	if err := dec.Decode(&doc); err != nil || doc.Format != SelectionFormat {
		return nil, fmt.Errorf("%s is not a selection file this program wrote (format %q): move it away, or name another with --selection", path, SelectionFormat)
	}
	if doc.Tenant != tenant || doc.Layout != layout {
		return nil, fmt.Errorf("the selection file %s was made for tenant %q with layout %q, not tenant %q with layout %q: name another with --selection", path, doc.Tenant, doc.Layout, tenant, layout)
	}
	for _, e := range doc.Files {
		s.files[e.Path] = e
	}
	s.search, s.frozen = doc.Search, doc.Frozen
	// An id the server would ignore is dropped, and a new one made.
	if client.ValidDownloadID(doc.DownloadID) {
		s.id = doc.DownloadID
	}
	if s.media != nil {
		if err := restoreMediaIDs(s.media, doc.Media); err != nil {
			return nil, fmt.Errorf("%s: %w: move it away, or name another with --selection", path, err)
		}
	}
	// A set chosen otherwise than the file says is written back at the next
	// save, so the file always names the set its files belong to.
	if !slices.Equal(doc.Refs, refs) || !slices.Equal(doc.Exclude, excludes) {
		s.dirty = true
	}
	return s, nil
}

// Saved is the set a selection file was made for.
type Saved struct {
	// Tenant and Layout are the tenant's name and the layout.
	Tenant, Layout string
	// Refs and Excludes are the references and the exclusions.
	Refs, Excludes [][]string
	// Search and Frozen are the search and the files it found when the set
	// was frozen; both are empty for a set chosen by references.
	Search *SearchRecord
	Frozen []FrozenFile
}

// SelectionRefs reads the set a selection file was made for, so the same
// download can be resumed by naming the file alone. It returns found false,
// and no error, when there is no such file.
func SelectionRefs(path string) (saved Saved, found bool, err error) {
	f, err := os.Open(path) // #nosec G304 -- the path the person named with --selection
	if errors.Is(err, fs.ErrNotExist) {
		return Saved{}, false, nil
	}
	if err != nil {
		return Saved{}, false, fmt.Errorf("cannot read the selection file %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	var doc selectionDoc
	if err := json.NewDecoder(io.LimitReader(f, maxSelectionBytes)).Decode(&doc); err != nil || doc.Format != SelectionFormat {
		return Saved{}, false, fmt.Errorf("%s is not a selection file this program wrote (format %q): move it away, or name another with --selection", path, SelectionFormat)
	}
	saved = Saved{Tenant: doc.Tenant, Layout: doc.Layout, Search: doc.Search, Frozen: doc.Frozen}
	for _, list := range []struct {
		texts []string
		out   *[][]string
	}{{doc.Refs, &saved.Refs}, {doc.Exclude, &saved.Excludes}} {
		for _, text := range list.texts {
			ref, err := ParseRef(text)
			if err != nil {
				return Saved{}, false, fmt.Errorf("the selection file %s holds a reference that is not one: %w", path, err)
			}
			*list.out = append(*list.out, ref)
		}
	}
	return saved, true, nil
}

// vouches says whether the selection file already knows rel as whole and the
// announced one, and the file on disk is as recorded: the same size, and the
// same modification time. Anything else sends the file to be read and checked.
func (s *selection) vouches(rel, sha string, length int64, st fs.FileInfo) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.files[rel]
	_, stored := e.stored()
	return ok && e.SHA256 == sha && e.Bytes == length && st.Size() == stored && e.ModTime != "" && e.ModTime == stamp(st)
}

// records says whether rel is recorded as whole with the checksum sha.
func (s *selection) records(rel, sha string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.files[rel]
	return ok && e.SHA256 == sha
}

// localSum returns the checksum recorded for the converted copy on disk of the
// archived file with checksum sha, and "" when the file is not one.
func (s *selection) localSum(rel, sha string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.files[rel]; ok && e.SHA256 == sha && e.LocalBytes > 0 {
		return e.LocalSHA256
	}
	return ""
}

// storedSize returns how long the file at rel is on disk when the selection
// file records it as a converted copy of the archived file with checksum sha,
// and length otherwise.
func (s *selection) storedSize(rel, sha string, length int64) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.files[rel]; ok && e.SHA256 == sha && e.LocalBytes > 0 {
		return e.LocalBytes
	}
	return length
}

// recordLocal notes that the file at rel, recorded as whole, was replaced by
// a copy of bytes bytes and checksum sha that the server converted.
func (s *selection) recordLocal(rel string, bytes int64, sha string, st fs.FileInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.files[rel]
	if !ok {
		return
	}
	e.LocalBytes, e.LocalSHA256 = bytes, sha
	if st != nil {
		e.ModTime = stamp(st)
	}
	s.files[rel] = e
	s.dirty = true
}

// fileID returns the File ID of the instance ref, in a file-set, giving it
// one when it has none.
func (s *selection) fileID(ref [4]string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, fresh := s.media.Assign(ref)
	if fresh {
		s.dirty = true
	}
	return id
}

// stamp is a file's modification time as recorded.
func stamp(st fs.FileInfo) string { return st.ModTime().UTC().Format(time.RFC3339Nano) }

// record notes that rel is whole and matched what the server announced.
func (s *selection) record(rel, sha string, length int64, st fs.FileInfo, seriesID string) {
	e := selFile{Path: rel, Bytes: length, SHA256: sha, SeriesID: seriesID}
	if st != nil {
		e.ModTime = stamp(st)
	}
	s.mu.Lock()
	if old, ok := s.files[rel]; ok && e.SeriesID == "" {
		e.SeriesID = old.SeriesID
	}
	if old, ok := s.files[rel]; ok && st != nil && old.SHA256 == sha && old.LocalBytes > 0 && st.Size() == old.LocalBytes {
		// The copy the server converted is still what is on disk.
		e.LocalBytes, e.LocalSHA256 = old.LocalBytes, old.LocalSHA256
	}
	if old, ok := s.files[rel]; !ok || old != e {
		s.files[rel] = e
		s.dirty = true
	}
	s.mu.Unlock()
}

// prune forgets every file that is not in keep: the files of an earlier
// choice that the set no longer holds. It returns their paths in order; the
// files themselves stay on disk.
func (s *selection) prune(keep map[string]bool) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var gone []string
	for p := range s.files {
		if !keep[p] {
			delete(s.files, p)
			s.dirty = true
			gone = append(gone, p)
		}
	}
	sort.Strings(gone)
	return gone
}

// freeze replaces the frozen set with the one a search just found, so the
// next save writes it.
func (s *selection) freeze(search SearchRecord, files []FrozenFile) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.search, s.frozen, s.dirty = &search, files, true
}

// forget drops rel, so a file that failed in this run is not claimed as whole
// by a record an earlier run made of it.
func (s *selection) forget(rel string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.files[rel]; ok {
		delete(s.files, rel)
		s.dirty = true
	}
}

// entries returns the recorded files in path order.
func (s *selection) entries() []selFile {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]selFile, 0, len(s.files))
	for _, e := range s.files {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// saveIfDue saves when something changed and enough time has passed.
func (s *selection) saveIfDue(now time.Time) error {
	s.mu.Lock()
	due := s.dirty && now.Sub(s.lastSave) >= max(saveEvery, 20*s.lastCost)
	s.mu.Unlock()
	if !due {
		return nil
	}
	return s.save()
}

// save writes the selection file when there is one to write and something
// changed since the last save. The new content is written to a file beside it
// and renamed over it, so a stop in the middle leaves the old file or the new
// one, never half of either.
func (s *selection) save() error {
	if s.path == "" {
		return nil
	}
	s.mu.Lock()
	if !s.dirty {
		s.mu.Unlock()
		return nil
	}
	s.dirty = false
	s.mu.Unlock()
	began := time.Now()
	doc := selectionDoc{Format: SelectionFormat, Tenant: s.tenant, Layout: s.layout, Refs: s.refs, Exclude: s.excludes, Search: s.search, Frozen: s.frozen, DownloadID: s.id, Files: s.entries()}
	if s.media != nil {
		s.mu.Lock()
		doc.Media = s.media.List()
		s.mu.Unlock()
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	if err := enc.Encode(&doc); err != nil {
		return fmt.Errorf("cannot write the selection file: %w", err)
	}
	if err := writeAtomic(s.path, buf.Bytes()); err != nil {
		s.mu.Lock()
		s.dirty = true
		s.mu.Unlock()
		return fmt.Errorf("cannot write the selection file %s: %w", s.path, err)
	}
	s.mu.Lock()
	s.lastSave, s.lastCost = time.Now(), time.Since(began)
	s.mu.Unlock()
	return nil
}

// writeAtomic replaces the file at path with data so that a reader, or a
// crash, sees the whole old file or the whole new one: the data is written
// and flushed to a temporary file in the same directory, which is then
// renamed over the target.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// refText writes a reference as patient[/study[/series[/instance]]].
func refText(ref []string) string { return strings.Join(ref, "/") }

// refTexts writes each reference as refText does.
func refTexts(refs [][]string) []string {
	out := make([]string, len(refs))
	for i, ref := range refs {
		out[i] = refText(ref)
	}
	return out
}
