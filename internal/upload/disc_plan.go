// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/fault"
)

// MaxSelectors bounds how many tokens one selection holds.
const MaxSelectors = 10_000

// ordinalForm is the shape of a handle the tree prints: P1, P1.ST2 or
// P1.ST2.SE3. A UID has no letters, so the two never read alike.
var ordinalForm = regexp.MustCompile(`^(?i)P[0-9]{1,9}(\.ST[0-9]{1,9}(\.SE[0-9]{1,9})?)?$`)

// Selection is the part of a disc chosen to be uploaded: the records under
// the patients, studies and series named.
type Selection struct {
	chosen []bool
}

// Select reads tokens, each the ordinal of a patient, study or series the
// tree printed (P1, P1.ST2, P1.ST2.SE3, in any case) or a Study or Series
// Instance UID, into the records they cover. A token that names nothing the
// disc holds is refused, with the token, so a typo does not upload less than
// asked.
func (d *Disc) Select(tokens []string) (*Selection, error) {
	if len(tokens) > MaxSelectors {
		return nil, fault.New(fault.Invalid, fmt.Sprintf("a selection names at most %d patients, studies or series", MaxSelectors))
	}
	sel := &Selection{chosen: make([]bool, len(d.leaves))}
	mark := func(ids []int) {
		for _, i := range ids {
			sel.chosen[i] = true
		}
	}
	count := 0
	for _, raw := range tokens {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue
		}
		count++
		hit := false
		isOrdinal := ordinalForm.MatchString(tok)
		if !isOrdinal && !uid.Valid(tok) {
			return nil, fault.New(fault.Invalid, fmt.Sprintf("%q is neither an ordinal the tree printed (P1, P1.ST2, P1.ST2.SE3) nor a UID", clipToken(tok)))
		}
		up := strings.ToUpper(tok)
		for _, p := range d.Tree.Patients {
			if isOrdinal && p.Ordinal == up {
				mark(p.leaves)
				hit = true
			}
			for _, s := range p.Studies {
				if isOrdinal && s.Ordinal == up || !isOrdinal && s.UID == tok {
					mark(s.leaves)
					hit = true
				}
				for _, e := range s.Series {
					if isOrdinal && e.Ordinal == up || !isOrdinal && e.UID == tok {
						mark(e.leaves)
						hit = true
					}
				}
			}
		}
		if !hit {
			return nil, fault.New(fault.Invalid, fmt.Sprintf("%q names no patient, study or series of the disc: --tree lists them", clipToken(tok)))
		}
	}
	if count == 0 {
		return nil, fault.New(fault.Invalid, "the selection names nothing: give ordinals of the tree or UIDs")
	}
	return sel, nil
}

// clipToken cuts a token that is shown in an error.
func clipToken(s string) string {
	if len(s) <= 64 {
		return s
	}
	return s[:64] + "..."
}

// Counts says how much of the disc a selection covers: the records, the files
// the disc holds for them, and their size.
func (d *Disc) Counts(sel *Selection) (records, files int, bytes int64) {
	for i := range d.leaves {
		if sel != nil && !sel.chosen[i] {
			continue
		}
		records++
		if d.leaves[i].state == leafFound {
			files++
			bytes += d.leaves[i].size
		}
	}
	return records, files, bytes
}

// DiscSummary is what the plan says of the discs among its paths.
type DiscSummary struct {
	// Discs counts the DICOMDIRs read.
	Discs int `json:"discs"`
	// Selected says only the records chosen are uploaded; the rest of the
	// disc is left out.
	Selected bool `json:"selected"`
	// Records counts the in-use records that name a file, within the
	// selection when there is one; Found those whose file the disc holds.
	Records int `json:"records"`
	Found   int `json:"found"`
	// NotNamed counts the DICOM files no record names. They are sent when
	// nothing is selected and left out when something is.
	NotNamed int `json:"notInDicomdir"`
	// NotNamedFiles lists the first of them by path under the disc, only
	// when they are sent.
	NotNamedFiles []string `json:"notInDicomdirFiles,omitempty"`
}

// problems lists the records of the disc, within the selection, whose file
// the disc cannot give, as skipped files: a missing file, a File ID PS3.10
// 8.5 does not allow, a link. Each skip's path is the File ID as the index
// writes it (letters, digits and underscores only), or the record's ordinal
// when its File ID is not allowed, never text read from the index.
func (d *Disc) problems(sel *Selection) []Skip {
	var out []Skip
	for i, l := range d.leaves {
		if sel != nil && !sel.chosen[i] {
			continue
		}
		switch l.state {
		case leafMissing:
			out = append(out, Skip{Path: l.fileID, Reason: SkipMissingFile})
		case leafBad:
			out = append(out, Skip{Path: fmt.Sprintf("DICOMDIR record %d", l.ordinal), Reason: SkipBadFileID})
		case leafLink:
			out = append(out, Skip{Path: l.fileID, Reason: SkipLink})
		case leafNotRegular:
			out = append(out, Skip{Path: l.fileID, Reason: SkipNotRegular})
		}
	}
	return out
}

// ErrSelectionBesideOtherPaths refuses a selection named together with a file
// or folder that is not the disc's own folder: what else to send would be a
// guess, so nothing is.
var ErrSelectionBesideOtherPaths = fault.New(fault.Invalid, "with --select, name only the disc's own folder (or --dicomdir alone): a selection uploads chosen records of one disc and nothing else")

// CheckSelectionPaths refuses paths beside a selection of the disc d: each
// must name the disc's own folder.
func CheckSelectionPaths(paths []string, d *Disc) error {
	for _, p := range paths {
		if !d.Names(p) {
			return ErrSelectionBesideOtherPaths
		}
	}
	return nil
}

// ScanDiscs makes the plan of an upload whose paths may hold discs. With no
// selection the paths are scanned as Scan does, every DICOM file found by its
// DICM prefix, wherever it lies and whatever its name, each disc's folder
// through the folder the disc holds open (and a disc no path names, one named
// by its DICOMDIR, as well), and the plan also lists the files the indexes
// name that the discs lack and the records whose File ID is not allowed. With
// a selection (one disc only, and no path but that disc's folder) just the
// files of the chosen records are scanned, and the DICOM files the index does
// not name are listed as left out.
func ScanDiscs(ctx context.Context, paths []string, discs []*Disc, sel *Selection, opts ScanOptions) (*Plan, error) {
	if len(paths) == 0 && len(discs) == 0 {
		return nil, fault.New(fault.Invalid, "name at least one file or folder to upload")
	}
	s := newScanner(ctx, opts)
	if sel != nil {
		return s.selection(paths, discs, sel)
	}
	walked := make([]bool, len(discs))
	for _, p := range paths {
		i := slices.IndexFunc(discs, func(d *Disc) bool { return d.Names(p) })
		if i < 0 {
			if err := s.path(p); err != nil {
				return nil, err
			}
			continue
		}
		if !walked[i] {
			walked[i] = true
			if err := s.disc(discs[i]); err != nil {
				return nil, err
			}
		}
	}
	for i, d := range discs {
		if !walked[i] {
			if err := s.disc(d); err != nil {
				return nil, err
			}
		}
	}
	plan := s.plan()
	if len(discs) == 0 {
		return plan, nil
	}
	plan.Disc = &DiscSummary{Discs: len(discs)}
	for _, d := range discs {
		records, files, _ := d.Counts(nil)
		plan.Disc.Records += records
		plan.Disc.Found += files
		plan.Disc.NotNamed += len(d.notNamed)
		for _, n := range d.notNamed {
			if len(plan.Disc.NotNamedFiles) < MaxListedProblems {
				plan.Disc.NotNamedFiles = append(plan.Disc.NotNamedFiles, n)
			}
		}
		plan.Skipped = append(plan.Skipped, d.problems(nil)...)
	}
	sortSkipped(plan.Skipped)
	return plan, nil
}

// selection plans the chosen records of the one disc.
func (s *scanner) selection(paths []string, discs []*Disc, sel *Selection) (*Plan, error) {
	if len(discs) != 1 {
		return nil, fault.New(fault.Invalid, "a selection takes one disc: name the folder of one DICOMDIR")
	}
	d := discs[0]
	if err := CheckSelectionPaths(paths, d); err != nil {
		return nil, err
	}
	for i, l := range d.leaves {
		if l.state != leafFound || !sel.chosen[i] {
			continue
		}
		if err := s.discFile(d, l.rel); err != nil {
			return nil, err
		}
	}
	plan := s.plan()
	records, files, _ := d.Counts(sel)
	plan.Disc = &DiscSummary{Discs: 1, Selected: true, Records: records, Found: files, NotNamed: len(d.notNamed)}
	plan.Skipped = append(plan.Skipped, d.problems(sel)...)
	for _, n := range d.notNamed {
		plan.Skipped = append(plan.Skipped, Skip{Path: d.shown(n), Reason: SkipNotInDICOMDIR})
	}
	sortSkipped(plan.Skipped)
	return plan, nil
}
