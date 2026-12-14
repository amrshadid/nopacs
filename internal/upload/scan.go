// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
)

// MaxFiles bounds the files one scan looks at, skipped ones included: a
// path that names a whole disk by mistake stops with a clear error instead
// of holding a list of millions in memory. An upload of more is several
// uploads, one folder at a time.
const MaxFiles = 500000

// minPart10 is the shortest a DICOM Part 10 file can be: the 128-byte
// preamble and the "DICM" prefix (PS3.10 7.1), before any element.
const minPart10 = 132

// The attributes the scan reads besides the four UIDs that place a file
// (PS3.6 Table 6-1): Study Description, shown in the plan, and the
// Directory Record Sequence, which only a DICOMDIR holds (PS3.3 F.3.2.2).
var (
	tagStudyDescription = naming.NewTag(0x0008, 0x1030)
	tagDirectoryRecords = naming.NewTag(0x0004, 0x1220)
)

// SkipReason says why the scan left a file out. Its values are fixed words
// a script may branch on.
type SkipReason string

// The reasons a file is skipped.
const (
	// SkipEmpty is a file of no bytes.
	SkipEmpty SkipReason = "empty"
	// SkipNotDICOM is a file that does not start as a DICOM Part 10 file
	// (PS3.10 7.1), or ends inside an element: a text file, a picture, a
	// file cut short, a data set written without its preamble.
	SkipNotDICOM SkipReason = "not_dicom"
	// SkipUnreadable is a file this machine could not open or read.
	SkipUnreadable SkipReason = "unreadable"
	// SkipHeaderTooLarge is a file whose elements before its pixel data are
	// past the bound the reception pipeline reads a header within.
	SkipHeaderTooLarge SkipReason = "header_too_large"
	// SkipDICOMDIR is a media directory (PS3.10 8.6), which indexes files
	// and holds no image of its own: the files it names are uploaded when
	// they are in the paths.
	SkipDICOMDIR SkipReason = "dicomdir"
	// SkipMissingUID is a file without a SOP Instance UID or a Study
	// Instance UID, which the archive places every file by.
	SkipMissingUID SkipReason = "missing_uid"
	// SkipBadUID is a file whose placing UID is not a valid UID (PS3.5
	// 9.1), which the server would hold in quarantine.
	SkipBadUID SkipReason = "bad_uid"
	// SkipTooLarge is a file larger than the receiver's file bound, which
	// the receiver would not keep.
	SkipTooLarge SkipReason = "too_large"
	// SkipLink is a symbolic link inside a folder, which the scan does not
	// follow, so a link cannot lead it out of the folder or round a loop.
	SkipLink SkipReason = "link"
	// SkipNotRegular is a device, a pipe or a socket.
	SkipNotRegular SkipReason = "not_regular"
	// SkipRepeated is a second copy of a file the upload already holds:
	// the same SOP Instance UID and the same bytes. It is sent once.
	SkipRepeated SkipReason = "repeated"
	// SkipConflicting is a file with the SOP Instance UID of another file
	// of the upload and other bytes: only the first is sent, since the
	// archive keeps one file per instance and would hold the second in
	// quarantine.
	SkipConflicting SkipReason = "conflicting"
	// SkipMissingFile is a file a DICOMDIR record names that the disc does
	// not hold.
	SkipMissingFile SkipReason = "missing_file"
	// SkipBadFileID is a DICOMDIR record whose File ID PS3.10 8.5 does not
	// allow, so it names no file.
	SkipBadFileID SkipReason = "bad_file_id"
	// SkipNotInDICOMDIR is a DICOM file of a disc that no record of its
	// DICOMDIR names, left out because only chosen records are uploaded.
	SkipNotInDICOMDIR SkipReason = "not_in_dicomdir"
)

// Words says the reason in plain words, for a person.
func (r SkipReason) Words() string {
	switch r {
	case SkipEmpty:
		return "empty file"
	case SkipNotDICOM:
		return "not a DICOM file"
	case SkipUnreadable:
		return "could not be read"
	case SkipHeaderTooLarge:
		return "header too large to read"
	case SkipDICOMDIR:
		return "a DICOMDIR (an index, not an image)"
	case SkipMissingUID:
		return "no SOP Instance UID or Study Instance UID"
	case SkipBadUID:
		return "a UID that is not valid"
	case SkipTooLarge:
		return "larger than the receiver takes"
	case SkipLink:
		return "a symbolic link (not followed)"
	case SkipNotRegular:
		return "not a regular file"
	case SkipRepeated:
		return "a copy of another file here (sent once)"
	case SkipConflicting:
		return "same instance as another file here, other bytes"
	case SkipMissingFile:
		return "named by the DICOMDIR, not on the disc"
	case SkipBadFileID:
		return "a DICOMDIR record whose File ID is not allowed (PS3.10 8.5)"
	case SkipNotInDICOMDIR:
		return "a DICOM file the DICOMDIR does not name (not selected)"
	}
	return string(r)
}

// File is one DICOM file the upload sends.
type File struct {
	// Path is where it is on this machine. It is never sent.
	Path string `json:"path"`
	// Size is its length in bytes when it was scanned.
	Size int64 `json:"size"`
	// SOPInstanceUID, SOPClassUID and SeriesUID are read from its header;
	// the answer to a request names each instance by its SOP Instance UID.
	SOPInstanceUID string `json:"sopInstanceUid"`
	SOPClassUID    string `json:"sopClassUid,omitempty"`
	SeriesUID      string `json:"seriesInstanceUid"`

	// src is where a file of a disc is reached: through the disc's open
	// folder, never again by its path; nil for a file found by its path.
	src *source
}

// Study is the files of one Study Instance UID, with what the plan shows of
// the study: never a patient's name or ID.
type Study struct {
	// UID is the Study Instance UID the files share, as the files hold it.
	UID string `json:"studyInstanceUid"`
	// Date is the Study Date (0008,0020) of its first file, as written
	// (YYYYMMDD), empty when absent.
	Date string `json:"studyDate,omitempty"`
	// Description is the Study Description (0008,1030) of its first file.
	Description string `json:"description,omitempty"`
	// Modalities are the Modality (0008,0060) values of its files, each once.
	Modalities []string `json:"modalities"`
	// Series counts its Series Instance UIDs.
	Series int `json:"series"`
	// Files are its files, by series, then by path.
	Files []File `json:"files"`
	// Bytes is the sum of the files' sizes.
	Bytes int64 `json:"bytes"`
}

// Skip is a file the scan left out, with why.
type Skip struct {
	Path   string     `json:"path"`
	Reason SkipReason `json:"reason"`
	Size   int64      `json:"size"`
	// Other is the file of the upload a repeated or conflicting file is a
	// copy of.
	Other string `json:"other,omitempty"`
}

// Plan is what a scan found: the studies to send, and the files left out.
type Plan struct {
	Studies []Study `json:"studies"`
	Skipped []Skip  `json:"skipped"`
	// Disc says what the DICOMDIRs among the paths held, set by ScanDiscs
	// when the paths hold one.
	Disc *DiscSummary `json:"disc,omitempty"`
}

// Files counts the files the plan sends.
func (p *Plan) Files() int {
	n := 0
	for _, s := range p.Studies {
		n += len(s.Files)
	}
	return n
}

// Bytes is the sum of the sizes of the files the plan sends.
func (p *Plan) Bytes() int64 {
	var n int64
	for _, s := range p.Studies {
		n += s.Bytes
	}
	return n
}

// SkippedBy counts the skipped files by reason.
func (p *Plan) SkippedBy() map[SkipReason]int {
	out := map[SkipReason]int{}
	for _, s := range p.Skipped {
		out[s.Reason]++
	}
	return out
}

// Clone is a copy of the plan that Fit may change while the plan stays as
// the scan made it: a front-end that lets a person choose another receiver
// fits a copy for each choice.
func (p *Plan) Clone() *Plan {
	c := &Plan{Studies: make([]Study, len(p.Studies)), Skipped: append([]Skip(nil), p.Skipped...), Disc: p.Disc}
	for i, s := range p.Studies {
		s.Files = append([]File(nil), s.Files...)
		s.Modalities = append([]string(nil), s.Modalities...)
		c.Studies[i] = s
	}
	return c
}

// Fit leaves out every file larger than maxFileBytes, the receiver's bound
// on one file (Receiver.max_file_bytes), which the receiver would not
// keep, and drops a study left with no file. A bound of zero or less
// leaves the plan as it is.
func (p *Plan) Fit(maxFileBytes int64) {
	if maxFileBytes <= 0 {
		return
	}
	studies := p.Studies[:0]
	for _, s := range p.Studies {
		files := s.Files[:0]
		s.Bytes = 0
		for _, f := range s.Files {
			if f.Size > maxFileBytes {
				p.Skipped = append(p.Skipped, Skip{Path: f.Path, Reason: SkipTooLarge, Size: f.Size})
				continue
			}
			files = append(files, f)
			s.Bytes += f.Size
		}
		s.Files = files
		if len(files) > 0 {
			studies = append(studies, s)
		}
	}
	p.Studies = studies
	sortSkipped(p.Skipped)
}

// ScanOptions are what a scan may be told.
type ScanOptions struct {
	// OnFile, when set, is told how many files have been looked at, after
	// each, so a front-end can show the scan moving.
	OnFile func(n int)
}

// scanner is one scan in progress.
type scanner struct {
	ctx     context.Context
	opts    ScanOptions
	seen    int
	studies map[string]*Study
	series  map[string]map[string]bool
	byUID   map[string]File
	skipped []Skip
	paths   map[string]bool
}

// Scan walks the paths (files and folders, folders walked whole) and reads
// each file's header, never its pixel data, grouping the DICOM files by
// Study Instance UID. Every other file is listed with its reason. A path
// that does not exist is an error (Invalid), as is a walk past MaxFiles;
// a file that cannot be read is skipped, not an error.
func Scan(ctx context.Context, paths []string, opts ScanOptions) (*Plan, error) {
	if len(paths) == 0 {
		return nil, fault.New(fault.Invalid, "name at least one file or folder to upload")
	}
	s := newScanner(ctx, opts)
	for _, p := range paths {
		if err := s.path(p); err != nil {
			return nil, err
		}
	}
	return s.plan(), nil
}

// newScanner starts a scan.
func newScanner(ctx context.Context, opts ScanOptions) *scanner {
	return &scanner{ctx: ctx, opts: opts, studies: map[string]*Study{}, series: map[string]map[string]bool{},
		byUID: map[string]File{}, paths: map[string]bool{}}
}

// path scans one path the person named: a file, or a folder walked whole.
func (s *scanner) path(p string) error {
	info, err := os.Stat(p)
	if err != nil {
		return fault.Wrap(fault.Invalid, err, fmt.Sprintf("cannot read %s: %s", p, pathError(err)))
	}
	if !info.IsDir() {
		// A file named on its own is read even through a link: the
		// person chose it.
		return s.file(p, info, nil)
	}
	// A folder named through a link is walked from where the link
	// points (WalkDir does not follow a link, even the one it starts
	// at); links inside it are still left out. Each path is shown under
	// the name the person gave.
	root, err := filepath.EvalSymlinks(p)
	if err != nil {
		return fault.Wrap(fault.Invalid, err, fmt.Sprintf("cannot read %s: %s", p, pathError(err)))
	}
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if rel, rerr := filepath.Rel(root, path); rerr == nil {
			path = filepath.Join(p, rel)
		}
		if err != nil {
			if path == filepath.Join(p, ".") {
				return fault.Wrap(fault.Invalid, err, fmt.Sprintf("cannot read %s: %s", p, pathError(err)))
			}
			// A folder inside that cannot be read is one skipped entry,
			// not the end of the upload.
			return s.skip(Skip{Path: path, Reason: SkipUnreadable}, d != nil && d.IsDir())
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return s.skip(Skip{Path: path, Reason: SkipLink}, false)
		}
		info, err := d.Info()
		if err != nil {
			return s.skip(Skip{Path: path, Reason: SkipUnreadable}, false)
		}
		return s.file(path, info, nil)
	})
}

// pathError is why a path could not be read, in words that carry no
// value read from a file.
func pathError(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "no such file or folder"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	}
	return "not readable"
}

// count counts one more file looked at, and stops the walk past MaxFiles or
// when the context ends.
func (s *scanner) count() error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	s.seen++
	if s.seen > MaxFiles {
		return fault.New(fault.Invalid, fmt.Sprintf("the paths hold more than %d files: upload one folder at a time", MaxFiles))
	}
	if s.opts.OnFile != nil {
		s.opts.OnFile(s.seen)
	}
	return nil
}

// skip lists a file left out. A folder that cannot be read is skipped
// whole (fs.SkipDir).
func (s *scanner) skip(k Skip, dir bool) error {
	if err := s.count(); err != nil {
		return err
	}
	s.skipped = append(s.skipped, k)
	if dir {
		return fs.SkipDir
	}
	return nil
}

// file looks at one file: its kind, its header, and where it goes. src is
// where a file of a disc is reached, nil for a file found by its path.
func (s *scanner) file(path string, info fs.FileInfo, src *source) error {
	key := path
	if src != nil {
		// A file reached through an open folder is named by where that
		// folder is, not by the path shown, which is relative to the
		// folder and would resolve against whatever folder this process
		// is in.
		key = filepath.Join(src.root.Name(), src.rel)
	}
	if abs, err := filepath.Abs(key); err == nil {
		// A file named twice, as a file and inside a folder named too, is
		// looked at once.
		if s.paths[abs] {
			return nil
		}
		s.paths[abs] = true
	}
	switch {
	case !info.Mode().IsRegular():
		return s.skip(Skip{Path: path, Reason: SkipNotRegular}, false)
	case info.Size() == 0:
		return s.skip(Skip{Path: path, Reason: SkipEmpty}, false)
	case info.Size() < minPart10:
		return s.skip(Skip{Path: path, Reason: SkipNotDICOM, Size: info.Size()}, false)
	}
	f, reason := readFile(File{Path: path, Size: info.Size(), src: src})
	if reason != "" {
		return s.skip(Skip{Path: path, Reason: reason, Size: info.Size()}, false)
	}
	if err := s.count(); err != nil {
		return err
	}
	if first, ok := s.byUID[f.file.SOPInstanceUID]; ok {
		reason := SkipConflicting
		if same, err := sameBytes(first, f.file); err == nil && same {
			reason = SkipRepeated
		}
		s.skipped = append(s.skipped, Skip{Path: path, Reason: reason, Size: f.file.Size, Other: first.Path})
		return nil
	}
	s.byUID[f.file.SOPInstanceUID] = f.file
	st := s.studies[f.study]
	if st == nil {
		st = &Study{UID: f.study, Date: f.date, Description: f.description}
		s.studies[f.study] = st
		s.series[f.study] = map[string]bool{}
	}
	st.Files = append(st.Files, f.file)
	st.Bytes += f.file.Size
	s.series[f.study][f.file.SeriesUID] = true
	if f.modality != "" && !slices.Contains(st.Modalities, f.modality) {
		st.Modalities = append(st.Modalities, f.modality)
	}
	return nil
}

// scanned is what one file's header said.
type scanned struct {
	file                               File
	study, date, description, modality string
}

// readFile reads the header of the file at f.Path (through f's disc when it
// has one), f.Size bytes long, with the reception pipeline's reader, within
// its bound (header.MaxHeader), and returns where the file goes, or why it
// is skipped.
func readFile(f File) (scanned, SkipReason) {
	path, size := f.Path, f.Size
	fh, err := f.openRead()
	if err != nil {
		return scanned{}, SkipUnreadable
	}
	defer func() { _ = fh.Close() }()
	h, err := header.ReadOutline(fh, size, header.MaxHeader)
	var notDICOM *header.NotDICOMError
	var big *header.TooLargeError
	switch {
	case errors.As(err, &notDICOM):
		return scanned{}, SkipNotDICOM
	case errors.As(err, &big):
		return scanned{}, SkipHeaderTooLarge
	case err != nil:
		return scanned{}, SkipUnreadable
	}
	if _, ok := h.Lookup(tagDirectoryRecords); ok || strings.EqualFold(filepath.Base(path), "DICOMDIR") {
		return scanned{}, SkipDICOMDIR
	}
	sop, _ := h.UID(header.SOPInstanceUID)
	study, _ := h.UID(header.StudyUID)
	series, _ := h.UID(header.SeriesUID)
	class, _ := h.UID(header.SOPClassUID)
	switch {
	case sop == "" || study == "":
		return scanned{}, SkipMissingUID
	case !uid.Valid(sop) || !uid.Valid(study) || (series != "" && !uid.Valid(series)):
		return scanned{}, SkipBadUID
	}
	date, modality, _, _ := h.CatalogText()
	description, _ := h.Lookup(tagStudyDescription)
	return scanned{
		file:  File{Path: path, Size: size, SOPInstanceUID: sop, SOPClassUID: class, SeriesUID: series, src: f.src},
		study: study, date: date, description: description, modality: modality,
	}, ""
}

// sameBytes reports whether the two files hold the same bytes, by length
// and SHA-256, read as streams: it is asked only for two files of one SOP
// Instance UID, which is rare.
func sameBytes(a, b File) (bool, error) {
	if a.Size != b.Size {
		return false, nil
	}
	ha, err := fileSum(a)
	if err != nil {
		return false, err
	}
	hb, err := fileSum(b)
	if err != nil {
		return false, err
	}
	return ha == hb, nil
}

// fileSum is the SHA-256 of a file.
func fileSum(file File) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	f, err := file.openRead()
	if err != nil {
		return sum, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return sum, err
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

// plan orders what the scan found: the studies by date, then UID; each
// study's files by series, then path; the skipped files by path.
func (s *scanner) plan() *Plan {
	p := &Plan{Studies: []Study{}, Skipped: s.skipped}
	for uidKey, st := range s.studies {
		st.Series = len(s.series[uidKey])
		slices.SortFunc(st.Files, func(a, b File) int {
			if c := strings.Compare(a.SeriesUID, b.SeriesUID); c != 0 {
				return c
			}
			return strings.Compare(a.Path, b.Path)
		})
		slices.Sort(st.Modalities)
		if st.Modalities == nil {
			st.Modalities = []string{}
		}
		p.Studies = append(p.Studies, *st)
	}
	slices.SortFunc(p.Studies, func(a, b Study) int {
		if c := strings.Compare(a.Date, b.Date); c != 0 {
			return c
		}
		return strings.Compare(a.UID, b.UID)
	})
	if p.Skipped == nil {
		p.Skipped = []Skip{}
	}
	sortSkipped(p.Skipped)
	return p
}

// sortSkipped orders skipped files by path.
func sortSkipped(k []Skip) {
	slices.SortStableFunc(k, func(a, b Skip) int { return strings.Compare(a.Path, b.Path) })
}
