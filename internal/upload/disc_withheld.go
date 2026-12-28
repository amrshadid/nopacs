// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"slices"
	"sort"
)

// The forms of a disc an assistant is answered. A disc is identified data: its
// index and its files hold the patient's names and IDs, and also original
// UIDs and dates, which are what a masked key is never answered elsewhere,
// while a field that claims to be a date or a code can carry a birth date or
// a record number. What an assistant reads goes to the model's provider, so
// these forms name each record by the tree's ordinal and carry a modality
// only as a defined term of PS3.3 C.7.3.1.1.1 (Modality), counts and sizes:
// no UID, no date, no file name or File ID, no text of the disc.

// OrdinalSeries is a series of a disc by its ordinal.
type OrdinalSeries struct {
	Ordinal  string `json:"ordinal"`
	Modality string `json:"modality,omitempty"`
	Images   int    `json:"images"`
	Files    int    `json:"files"`
	Bytes    int64  `json:"bytes"`
}

// OrdinalStudy is a study of a disc by its ordinal.
type OrdinalStudy struct {
	Ordinal    string          `json:"ordinal"`
	Modalities []string        `json:"modalities"`
	Series     []OrdinalSeries `json:"series"`
	Images     int             `json:"images"`
	Files      int             `json:"files"`
	Bytes      int64           `json:"bytes"`
}

// OrdinalPatient is a patient of a disc by its ordinal.
type OrdinalPatient struct {
	Ordinal string         `json:"ordinal"`
	Studies []OrdinalStudy `json:"studies"`
	Images  int            `json:"images"`
	Files   int            `json:"files"`
	Bytes   int64          `json:"bytes"`
}

// OrdinalTree is a disc's tree as an assistant reads it: ordinals, defined
// modalities, counts and sizes, and the problems of the disc as counts only.
type OrdinalTree struct {
	Patients     []OrdinalPatient `json:"patients"`
	Images       int              `json:"images"`
	Files        int              `json:"files"`
	Bytes        int64            `json:"bytes"`
	NotInUse     int              `json:"recordsNotInUse"`
	TooDeep      int              `json:"recordsTooDeep"`
	MissingCount int              `json:"missingCount"`
	BadFileIDs   int              `json:"badFileIds"`
	Links        int              `json:"links"`
	NotNamed     int              `json:"notInDicomdir"`
}

// Ordinals is the disc's tree as an assistant reads it (OrdinalTree).
func (d *Disc) Ordinals() OrdinalTree {
	t := d.Tree
	out := OrdinalTree{Patients: make([]OrdinalPatient, 0, len(t.Patients)), Images: t.Images, Files: t.Files, Bytes: t.Bytes,
		NotInUse: t.NotInUse, TooDeep: t.TooDeep, MissingCount: t.MissingCount, BadFileIDs: t.BadFileIDs, Links: t.Links, NotNamed: t.NotNamed}
	for _, p := range t.Patients {
		op := OrdinalPatient{Ordinal: p.Ordinal, Studies: make([]OrdinalStudy, 0, len(p.Studies)), Images: p.Images, Files: p.Files, Bytes: p.Bytes}
		for _, s := range p.Studies {
			// The tree's modalities are already defined terms or "other"
			// (Modality); they are copied, never read again from a record.
			st := OrdinalStudy{Ordinal: s.Ordinal, Modalities: slices.Clone(s.Modalities), Series: make([]OrdinalSeries, 0, len(s.Series)),
				Images: s.Images, Files: s.Files, Bytes: s.Bytes}
			for _, e := range s.Series {
				st.Series = append(st.Series, OrdinalSeries{Ordinal: e.Ordinal, Modality: e.Modality, Images: e.Images, Files: e.Files, Bytes: e.Bytes})
			}
			op.Studies = append(op.Studies, st)
		}
		out.Patients = append(out.Patients, op)
	}
	return out
}

// PlannedStudy is a study of a plan as an assistant reads it: the ordinals of
// the disc's studies whose records name its files (none for files the index
// does not name), its modalities as defined terms, its series, files and size.
type PlannedStudy struct {
	Ordinals   []string `json:"dicomdirStudies"`
	Modalities []string `json:"modalities"`
	Series     int      `json:"series"`
	Files      int      `json:"files"`
	Bytes      int64    `json:"bytes"`
}

// PlannedStudies is each study of a plan of the disc as an assistant reads it
// (PlannedStudy), in the plan's order. A study is tied to the tree by where
// its files lie on the disc, never by a value read from them.
func (d *Disc) PlannedStudies(plan *Plan) []PlannedStudy {
	ordinalOf := map[string]string{}
	for _, p := range d.Tree.Patients {
		for _, s := range p.Studies {
			for _, i := range s.leaves {
				if l := d.leaves[i]; l.state == leafFound {
					ordinalOf[l.rel] = s.Ordinal
				}
			}
		}
	}
	out := make([]PlannedStudy, 0, len(plan.Studies))
	for _, st := range plan.Studies {
		ps := PlannedStudy{Ordinals: []string{}, Modalities: []string{}, Series: st.Series, Files: len(st.Files), Bytes: st.Bytes}
		for _, f := range st.Files {
			src, ok := f.src.(*source)
			if !ok || src.root != d.root {
				continue
			}
			if o, ok := ordinalOf[src.rel]; ok && !slices.Contains(ps.Ordinals, o) {
				ps.Ordinals = append(ps.Ordinals, o)
			}
		}
		for _, m := range st.Modalities {
			if m = Modality(m); !slices.Contains(ps.Modalities, m) {
				ps.Modalities = append(ps.Modalities, m)
			}
		}
		sort.Strings(ps.Ordinals)
		sort.Strings(ps.Modalities)
		out = append(out, ps)
	}
	return out
}

// PlannedDisc is what a plan says of its disc, as an assistant reads it:
// counts only, never the paths of the files the index does not name.
type PlannedDisc struct {
	Selected bool `json:"selected"`
	Records  int  `json:"records"`
	Found    int  `json:"found"`
	NotNamed int  `json:"notInDicomdir"`
}

// Planned is the plan's disc summary as an assistant reads it (PlannedDisc);
// the zero value when the plan has none.
func (p *Plan) Planned() PlannedDisc {
	if p.Disc == nil {
		return PlannedDisc{}
	}
	return PlannedDisc{Selected: p.Disc.Selected, Records: p.Disc.Records, Found: p.Disc.Found, NotNamed: p.Disc.NotNamed}
}
