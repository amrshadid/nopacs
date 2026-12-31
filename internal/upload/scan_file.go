// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/receive/header"
)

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
	named := File{Path: path, Size: info.Size()}
	if src != nil {
		named.src = src
	}
	f, reason := readFile(named)
	return s.add(path, info.Size(), f, reason)
}

// add lists one file whose header was read: skipped with reason, or placed in
// its study.
func (s *scanner) add(path string, size int64, f scanned, reason SkipReason) error {
	if reason != "" {
		return s.skip(Skip{Path: path, Reason: reason, Size: size}, false)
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
	if f.patient != "" {
		if st.patients == nil {
			st.patients = map[string]bool{}
		}
		st.patients[f.patient] = true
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
	patient                            string
}

// readFile reads the header of the file at f.Path (through f's content when
// it has one), f.Size bytes long, and returns where the file goes, or why it
// is skipped.
func readFile(f File) (scanned, SkipReason) {
	fh, err := f.openRead()
	if err != nil {
		return scanned{}, SkipUnreadable
	}
	defer func() { _ = fh.Close() }()
	r, ok := fh.(io.ReaderAt)
	if !ok {
		return scanned{}, SkipUnreadable
	}
	out, reason, _ := classify(r, filepath.Base(f.Path), f)
	return out, reason
}

// classify reads the header of the file r holds, f.Size bytes long and named
// base, with the reception pipeline's reader, within its bound
// (header.MaxHeader). It returns where the file goes, or why it is skipped,
// with the reader's error when that is why.
func classify(r io.ReaderAt, base string, f File) (scanned, SkipReason, error) {
	h, err := header.ReadOutline(r, f.Size, header.MaxHeader)
	var notDICOM *header.NotDICOMError
	var big *header.TooLargeError
	switch {
	case errors.As(err, &notDICOM):
		return scanned{}, SkipNotDICOM, err
	case errors.As(err, &big):
		return scanned{}, SkipHeaderTooLarge, err
	case err != nil:
		return scanned{}, SkipUnreadable, err
	}
	if _, ok := h.Lookup(tagDirectoryRecords); ok || strings.EqualFold(base, "DICOMDIR") {
		return scanned{}, SkipDICOMDIR, nil
	}
	sop, _ := h.UID(header.SOPInstanceUID)
	study, _ := h.UID(header.StudyUID)
	series, _ := h.UID(header.SeriesUID)
	class, _ := h.UID(header.SOPClassUID)
	switch {
	case sop == "" || study == "":
		return scanned{}, SkipMissingUID, nil
	case !uid.Valid(sop) || !uid.Valid(study) || (series != "" && !uid.Valid(series)):
		return scanned{}, SkipBadUID, nil
	}
	date, modality, _, _ := h.CatalogText()
	description, _ := h.Lookup(tagStudyDescription)
	patient, _ := h.Lookup(tagPatientID)
	return scanned{
		file:  File{Path: f.Path, Size: f.Size, SOPInstanceUID: sop, SOPClassUID: class, SeriesUID: series, src: f.src},
		study: study, date: date, description: description, modality: modality,
		patient: strings.TrimSpace(patient),
	}, "", nil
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
	// An entry of an archive was summed as the scan read it: reading it
	// again would read a tar from its start once more.
	if m, ok := file.src.(*member); ok {
		return m.sum, nil
	}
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
