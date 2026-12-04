// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"strconv"
	"strings"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Level is the Query/Retrieve Level (0008,0052) a node is asked at (PS3.4
// C.6).
type Level string

// The levels a node is asked at. PATIENT is asked only by a node's test on
// Patient Root, for a patient no one is (FindOneStudy): a retrieve is of
// studies, and a person's query of patients is relational on Study Root.
const (
	LevelPatient Level = "PATIENT"
	LevelStudy   Level = "STUDY"
	LevelSeries  Level = "SERIES"
	LevelImage   Level = "IMAGE"
)

// The tags this package names.
const (
	tagSpecificCharacterSet   uint32 = 0x00080005
	tagSOPClassesInStudy      uint32 = 0x00080062
	tagQueryRetrieveLevel     uint32 = 0x00080052
	tagStudyDate              uint32 = 0x00080020
	tagStudyTime              uint32 = 0x00080030
	tagAccessionNumber        uint32 = 0x00080050
	tagModality               uint32 = 0x00080060
	tagModalitiesInStudy      uint32 = 0x00080061
	tagStudyDescription       uint32 = 0x00081030
	tagSeriesDescription      uint32 = 0x0008103E
	tagSOPClassUID            uint32 = 0x00080016
	tagSOPInstanceUID         uint32 = 0x00080018
	tagPatientName            uint32 = 0x00100010
	tagPatientID              uint32 = 0x00100020
	tagStudyInstanceUID       uint32 = 0x0020000D
	tagSeriesInstanceUID      uint32 = 0x0020000E
	tagSeriesNumber           uint32 = 0x00200011
	tagInstanceNumber         uint32 = 0x00200013
	tagStudyRelatedSeries     uint32 = 0x00201206
	tagStudyRelatedInstances  uint32 = 0x00201208
	tagSeriesRelatedInstances uint32 = 0x00201209
	maxFields                        = 64
)

// levelKeys are the keys a level asks for whatever the condition says,
// those a person reads a match by and those a retrieve needs.
var levelKeys = map[Level][]uint32{
	LevelStudy: {tagStudyInstanceUID, tagPatientName, tagPatientID, tagStudyDate, tagStudyTime, tagAccessionNumber, tagStudyDescription,
		tagModalitiesInStudy, tagStudyRelatedSeries, tagStudyRelatedInstances},
	LevelSeries: {tagStudyInstanceUID, tagSeriesInstanceUID, tagModality, tagSeriesNumber, tagSeriesDescription, tagSeriesRelatedInstances},
	LevelImage:  {tagStudyInstanceUID, tagSeriesInstanceUID, tagSOPInstanceUID, tagSOPClassUID, tagInstanceNumber},
}

// textVRs are the VRs whose values a key carries as text, the only ones a
// condition or a field may name here: a query asks for values a person
// reads, and a binary or numeric-binary VR is no matching key (PS3.4
// C.2.2.2).
var textVRs = map[string]bool{"AE": true, "AS": true, "CS": true, "DA": true, "DS": true, "DT": true, "IS": true, "LO": true,
	"LT": true, "PN": true, "SH": true, "ST": true, "TM": true, "UC": true, "UI": true, "UR": true, "UT": true}

// Key is one key of an identifier: its tag, its VR and the value it
// matches, empty for universal matching (PS3.4 C.2.2.2.3), which asks for
// the attribute and matches every value.
type Key struct {
	Tag   uint32
	VR    string
	Value string
}

// Request is what a node is asked: the level and the keys, in tag order,
// each once.
type Request struct {
	Level Level
	Keys  []Key
}

// Value returns the value the request matches t with, and whether it has
// the key.
func (r Request) Value(t uint32) (string, bool) {
	for _, k := range r.Keys {
		if k.Tag == t {
			return k.Value, true
		}
	}
	return "", false
}

// Tags returns the tags of the request's keys, the facts an audit entry
// records of a query, never a value.
func (r Request) Tags() []string {
	out := make([]string, len(r.Keys))
	for i, k := range r.Keys {
		out[i] = hexTag(k.Tag)
	}
	return out
}

// hexTag writes a tag as eight uppercase hexadecimal digits.
func hexTag(t uint32) string {
	s := strings.ToUpper(strconv.FormatUint(uint64(t), 16))
	return strings.Repeat("0", 8-len(s)) + s
}

// invalid returns the Invalid error of a condition this package refuses,
// naming what but never a value, which may be a patient's name.
func invalid(what string) error { return fault.New(fault.Invalid, "remote: "+what) }

// Build makes the request a condition asks at a level, with the level's own
// keys and the fields named (by keyword) asked for too. The condition is
// the archive's condition language (query.Parse) restricted to what an
// identifier says (PS3.4 C.2.2.2): an "and" of leaves, each one attribute
// of a text VR by keyword or tag, no sequence, no index, no private
// creator, no catalog field, with "=" or "==" (single value matching;
// "=" on a person's name is sent as written, the node deciding its case
// rule), "in" (a list of UIDs, or of codes of a CS attribute, sent as
// values separated by "\", C.2.2.2.2 and C.2.2.2.8), ">=", "<=" and
// "between" on a date, time or date-time (range matching, C.2.2.2.5, whose
// ends are inclusive, so "<" and ">" have no form), "like" (wildcards,
// C.2.2.2.4) and "present" (universal matching). Anything else is refused
// with the leaf named by its attribute. The hierarchy of PS3.4 C.4.1.2.2
// is checked: a SERIES request names its study's UID with "==", an IMAGE
// request its series' too, and on Patient Root a STUDY request its Patient
// ID.
func Build(condition string, level Level, fields []string, model tenant.NodeModel) (Request, error) {
	if level == "" {
		level = LevelStudy
	}
	if _, ok := levelKeys[level]; !ok {
		return Request{}, invalid("the level is STUDY, SERIES or IMAGE")
	}
	if len(fields) > maxFields {
		return Request{}, invalid("at most " + strconv.Itoa(maxFields) + " fields are asked for")
	}
	r := Request{Level: level}
	seen := map[uint32]bool{}
	if strings.TrimSpace(condition) != "" {
		n, err := query.Parse(condition)
		if err != nil {
			return Request{}, fault.Wrap(fault.Invalid, err, "remote: the condition does not parse: "+err.Error())
		}
		leaves, err := leavesOf(n)
		if err != nil {
			return Request{}, err
		}
		for _, l := range leaves {
			k, err := keyOf(l)
			if err != nil {
				return Request{}, err
			}
			if seen[k.Tag] {
				return Request{}, invalid("the condition names " + query.FieldString(l.Field) + " twice; an identifier holds one key of an attribute")
			}
			seen[k.Tag] = true
			r.Keys = append(r.Keys, k)
		}
	}
	add := func(t uint32) {
		if !seen[t] {
			seen[t] = true
			r.Keys = append(r.Keys, Key{Tag: t, VR: tag.Tag(t).GetVR()})
		}
	}
	for _, t := range levelKeys[level] {
		add(t)
	}
	for _, f := range fields {
		fd, err := query.ParseField(f)
		if err != nil || fd.Catalog != "" || len(fd.Path) != 1 || fd.Indexed || fd.Path[0].Creator != "" {
			return Request{}, invalid("a field is an attribute's keyword or tag, not a sequence, an index or a catalog field")
		}
		t := fd.Path[0].Tag
		if !textVRs[tag.Tag(t).GetVR()] {
			return Request{}, invalid("the field " + query.FieldString(fd) + " is not an attribute whose value is text")
		}
		if t == tagQueryRetrieveLevel || t == tagSpecificCharacterSet {
			return Request{}, invalid("the field " + query.FieldString(fd) + " is set by the server")
		}
		add(t)
	}
	if err := checkHierarchy(r, model); err != nil {
		return Request{}, err
	}
	sortKeys(r.Keys)
	return r, nil
}

// sortKeys orders keys by tag, as a data set is written (PS3.5 7.1).
func sortKeys(keys []Key) {
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j].Tag < keys[j-1].Tag; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
}

// checkHierarchy refuses a request a hierarchical query cannot be (PS3.4
// C.4.1.2.2): below STUDY each level above names its one unique key, and on
// Patient Root a STUDY request names its Patient ID.
func checkHierarchy(r Request, model tenant.NodeModel) error {
	single := func(t uint32) bool {
		v, ok := r.Value(t)
		return ok && v != "" && !strings.ContainsAny(v, `*?\`)
	}
	switch r.Level {
	case LevelSeries:
		if !single(tagStudyInstanceUID) {
			return invalid("a SERIES query names its study with StudyInstanceUID == \"<uid>\" (PS3.4 C.4.1.2.2)")
		}
	case LevelImage:
		if !single(tagStudyInstanceUID) || !single(tagSeriesInstanceUID) {
			return invalid("an IMAGE query names its study and series with StudyInstanceUID == and SeriesInstanceUID == (PS3.4 C.4.1.2.2)")
		}
	}
	if model == tenant.NodePatientRoot && !single(tagPatientID) {
		return invalid("a query of a Patient Root node names its patient with PatientID == (PS3.4 C.4.1.2.2)")
	}
	return nil
}

// leavesOf returns the leaves of a condition that is a leaf or an "and" of
// leaves, and refuses any other shape, naming it.
func leavesOf(n query.Node) ([]*query.Leaf, error) {
	switch x := n.(type) {
	case *query.Leaf:
		return []*query.Leaf{x}, nil
	case *query.And:
		out := make([]*query.Leaf, 0, len(x.Children))
		for _, c := range x.Children {
			l, ok := c.(*query.Leaf)
			if !ok {
				return nil, invalid("an identifier is an \"and\" of attributes; it has no nested " + shapeOf(c))
			}
			out = append(out, l)
		}
		return out, nil
	}
	return nil, invalid("an identifier is an \"and\" of attributes; it has no " + shapeOf(n))
}

// shapeOf names a node's kind for a refusal.
func shapeOf(n query.Node) string {
	switch n.(type) {
	case *query.Or:
		return "\"or\""
	case *query.Not:
		return "\"not\""
	case *query.Has:
		return "\"has\" or \"every\""
	case *query.And:
		return "group"
	}
	return "condition of this kind"
}

// keyOf maps one leaf onto a key, or refuses it naming its attribute.
func keyOf(l *query.Leaf) (Key, error) {
	name := query.FieldString(l.Field)
	if l.Field.Catalog != "" {
		return Key{}, invalid(name + " is a field of the archive's catalog; a node is asked by DICOM attributes only")
	}
	if len(l.Field.Path) != 1 || l.Field.Indexed || l.Field.Path[0].Creator != "" {
		return Key{}, invalid(name + ": a key is one attribute, not a sequence's, an index or a private creator's")
	}
	t := l.Field.Path[0].Tag
	vr := tag.Tag(t).GetVR()
	if !textVRs[vr] {
		return Key{}, invalid(name + " is not an attribute whose value is text, so it is no matching key")
	}
	if t == tagQueryRetrieveLevel || t == tagSpecificCharacterSet {
		return Key{}, invalid(name + " is set by the server")
	}
	refuse := func(why string) (Key, error) { return Key{}, invalid(name + ": " + why) }
	text := func(v query.Value) (string, bool) {
		switch v.Kind {
		case query.KindText, query.KindDate, query.KindTime, query.KindDateTime:
			if strings.ContainsAny(v.Text, `\`) {
				return "", false
			}
			return v.Text, true
		case query.KindNumber:
			return strconv.FormatFloat(v.Number, 'f', -1, 64), true
		}
		return "", false
	}
	k := Key{Tag: t, VR: vr}
	dated := vr == "DA" || vr == "TM" || vr == "DT"
	switch l.Op {
	case query.OpPresent:
		return k, nil
	case query.OpEqual:
		v, ok := text(l.Values[0])
		if !ok || v == "" {
			return refuse("its value is text without a backslash, a number, a date or a time; a date counted back from today has no form here")
		}
		if strings.ContainsAny(v, "*?") {
			return refuse("a value with * or ? is written with like")
		}
		if vr == "UI" && uid.Check(v) != nil {
			return refuse("its value is not a UID (PS3.5 9.1)")
		}
		k.Value = v
	case query.OpLike:
		if dated || vr == "UI" {
			return refuse("a date, a time or a UID is not matched by a pattern (PS3.4 C.2.2.2.4)")
		}
		v, ok := text(l.Values[0])
		if !ok {
			return refuse("its pattern is text without a backslash")
		}
		k.Value = v
	case query.OpIn:
		if vr != "UI" && vr != "CS" {
			return refuse("a list is matched only of UIDs or codes (PS3.4 C.2.2.2.2, C.2.2.2.8)")
		}
		vals := make([]string, len(l.Values))
		for i, v := range l.Values {
			s, ok := text(v)
			if !ok || s == "" || strings.ContainsAny(s, "*?") {
				return refuse("each value of the list is text without a backslash or a wildcard")
			}
			if vr == "UI" && uid.Check(s) != nil {
				return refuse("each value of the list is a UID (PS3.5 9.1)")
			}
			vals[i] = s
		}
		k.Value = strings.Join(vals, `\`)
	case query.OpGreaterEqual, query.OpLessEqual, query.OpBetween:
		if !dated {
			return refuse("a range matches only a date, a time or a date-time (PS3.4 C.2.2.2.5)")
		}
		lo, hi := "", ""
		var ok bool
		switch l.Op {
		case query.OpGreaterEqual:
			lo, ok = text(l.Values[0])
		case query.OpLessEqual:
			hi, ok = text(l.Values[0])
		default:
			if lo, ok = text(l.Values[0]); ok {
				hi, ok = text(l.Values[1])
			}
		}
		if !ok {
			return refuse("a range's ends are dates, times or date-times; a date counted back from today has no form here")
		}
		k.Value = lo + "-" + hi
	case query.OpLess, query.OpGreater:
		return refuse("a range of an identifier includes its ends (PS3.4 C.2.2.2.5); write >= or <=")
	default:
		return refuse("the operator " + l.Op.String() + " has no form in an identifier")
	}
	if len(k.Value) > query.MaxValueLength {
		return refuse("its value is too long")
	}
	return k, nil
}

// Dataset returns the request as a C-FIND identifier: each key, the
// Query/Retrieve Level, and Specific Character Set ISO_IR 192 when a value
// is not ASCII (PS3.5 6.1.2.3), so the node reads it as UTF-8.
func (r Request) Dataset() *dataset.Dataset {
	ds := dataset.NewDataset()
	ascii := true
	for _, k := range r.Keys {
		for i := 0; i < len(k.Value); i++ {
			if k.Value[i] >= 0x80 {
				ascii = false
			}
		}
	}
	if !ascii {
		_ = ds.Add(dataelem.NewDataElement(tag.Tag(tagSpecificCharacterSet), dataelem.CS, "ISO_IR 192"))
	}
	_ = ds.Add(dataelem.NewDataElement(tag.Tag(tagQueryRetrieveLevel), dataelem.CS, string(r.Level)))
	for _, k := range r.Keys {
		_ = ds.Add(dataelem.NewDataElement(tag.Tag(k.Tag), dataelem.VR(k.VR), k.Value))
	}
	return ds
}

// QIDO returns the request as QIDO-RS parameters (PS3.18 8.3.4): each key
// with a value as a matching parameter named by keyword, a list of UIDs
// and codes as values separated by "\" (multiple value matching, which a
// service may refuse), and every key asked for as includefield.
func (r Request) QIDO() (match map[string]string, include []string) {
	match = map[string]string{}
	for _, k := range r.Keys {
		name := tag.Tag(k.Tag).GetKeyword()
		if name == "" {
			name = hexTag(k.Tag)
		}
		include = append(include, name)
		switch {
		case k.Value == "":
		case k.VR == "UI":
			// A list of UIDs is separated by commas in a query string
			// (PS3.18 8.3.4.1, UID list matching), which every service
			// reads; a backslash is the identifier's form.
			match[name] = strings.ReplaceAll(k.Value, `\`, ",")
		default:
			match[name] = k.Value
		}
	}
	return match, include
}

// RetrieveIdentifier returns the identifier of a retrieve of one study
// (PS3.4 C.4.2.1.4.1, C.4.3.1.3.1): Study Root, the STUDY level and its
// Study Instance UID, the only key a study-level retrieve has.
func RetrieveIdentifier(studyUID string) *dataset.Dataset {
	ds := dataset.NewDataset()
	_ = ds.Add(dataelem.NewDataElement(tag.Tag(tagQueryRetrieveLevel), dataelem.CS, string(LevelStudy)))
	_ = ds.Add(dataelem.NewDataElement(tag.Tag(tagStudyInstanceUID), dataelem.UI, studyUID))
	return ds
}

// SeriesOfStudy returns the request of a study's series (SERIES level,
// PS3.4 C.6.2.1.3), built from the UID itself, never through a condition's
// text, so no value can change what is asked.
func SeriesOfStudy(studyUID string) Request {
	return Request{Level: LevelSeries, Keys: []Key{
		{Tag: tagStudyInstanceUID, VR: "UI", Value: studyUID},
		{Tag: tagSeriesInstanceUID, VR: "UI"},
	}}
}

// InstancesOfSeries returns the request of a series' instances (IMAGE
// level), built from the UIDs themselves.
func InstancesOfSeries(studyUID, seriesUID string) Request {
	return Request{Level: LevelImage, Keys: []Key{
		{Tag: tagSOPInstanceUID, VR: "UI"},
		{Tag: tagStudyInstanceUID, VR: "UI", Value: studyUID},
		{Tag: tagSeriesInstanceUID, VR: "UI", Value: seriesUID},
	}}
}
