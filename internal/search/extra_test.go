// SPDX-License-Identifier: Apache-2.0

package search

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/query"
)

// TestCheckExtraRefusals guards the rules of what may be added as an extra
// attribute: each refusal names its rule, and an attribute the search can
// name already is refused as built in (ErrExtraBuiltIn), never as a rule.
func TestCheckExtraRefusals(t *testing.T) {
	for _, c := range []struct {
		text, want string
		builtIn    bool
	}{
		{"NoSuchKeyword", "not a keyword or a tag", false},
		{"(0018,FFF0)", "names by a keyword", false},
		{"(0019,1000)", "public attribute", false},
		{`(0019,"ACME",10)`, "public attribute", false},
		{"ReferencedImageSequence", "a sequence (SQ)", false},
		{"ReferencedImageSequence.ReferencedSOPInstanceUID", "named alone", false},
		{"ImageType[0]", "named alone", false},
		{"PixelData", "binary or bulk data", false},
		{"(6000,3000)", "binary or bulk data", false},
		{"RedPaletteColorLookupTableData", "binary or bulk data", false},
		{"FrameIncrementPointer", "AT holds the tag", false},
		{"(0008,0000)", "group length", false},
		{"TransferSyntaxUID", "file meta", false},
		{"study.date", "catalog field", false},
		{"Modality", "the search tables hold it", true},
		{"(0008,0060)", "the search tables hold it", true},
		{"PatientName", "the search tables hold it", true},
		{"StudyInstanceUID", "another name of a field", true},
		{"InstanceNumber", "instance's search row", true},
		{"SOPInstanceUID", "instance's search row", true},
	} {
		_, err := CheckExtra(c.text)
		switch {
		case err == nil:
			t.Errorf("%s: taken", c.text)
		case !strings.Contains(err.Error(), c.want):
			t.Errorf("%s: %v, want it to name %q", c.text, err, c.want)
		case errors.Is(err, ErrExtraBuiltIn) != c.builtIn:
			t.Errorf("%s: built in %v, want %v", c.text, errors.Is(err, ErrExtraBuiltIn), c.builtIn)
		}
	}
}

// TestCheckExtraKinds guards the kind an extra attribute takes from its VR
// in the data dictionary (PS3.6, PS3.5 6.2), named by keyword or by tag,
// and the keyword it is kept under.
func TestCheckExtraKinds(t *testing.T) {
	for _, c := range []struct{ text, keyword, kind string }{
		{"ContrastBolusAgent", "ContrastBolusAgent", KindText},
		{"(0018,0010)", "ContrastBolusAgent", KindText},
		{"PatientWeight", "PatientWeight", KindNumber},
		{"SmallestImagePixelValue", "SmallestImagePixelValue", KindNumber},
		{"ContrastBolusStartTime", "ContrastBolusStartTime", KindTime},
		{"InstanceCreationDate", "InstanceCreationDate", KindDate},
		{"FrameAcquisitionDateTime", "FrameAcquisitionDateTime", KindDateTime},
		{"FrameOfReferenceUID", "FrameOfReferenceUID", KindUID},
		{"ReferringPhysicianName", "ReferringPhysicianName", KindPersonName},
		{"ConversionType", "ConversionType", KindCode},
		{"ImageComments", "ImageComments", KindText},
	} {
		x, err := CheckExtra(c.text)
		if err != nil {
			t.Errorf("%s: %v", c.text, err)
			continue
		}
		if x.Keyword != c.keyword || x.Kind != c.kind || x.No != 0 || x.State != "" {
			t.Errorf("%s: %+v, want %s of kind %s", c.text, x, c.keyword, c.kind)
		}
	}
}

// TestRegistryWithExtras guards the registry of a tenant with extra
// attributes: each it may search is a column of the shared values table
// under its own number, of its kind's type, folded for text, a UID compared
// exactly; one being removed is no field at all; and the built-in registry
// is the one with none.
func TestRegistryWithExtras(t *testing.T) {
	extras := []Extra{
		{No: 1, Keyword: "ContrastBolusAgent", Kind: KindText, State: ExtraReady},
		{No: 2, Keyword: "PatientWeight", Kind: KindNumber, State: ExtraBuilding},
		{No: 3, Keyword: "FrameOfReferenceUID", Kind: KindUID, State: ExtraReady},
		{No: 4, Keyword: "ImageComments", Kind: KindText, State: ExtraRemoving},
	}
	r, err := RegistryWith(extras)
	if err != nil {
		t.Fatal(err)
	}
	col := func(kw string) (query.Column, bool) {
		f, err := query.ParseField(kw)
		if err != nil {
			t.Fatal(err)
		}
		return r.ColumnAt(f, query.LevelSeries)
	}
	if c, ok := col("ContrastBolusAgent"); !ok || c.Values != ExtraTable || c.Pick != 1 || c.PickColumn != ExtraPick || c.Folded != "folded" ||
		c.Exact != "value" || c.Type != query.TypeText {
		t.Errorf("ContrastBolusAgent is %+v", c)
	}
	if c, ok := col("PatientWeight"); !ok || c.Exact != "number" || c.Type != query.TypeNumber || c.Folded != "" || c.Pick != 2 {
		t.Errorf("PatientWeight is %+v", c)
	}
	if c, ok := col("FrameOfReferenceUID"); !ok || !c.UID || c.Folded != "" || c.Pick != 3 {
		t.Errorf("FrameOfReferenceUID is %+v", c)
	}
	if _, ok := col("ImageComments"); ok {
		t.Error("an attribute being removed is a field of the registry")
	}
	if _, ok := col("Modality"); !ok {
		t.Error("the built-in fields are lost")
	}
	again, err := RegistryWith(extras)
	if err != nil || again != r {
		t.Errorf("the same attributes built another registry (%v)", err)
	}
	if none, err := RegistryWith(extras[3:]); err != nil || none != Registry() {
		t.Errorf("a tenant whose only attribute is being removed has not the built-in registry (%v)", err)
	}
	if _, err := RegistryWith([]Extra{{No: 33, Keyword: "ImageComments", Kind: KindText, State: ExtraReady}}); err == nil {
		t.Error("a number past the bound was taken")
	}
}

// TestUsableExtras guards a tenant holding extra attributes a later release
// made built in, one of the series row and one of the instance rows: with
// the first the registry cannot be built (the name would be held twice), so
// every search of the tenant would fail; split out, the registry of the
// others is built, each keyword then naming the built-in field. The instance
// attribute is dropped too, as an add of it is refused: the series' file
// with the lowest UID would answer for one instance only.
func TestUsableExtras(t *testing.T) {
	kept := Extra{No: 1, Keyword: "ContrastBolusAgent", Kind: KindText, State: ExtraReady}
	series := Extra{No: 2, Keyword: "Modality", Kind: KindCode, State: ExtraReady}
	instance := Extra{No: 3, Keyword: "InstanceNumber", Kind: KindNumber, State: ExtraBuilding}
	if _, err := RegistryWith([]Extra{kept, series}); err == nil {
		t.Fatal("a registry was built with Modality twice: the case proves nothing")
	}
	usable, dropped := UsableExtras([]Extra{kept, series, instance})
	if len(usable) != 1 || usable[0] != kept || len(dropped) != 2 || dropped[0] != series || dropped[1] != instance {
		t.Fatalf("UsableExtras gives %+v and drops %+v, want only %s kept", usable, dropped, kept.Keyword)
	}
	r, err := RegistryWith(usable)
	if err != nil {
		t.Fatal(err)
	}
	for kw, level := range map[string]query.Level{"ContrastBolusAgent": query.LevelSeries, "Modality": query.LevelSeries, "InstanceNumber": query.LevelInstance} {
		f, err := query.ParseField(kw)
		if err != nil {
			t.Fatal(err)
		}
		c, ok := r.ColumnAt(f, level)
		if !ok {
			t.Errorf("%s is no field of the registry", kw)
			continue
		}
		if extra := c.Values == ExtraTable; extra != (kw == kept.Keyword) {
			t.Errorf("%s answers from the extra attributes' table %v", kw, extra)
		}
	}
}

// TestExtractExtras guards the values an extra attribute is held by, read
// from a header as the metadata file keeps it: in the file's order, a
// number as the shortest text of its value, a name whole, a value not of
// the type or past the byte bound kept as "" in its place, the empty ones at
// the end left out, at most MaxExtraValues; and a cell, empty, for each
// attribute the header lacks.
func TestExtractExtras(t *testing.T) {
	long := strings.Repeat("x", MaxExtraValueBytes+1)
	many := make([]string, MaxExtraValues+5)
	for i := range many {
		many[i] = `"V"`
	}
	js := []byte(`{
		"00180010": {"vr": "LO", "Value": ["Omnipaque 350"]},
		"00101030": {"vr": "DS", "Value": [72.50]},
		"00280030": {"vr": "DS", "Value": [0.5, 0.25]},
		"00080090": {"vr": "PN", "Value": [{"Alphabetic": "Smith^John", "Ideographic": "スミス^ジョン"}]},
		"00204000": {"vr": "LT", "Value": ["` + long + `"]},
		"00181030": {"vr": "LO", "Value": [` + strings.Join(many, ",") + `]},
		"00080012": {"vr": "DA", "Value": ["2024-13-99"]}
	}`)
	extras := []Extra{
		{No: 1, Keyword: "ContrastBolusAgent", Kind: KindText},
		{No: 2, Keyword: "PatientWeight", Kind: KindNumber},
		{No: 3, Keyword: "PixelSpacing", Kind: KindNumber},
		{No: 4, Keyword: "ReferringPhysicianName", Kind: KindPersonName},
		{No: 5, Keyword: "ImageComments", Kind: KindText},
		{No: 6, Keyword: "ProtocolName", Kind: KindText},
		{No: 7, Keyword: "InstanceCreationDate", Kind: KindDate},
		{No: 8, Keyword: "FrameOfReferenceUID", Kind: KindUID},
	}
	// ProtocolName is a built-in attribute; read here only as a long list.
	got := ExtractExtras(js, extras)
	want := map[string][]string{
		"ContrastBolusAgent":     {"Omnipaque 350"},
		"PatientWeight":          {"72.5"},
		"PixelSpacing":           {"0.5", "0.25"},
		"ReferringPhysicianName": {"Smith^John=スミス^ジョン"},
		"ImageComments":          nil,
		"InstanceCreationDate":   nil,
		"FrameOfReferenceUID":    nil,
	}
	for kw, w := range want {
		c, ok := got[kw]
		if !ok || !slices.Equal(c.Texts, w) {
			t.Errorf("%s: %q (present %v), want %q", kw, c.Texts, ok, w)
		}
	}
	if n := len(got["ProtocolName"].Texts); n != MaxExtraValues {
		t.Errorf("a list of %d values kept %d, want %d", len(many), n, MaxExtraValues)
	}
	if len(got) != len(extras) {
		t.Errorf("%d cells for %d attributes", len(got), len(extras))
	}
	if bad := ExtractExtras([]byte("not json"), extras[:2]); len(bad) != 2 || len(bad["ContrastBolusAgent"].Texts) != 0 {
		t.Errorf("a header that cannot be read gives %v", bad)
	}
}

// TestExtraValues guards the rows of ExtraTable an attribute's cell gives:
// one per value that is not empty in its place, a name one per component
// group, text folded, a number in its number column, a UID unfolded.
func TestExtraValues(t *testing.T) {
	name := ExtraValues(Extra{No: 4, Keyword: "ReferringPhysicianName", Kind: KindPersonName}, Cell{Texts: []string{"Smith^John=スミス^ジョン", "", "Doe^Jane"}})
	if len(name) != 3 || name[0].Group != 0 || name[1].Group != 1 || name[1].Place != 0 || name[2].Place != 2 || name[0].Folded != query.Fold("Smith^John") {
		t.Errorf("a name's rows: %+v", name)
	}
	num := ExtraValues(Extra{No: 2, Keyword: "PixelSpacing", Kind: KindNumber}, Cell{Texts: []string{"0.5", "0.25"}})
	if len(num) != 2 || num[1].Number != 0.25 || num[1].Folded != nil || num[1].Value != "0.25" {
		t.Errorf("a number's rows: %+v", num)
	}
	uid := ExtraValues(Extra{No: 3, Keyword: "FrameOfReferenceUID", Kind: KindUID}, Cell{Texts: []string{"1.2.3"}})
	if len(uid) != 1 || uid[0].Folded != nil || uid[0].Number != nil {
		t.Errorf("a UID's rows: %+v", uid)
	}
	if args := num[0].Args(); len(args) != 6 || args[0] != 2 || args[4] != nil {
		t.Errorf("the arguments of a row: %v", args)
	}
}
