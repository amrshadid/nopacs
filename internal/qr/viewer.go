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
// whose series key is universal; Slicer sends Patient ID in every Study
// Root retrieve; Horos with one preference off sends Modality at the STUDY
// level. The standard lets an SCP treat keys of other levels as keys it does
// not support (C.4.1.2.2.1, C.2.2.1.2), and the strictest common SCP,
// dcmqrscp, answers all of these. So an identifier is made fit for the
// library's strict check before it runs: each such key is moved aside
// through the data set's own API, never parsed here, and answered after,
// from the row's values or matched against them. What the library refuses
// otherwise stays refused. The relational shapes (a PATIENT query on Study
// Root, a SERIES or IMAGE query without its study) are answered Unable to
// process with an Error Comment, as dcmqrscp answers them.

// prepared is a request's identifier made fit for the strict check.
type prepared struct {
	// ds is what is matched and answered: the request's identifier, its
	// keys moved aside removed and Modality at the STUDY level renamed.
	ds *dataset.Dataset
	// level is the level asked.
	level matching.Level
	// aside are the keys moved aside, with their text as the request gave
	// it.
	aside []asideKey
	// modality says Modality (0008,0060) was asked at the STUDY level and is
	// matched as Modalities in Study (0008,0061), and answered as both.
	modality bool
	// patientID is a Study Root retrieve's Patient ID, set aside and checked
	// against what the identifier names; empty for none.
	patientID string
}

// asideKey is a key moved aside: its tag and its text.
type asideKey struct {
	tag  uint32
	text string
}

// relational is the refusal of a query this archive does not answer:
// relational matching (PS3.4 C.4.1.2.3) is not negotiated.
func relational(comment string) error {
	return &Refusal{Status: StatusUnableToProcess, Comment: comment}
}

// maxAside bounds the keys an identifier may have moved aside: one per
// element the strict check names, each removed, so the loop ends.
const maxAside = 256

// prepare makes an identifier fit for matching.CheckHierarchy, checks it,
// and returns it with its level.
func prepare(ident *dataset.Dataset, model matching.Model, op matching.Operation) (prepared, error) {
	if ident == nil {
		ident = dataset.NewDataset()
	}
	id := prepared{ds: ident.CloneWithSequences()}
	level, err := matching.QueryLevel(id.ds)
	if err != nil {
		return id, err
	}
	if op == matching.OperationFind && model == matching.StudyRoot && level == matching.LevelPatient {
		return id, relational("a PATIENT query on Study Root is relational and not answered; ask at the STUDY level")
	}
	if op == matching.OperationFind && level == matching.LevelStudy {
		if _, has := id.ds.Get(tag.Tag(tagModalitiesInStudy)); !has {
			if text, ok := textValue(id.ds, tagModality); ok {
				id.ds.Remove(tag.Tag(tagModality))
				_ = id.ds.Add(dataelem.NewDataElement(tag.Tag(tagModalitiesInStudy), dataelem.CS, text))
				id.modality = true
			}
		}
	}
	if op == matching.OperationRetrieve && model == matching.StudyRoot {
		if text, ok := textValue(id.ds, tagPatientID); ok {
			id.ds.Remove(tag.Tag(tagPatientID))
			id.patientID = text
		}
	}
	spacesInNames(id.ds)
	// An IMAGE query of every image of one study (Horos) has no single
	// series key: the check is shown one, and the search reads the study.
	studyImages := false
	if op == matching.OperationFind && level == matching.LevelImage && single(id.ds, tagStudyInstanceUID) {
		if v, _ := textValue(id.ds, tagSeriesInstanceUID); v == "" || v == "*" {
			studyImages = true
		}
	}
	for range maxAside {
		check := id.ds
		if studyImages {
			check = id.ds.CloneWithSequences()
			check.Remove(tag.Tag(tagSeriesInstanceUID))
			_ = check.Add(dataelem.NewDataElement(tag.Tag(tagSeriesInstanceUID), dataelem.UI, "1.2.840.10008"))
		}
		got, err := matching.CheckHierarchy(check, model, op)
		if err == nil {
			id.level = got
			return id, nil
		}
		var h *matching.HierarchyError
		if !errors.As(err, &h) || h.Tag == 0 || h.Tag == tag.Tag(tagQueryRetrieveLevel) {
			return id, err
		}
		t := uint32(h.Tag)
		if uniqueKey(t, model) {
			if v, present := textValue(id.ds, t); op == matching.OperationFind && (!present || v == "") {
				return id, relational("a " + string(level) + " query without the unique key of each level above is relational and not answered; give its study's Study Instance UID")
			}
			return id, err
		}
		text, _ := textValue(id.ds, t)
		id.ds.Remove(h.Tag)
		id.aside = append(id.aside, asideKey{tag: t, text: text})
	}
	return id, &Refusal{Status: StatusIdentifierDoesNotMatch, Comment: "the identifier holds too many keys of other levels"}
}

// uniqueKey reports whether t is the unique key of a level of the model.
func uniqueKey(t uint32, model matching.Model) bool {
	switch t {
	case tagStudyInstanceUID, tagSeriesInstanceUID, tagSOPInstanceUID:
		return true
	case tagPatientID:
		return model == matching.PatientRoot
	}
	return false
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

// single reports whether the identifier holds one value of t, no list
// and no wildcard.
func single(ds *dataset.Dataset, t uint32) bool {
	v, _ := textValue(ds, t)
	return v != "" && !strings.ContainsAny(v, `\*?`)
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
// a refusal, a hierarchy error, a cancel and nil as they are; any other
// error, the archive's own, as Unable to process (C000) with a fixed Error
// Comment, since a viewer shows the comment as the reason and an error's
// own text is not for the caller (it is logged by its kind).
func (s *Service) commented(ctx context.Context, err error) error {
	var r *Refusal
	var h *matching.HierarchyError
	switch {
	case err == nil, ctx.Err() != nil, errors.As(err, &r), errors.As(err, &h):
		return err
	}
	s.log.Warn("qr: an operation failed", "kind", fault.KindOf(err).String())
	return &Refusal{Status: StatusUnableToProcess, Comment: "the archive cannot answer now; try again later"}
}
