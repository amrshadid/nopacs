// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"context"
	"errors"
	"strings"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
)

// Desktop viewers do not all send what hierarchical matching (PS3.4
// C.4.1.2.2) asks. Horos opens a study with a SERIES query that carries
// study keys as return keys, and lists a study's images with an IMAGE query
// whose series key is universal; Slicer sends Patient ID in its series and
// image queries and in every Study Root retrieve; Horos with one preference
// off sends Modality at the STUDY level. The standard lets an SCP treat
// keys of other levels as keys it does not support (C.4.1.2.2.1,
// C.2.2.1.2), and the strictest common SCP, dcmqrscp, answers all of these.
//
// The library's lenient check (matching.CheckHierarchyWith) allows a C-FIND
// key of a level above the one asked, listing it as a parent key, and an
// IMAGE query of a whole study, and refuses the relational shapes (a
// PATIENT query on Study Root, a SERIES or IMAGE query without its study)
// with Unable to process and an Error Comment, as dcmqrscp answers them.
// Each parent key is taken out of the identifier through the data set's own
// API and answered after, from the row's values, or matched against them.
// What the library does not cover is done here, before its check: Modality
// at the STUDY level read as Modalities in Study, a Patient ID in a Study
// Root retrieve (which the library keeps strict) checked against what the
// identifier names, and a space in a name matching "^" too.

// prepared is a request's identifier made fit for matching.
type prepared struct {
	// ds is what is matched and answered: the request's identifier, its
	// parent keys removed and Modality at the STUDY level renamed.
	ds *dataset.Dataset
	// level is the level asked.
	level matching.Level
	// aside are the parent keys taken out, with their text as the request
	// gave it.
	aside []asideKey
	// modality says Modality (0008,0060) was asked at the STUDY level and is
	// matched as Modalities in Study (0008,0061), and answered as both.
	modality bool
	// patientID is a Study Root retrieve's Patient ID, set aside and checked
	// against what the identifier names; empty for none.
	patientID string
}

// asideKey is a parent key taken out: its tag and its text.
type asideKey struct {
	tag  uint32
	text string
}

// prepare makes an identifier fit for matching, checks it with the
// library's lenient check for a C-FIND and its strict one for a retrieve,
// and returns it with its level. A refusal is the library's: a
// *matching.HierarchyError (A900) or, for a relational C-FIND, a
// *matching.RelationalQueryError (C000), each with its Error Comment.
func prepare(ident *dataset.Dataset, model matching.Model, op matching.Operation) (prepared, error) {
	if ident == nil {
		ident = dataset.NewDataset()
	}
	id := prepared{ds: ident.CloneWithSequences()}
	level, err := matching.QueryLevel(id.ds)
	if err != nil {
		return id, err
	}
	// The library's check does not know Modality at the STUDY level, which
	// it refuses as a key of a level below (Horos sends it with one
	// preference off); Modalities in Study is the study's key for it.
	if op == matching.OperationFind && level == matching.LevelStudy {
		if _, has := id.ds.Get(tag.Tag(tagModalitiesInStudy)); !has {
			if text, ok := textValue(id.ds, tagModality); ok {
				id.ds.Remove(tag.Tag(tagModality))
				_ = id.ds.Add(dataelem.NewDataElement(tag.Tag(tagModalitiesInStudy), dataelem.CS, text))
				id.modality = true
			}
		}
	}
	// A retrieve's identifier holds unique keys only, and the library's
	// check stays strict for it; a Patient ID in a Study Root retrieve
	// (Slicer sends one) is no key of that model, so it is taken out and
	// checked against the patient of what the identifier names (plan).
	if op == matching.OperationRetrieve && model == matching.StudyRoot {
		if text, ok := textValue(id.ds, tagPatientID); ok {
			id.ds.Remove(tag.Tag(tagPatientID))
			id.patientID = text
		}
	}
	spacesInNames(id.ds)
	// A series key of "*" alone in an IMAGE query matches every series as
	// an empty one does (C.2.2.2.4); the library allows an IMAGE query of a
	// whole study only with the key empty or absent.
	if op == matching.OperationFind && level == matching.LevelImage {
		if v, _ := textValue(id.ds, tagSeriesInstanceUID); v == "*" {
			id.ds.Remove(tag.Tag(tagSeriesInstanceUID))
			_ = id.ds.Add(dataelem.NewDataElement(tag.Tag(tagSeriesInstanceUID), dataelem.UI, ""))
		}
	}
	h, err := matching.CheckHierarchyWith(id.ds, model, op, matching.HierarchyOptions{Lenient: true})
	if err != nil {
		return id, err
	}
	id.level = h.Level
	for _, t := range h.ParentKeys {
		text, _ := textValue(id.ds, uint32(t))
		id.ds.Remove(t)
		id.aside = append(id.aside, asideKey{tag: uint32(t), text: text})
	}
	return id, nil
}

// textValue returns an attribute's text, without its padding, and whether
// the identifier holds it.
func textValue(ds *dataset.Dataset, t uint32) (string, bool) {
	e, ok := ds.Get(tag.Tag(t))
	if !ok {
		return "", false
	}
	v, err := ds.GetTextValue(tag.Tag(t))
	if err != nil {
		// A person's name is not read as text by the library; its value
		// as the element holds it is its text, decoded.
		switch x := e.GetValue().(type) {
		case string:
			v = x
		case []byte:
			pn, perr := ds.GetPersonName(tag.Tag(t))
			if perr != nil || pn == nil {
				return "", true
			}
			v = pn.String()
		case []string:
			v = strings.Join(x, `\`)
		default:
			return "", true
		}
	}
	return strings.TrimSpace(v), true
}

// spacesInNames lets a space in a person's name of the identifier match
// the component separator "^" too: a viewer sends a name as its user typed
// it ("john smith*"), and an archived name is written family^given. Each
// inner space becomes "?", which matches any one character (C.2.2.2.4).
func spacesInNames(ds *dataset.Dataset) {
	for _, e := range ds.GetAll() {
		t, ok := e.Tag()
		if !ok || t.GetVR() != "PN" {
			continue
		}
		v, _ := textValue(ds, uint32(t))
		if !strings.Contains(v, " ") {
			continue
		}
		ds.Remove(t)
		_ = ds.Add(dataelem.NewDataElement(t, dataelem.PN, strings.ReplaceAll(v, " ", "?")))
	}
}

// asideCond is a key moved aside as a row is matched on it and answered.
type asideCond struct {
	tag uint32
	// node is its condition; nil for a universal key, answered only.
	node query.Node
	// held says the archive keeps the attribute, so a row without a value
	// does not match; a key on one it does not keep is answered unmatched
	// (FF01).
	held bool
}

// asideConds returns the conditions of the keys moved aside, read as a
// C-FIND key is (query.FromCFind); a value its attribute cannot take is
// the refusal A900.
func (id prepared) asideConds() ([]asideCond, error) {
	var out []asideCond
	var cks []query.CFindKey
	var at []int
	for _, k := range id.aside {
		c := asideCond{tag: k.tag}
		_, c.held = search.CFindField(k.tag)
		if v := k.text; v != "" && v != "*" {
			if tag.Tag(k.tag).GetVR() == "PN" {
				v = strings.ReplaceAll(v, " ", "?")
			}
			cks = append(cks, query.CFindKey{Tag: k.tag, Value: v})
			at = append(at, len(out))
		}
		out = append(out, c)
	}
	nodes, err := query.FromCFind(cks)
	if err != nil {
		var qe *query.QIDOError
		if errors.As(err, &qe) {
			return nil, &Refusal{Status: StatusIdentifierDoesNotMatch, Comment: qe.Key + ": " + qe.Why}
		}
		return nil, err
	}
	for i, n := range nodes {
		out[at[i]].node = n
	}
	return out, nil
}

// asideMatch reports whether the row c holds for the keys moved aside, and
// whether one was not matched because the archive keeps no value of it.
func asideMatch(c candidate, conds []asideCond) (ok, unmatched bool, err error) {
	for _, a := range conds {
		if a.node == nil {
			continue
		}
		if !a.held {
			unmatched = true
			continue
		}
		hold, err := c.satisfies([]keyCond{{tag: a.tag, node: a.node}})
		if err != nil || !hold {
			return false, false, err
		}
	}
	return true, unmatched, nil
}

// answerAside adds to an answer each key moved aside with the row's value
// of it, empty when the row has none, and Modality beside Modalities in
// Study when it was asked as Modality.
func (id prepared) answerAside(answer *dataset.Dataset, c candidate) {
	for _, k := range id.aside {
		t := tag.Tag(k.tag)
		answer.Remove(t)
		if t.GetVR() == "SQ" {
			// A sequence the archive keeps no items of is answered empty.
			_ = answer.AddSequence(t, sequence.New())
			continue
		}
		_ = answer.Add(dataelem.NewDataElement(t, dataelem.VR(t.GetVR()), c[k.tag]))
	}
	if id.modality {
		answer.Remove(tag.Tag(tagModality))
		_ = answer.Add(dataelem.NewDataElement(tag.Tag(tagModality), dataelem.CS, c[tagModalitiesInStudy]))
	}
}

// commented returns err as the end of an operation the requestor reads:
// a refusal, the library's refusal of an identifier (a hierarchy error, a
// relational query), a cancel and nil as they are; any other error, the
// archive's own, as Unable to process (C000) with a fixed Error Comment,
// since a viewer shows the comment as the reason and an error's own text is
// not for the caller (it is logged by its kind).
func (s *Service) commented(ctx context.Context, err error) error {
	var r *Refusal
	var h *matching.HierarchyError
	var rel *matching.RelationalQueryError
	switch {
	case err == nil, ctx.Err() != nil, errors.As(err, &r), errors.As(err, &h), errors.As(err, &rel):
		return err
	}
	s.log.Warn("qr: an operation failed", "kind", fault.KindOf(err).String())
	return &Refusal{Status: StatusUnableToProcess, Comment: "the archive cannot answer now; try again later"}
}
