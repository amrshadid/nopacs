// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"fmt"
	"slices"
	"sort"
	"sync"

	"github.com/amrshadid/go-dicom/fileset"
	"github.com/amrshadid/go-dicom/tag"
	"github.com/amrshadid/go-dicom/validate"

	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/dicomdir"
)

// The attributes a directory record carries that the tree shows (PS3.3
// F.5): the Study and Series Instance UIDs, the Study Date and the Modality.
// Names, IDs and descriptions are never read.
var (
	tagStudyUID  = tag.New(0x0020, 0x000D)
	tagSeriesUID = tag.New(0x0020, 0x000E)
	tagStudyDate = tag.New(0x0008, 0x0020)
	tagModality  = tag.New(0x0008, 0x0060)
)

// TreeSeries is one series of a disc, as its record says it: UIDs, a date,
// a modality and counts, never a name, an ID or a description.
type TreeSeries struct {
	// Ordinal is the handle a selection may name: P1.ST2.SE3.
	Ordinal string `json:"ordinal"`
	// UID is the Series Instance UID, empty for images the index places in no
	// series.
	UID string `json:"seriesInstanceUid,omitempty"`
	// Modality is a defined term of PS3.3 C.7.3.1.1.1, ModalityOther for any
	// other value, empty when the record holds none (Modality).
	Modality string `json:"modality,omitempty"`
	// Images counts the in-use image records, Files those whose file the disc
	// holds, Bytes the size of those files.
	Images int   `json:"images"`
	Files  int   `json:"files"`
	Bytes  int64 `json:"bytes"`

	leaves []int
}

// TreeStudy is one study of a disc.
type TreeStudy struct {
	// Ordinal is the handle a selection may name: P1.ST2.
	Ordinal    string       `json:"ordinal"`
	UID        string       `json:"studyInstanceUid,omitempty"`
	Date       string       `json:"studyDate,omitempty"`
	Modalities []string     `json:"modalities"`
	Series     []TreeSeries `json:"series"`
	Images     int          `json:"images"`
	Files      int          `json:"files"`
	Bytes      int64        `json:"bytes"`

	leaves []int
}

// TreePatient is one patient of a disc: only its place and its counts, since
// a patient's name and ID are the patient's own and are never shown.
type TreePatient struct {
	// Ordinal is the handle a selection may name: P1.
	Ordinal string      `json:"ordinal"`
	Studies []TreeStudy `json:"studies"`
	Images  int         `json:"images"`
	Files   int         `json:"files"`
	Bytes   int64       `json:"bytes"`

	leaves []int
}

// Tree is what a disc's DICOMDIR says it holds, with what the disc holds of
// it, before any byte is sent.
type Tree struct {
	// Patients are the disc's patients, in the index's order.
	Patients []TreePatient `json:"patients"`
	// Images, Files and Bytes total the tree.
	Images int   `json:"images"`
	Files  int   `json:"files"`
	Bytes  int64 `json:"bytes"`
	// NotInUse counts records the index marks as deleted (PS3.10 8.3), left
	// out with everything below them.
	NotInUse int `json:"recordsNotInUse"`
	// TooDeep counts the image records that lie deeper than the hierarchy
	// takes (dicomdir.MaxDepth): they are placed under a patient of their
	// own, with no study or series values.
	TooDeep int `json:"recordsTooDeep"`
	// Missing lists the File IDs the index names and the disc lacks, each as
	// the index spells it (A to Z, 0 to 9, underscore), at most MaxListedProblems.
	Missing []string `json:"missing"`
	// MissingCount counts them all.
	MissingCount int `json:"missingCount"`
	// BadFileIDs counts records whose File ID PS3.10 8.5 does not allow;
	// BadRecords gives their ordinals (the first MaxListedProblems).
	BadFileIDs int   `json:"badFileIds"`
	BadRecords []int `json:"badRecords"`
	// Links counts File IDs that lead through or to a symbolic link or name
	// something that is not a regular file; none is followed.
	Links int `json:"links"`
	// NotNamed counts the DICOM files of the folder (found by the DICM prefix
	// of PS3.10 7.1, not by name) that no record names.
	NotNamed int `json:"notInDicomdir"`
}

// treeBuilder collects the leaves into patients, studies and series by the
// records above each, making a stand-in for a level the index leaves out.
type treeBuilder struct {
	patients []*patNode
	byRecord map[*fileset.Record]*patNode
	loose    *patNode
}

// patNode is a patient of the tree being built: its record (nil for the
// stand-in of records under no patient), its studies and its leaves.
type patNode struct {
	rec     *fileset.Record
	studies []*studyNode
	byStudy map[*fileset.Record]*studyNode
	leaves  []int
}

// studyNode is a study of the tree being built.
type studyNode struct {
	rec      *fileset.Record
	series   []*seriesNode
	bySeries map[*fileset.Record]*seriesNode
	leaves   []int
}

// seriesNode is a series of the tree being built.
type seriesNode struct {
	rec    *fileset.Record
	leaves []int
}

// add places leaf index i under the records above it. Each step is a map
// lookup, so the tree costs time in proportion to its records however the
// index nests them.
func (b *treeBuilder) add(i int, above dicomdir.Above) {
	if b.byRecord == nil {
		b.byRecord = map[*fileset.Record]*patNode{}
	}
	var p *patNode
	if pr := above.Patient; pr != nil {
		if p = b.byRecord[pr]; p == nil {
			p = &patNode{rec: pr, byStudy: map[*fileset.Record]*studyNode{}}
			b.byRecord[pr] = p
			b.patients = append(b.patients, p)
		}
	} else {
		if b.loose == nil {
			b.loose = &patNode{byStudy: map[*fileset.Record]*studyNode{}}
		}
		p = b.loose
	}
	s := p.byStudy[above.Study]
	if s == nil {
		s = &studyNode{rec: above.Study, bySeries: map[*fileset.Record]*seriesNode{}}
		p.byStudy[above.Study] = s
		p.studies = append(p.studies, s)
	}
	e := s.bySeries[above.Series]
	if e == nil {
		e = &seriesNode{rec: above.Series}
		s.bySeries[above.Series] = e
		s.series = append(s.series, e)
	}
	p.leaves, s.leaves, e.leaves = append(p.leaves, i), append(s.leaves, i), append(e.leaves, i)
}

// finish writes the nodes as the tree, with each ordinal and the counts of
// its leaves, and every value read from a record checked to be what the
// attribute holds: a UID, a date, a modality the standard defines. Anything
// else is left empty (a modality: ModalityOther), so a record cannot carry
// text into the tree.
func (b *treeBuilder) finish(d *Disc) []TreePatient {
	nodes := b.patients
	if b.loose != nil {
		nodes = append(append([]*patNode(nil), nodes...), b.loose)
	}
	out := make([]TreePatient, 0, len(nodes))
	for pi, p := range nodes {
		tp := TreePatient{Ordinal: fmt.Sprintf("P%d", pi+1), Studies: []TreeStudy{}, leaves: p.leaves}
		tp.Images, tp.Files, tp.Bytes = d.count(p.leaves)
		for si, s := range p.studies {
			ts := TreeStudy{Ordinal: fmt.Sprintf("%s.ST%d", tp.Ordinal, si+1), Series: []TreeSeries{}, Modalities: []string{}, leaves: s.leaves}
			if s.rec != nil {
				ts.UID, ts.Date = uidValue(s.rec, tagStudyUID), dateValue(s.rec)
			}
			ts.Images, ts.Files, ts.Bytes = d.count(s.leaves)
			for ei, e := range s.series {
				se := TreeSeries{Ordinal: fmt.Sprintf("%s.SE%d", ts.Ordinal, ei+1), leaves: e.leaves}
				if e.rec != nil {
					se.UID, se.Modality = uidValue(e.rec, tagSeriesUID), Modality(e.rec.StringValue(tagModality))
				}
				se.Images, se.Files, se.Bytes = d.count(e.leaves)
				if se.Modality != "" && !slices.Contains(ts.Modalities, se.Modality) {
					ts.Modalities = append(ts.Modalities, se.Modality)
				}
				ts.Series = append(ts.Series, se)
			}
			sort.Strings(ts.Modalities)
			tp.Studies = append(tp.Studies, ts)
		}
		out = append(out, tp)
	}
	return out
}

// count totals the leaves: the records, the files the disc holds, their size.
func (d *Disc) count(ids []int) (images, files int, bytes int64) {
	for _, i := range ids {
		images++
		if d.leaves[i].state == leafFound {
			files++
			bytes += d.leaves[i].size
		}
	}
	return images, files, bytes
}

// uidValue reads a UID of a record: empty unless it is a valid UID (PS3.5 9.1).
func uidValue(r *fileset.Record, t tag.Tag) string {
	if v := r.StringValue(t); uid.Valid(v) {
		return v
	}
	return ""
}

// dateValue reads the Study Date of a record: empty unless eight digits (DA,
// PS3.5 6.2).
func dateValue(r *fileset.Record) string {
	v := r.StringValue(tagStudyDate)
	if len(v) != 8 {
		return ""
	}
	for _, c := range []byte(v) {
		if c < '0' || c > '9' {
			return ""
		}
	}
	return v
}

// ModalityOther stands for a Modality (0008,0060) value that is not one of
// the standard's defined terms: whatever it says is not shown.
const ModalityOther = "other"

// generalSeriesTable is the label of PS3.3's General Series Module table
// (C.7.3.1), whose Modality row lists the defined terms of C.7.3.1.1.1.
const generalSeriesTable = "C.7-5a"

// modalityTerms are the defined terms of Modality (0008,0060), PS3.3
// C.7.3.1.1.1, read once from the DICOM library's tables of PS3.3 (the edition
// validate.Edition names): the one list this program takes them from, so it
// moves with the standard as the library does.
var modalityTerms = sync.OnceValue(func() map[string]bool {
	terms := map[string]bool{}
	t, ok := validate.LookupTable(generalSeriesTable)
	if !ok {
		return terms
	}
	for _, r := range t.Rows {
		if r.Tag != 0x00080060 {
			continue
		}
		for _, list := range r.Values {
			for _, term := range list.Terms {
				terms[term] = true
			}
		}
	}
	return terms
})

// Modality is a Modality value as shown where the value of a file or a
// record must not reach: the value itself when it is a defined term of PS3.3
// C.7.3.1.1.1, ModalityOther for any other non-empty value, so text a hostile
// file writes there (a name, a record number) is never shown, and "" for
// none.
func Modality(v string) string {
	switch {
	case v == "":
		return ""
	case modalityTerms()[v]:
		return v
	}
	return ModalityOther
}
