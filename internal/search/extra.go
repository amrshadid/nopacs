// SPDX-License-Identifier: Apache-2.0

package search

import (
	"errors"
	"strconv"
	"strings"
	"sync"

	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/query"
)

// A tenant's extra attributes: DICOM attributes outside the built-in list
// that a tenant's admin adds to what its searches can name. Each is held as
// rows of one table shared by every extra attribute (ExtraTable), one row per
// value, under the attribute's number (1 to MaxExtras), so adding one changes
// no schema and every tenant keeps the same tables. Like the built-in row it
// is read from the series' file with the lowest SOP Instance UID, and like a
// multi-valued attribute a leaf holds when one of its values matches.

// The names and bounds of the extra attributes.
const (
	// ExtraTable holds the values of every extra attribute of the tenant,
	// one row per value (a person's name one per component group), keyed
	// by the series, the attribute's number, the value's place and group.
	ExtraTable = "series_search_extra"
	// ExtraDefinitions lists the tenant's extra attributes: number,
	// keyword, kind and state.
	ExtraDefinitions = "search_extra_attributes"
	// ExtraPick is the column of ExtraTable holding the attribute's number,
	// which leads each of its indexes (query.Column.PickColumn).
	ExtraPick = "attr_no"
	// MaxExtras is the most extra attributes a tenant holds: each costs
	// about 150 to 250 bytes per series with its indexes, so 32 over a
	// million series is several gigabytes already.
	MaxExtras = 32
	// MaxExtraValues is the most values a series keeps of one extra
	// attribute; the rest are dropped.
	MaxExtraValues = 64
	// MaxExtraValueBytes is the longest value kept: a longer one is held as
	// absent, as one not of the attribute's type is. No value a standard
	// VR this list takes allows is longer but UT, UC and UR text, which a
	// search compares by its start or whole, never by kilobytes of it, and
	// the indexes over the value refuse an entry past a few kilobytes on
	// Postgres.
	MaxExtraValueBytes = 1024
)

// The states of an extra attribute.
const (
	// ExtraBuilding is an attribute added to a tenant holding series, whose
	// values a search backfill is still filling: a search naming it is
	// refused, since it would answer from a part of the series.
	ExtraBuilding = "building"
	// ExtraReady is an attribute every series holds its rows of.
	ExtraReady = "ready"
	// ExtraRemoving is an attribute being removed: no search names it, no
	// archive writes it, and its rows are deleted in pages.
	ExtraRemoving = "removing"
)

// Extra is one extra attribute of a tenant.
type Extra struct {
	// No is its number among the tenant's extra attributes, 1 to MaxExtras:
	// the rows of ExtraTable holding its values carry it. A number is free
	// again once a removal has deleted every row.
	No int
	// Keyword is the attribute's keyword in the data dictionary (PS3.6), as
	// a condition names it.
	Keyword string
	// Kind is its kind (KindText, KindCode, KindPersonName, KindNumber,
	// KindDate, KindTime, KindDateTime, KindUID), from its VR.
	Kind string
	// State is ExtraBuilding, ExtraReady or ExtraRemoving.
	State string
}

// ErrExtraBuiltIn is in the chain of an attribute refused as an extra one
// because the search tables hold it already, or a condition names it by an
// alias: it is searchable without being added.
var ErrExtraBuiltIn = errors.New("the attribute is built in")

// CheckExtra reads an attribute named by its keyword or its tag
// ("ContrastBolusAgent", "(0018,0010)") and returns it as an extra attribute
// of its kind, its number and state unset; or an error naming the rule it
// breaks: an attribute of the data dictionary, public, named alone (no
// sequence path, no value index), not in the file meta information or a
// group length, with a keyword, not a sequence (SQ), not of a binary or bulk
// VR (OB, OD, OF, OL, OV, OW, UN) or a tag value (AT), and not one the search
// tables hold already, an alias names, or each instance's search row holds
// (ErrExtraBuiltIn). The kind is read
// from the VR (PS3.5 6.2): DA a date, TM a time, DT a date and time, IS, DS,
// FL, FD, SS, US, SL, UL, SV and UV a number, UI a UID, PN a person's name,
// CS a code, every other VR text; a VR the dictionary gives as a choice ("US
// or SS") is a number when each choice is.
func CheckExtra(text string) (Extra, error) {
	f, err := query.ParseField(text)
	if err != nil {
		return Extra{}, errors.New("the attribute is not a keyword or a tag the data dictionary knows: " + err.Error())
	}
	if f.Catalog != "" {
		return Extra{}, errors.New("the attribute names a catalog field, which is searchable already")
	}
	if len(f.Path) != 1 || f.Indexed {
		return Extra{}, errors.New("an extra attribute is one attribute of the series' file, named alone: no sequence path and no value index")
	}
	s := f.Path[0]
	if s.Creator != "" || (s.Tag>>16)%2 == 1 {
		return Extra{}, errors.New("an extra attribute is a public attribute: a private one means what its creator says it means, which the data dictionary does not")
	}
	t := tag.Tag(s.Tag)
	switch {
	case s.Tag>>16 <= 0x0002:
		return Extra{}, errors.New("an extra attribute is one of the data set: a command or file meta element is not kept in a series' header")
	case t.IsGroupLength():
		return Extra{}, errors.New("an extra attribute holds a value of the series: a group length holds the length of its group")
	}
	kw := t.GetKeyword()
	vr := t.GetVR()
	if kw == "" || vr == "" {
		return Extra{}, errors.New("an extra attribute is one the data dictionary names by a keyword; this tag has none")
	}
	kind, err := extraKind(vr)
	if err != nil {
		return Extra{}, err
	}
	// The instance search rows hold what varies inside a series, each
	// instance its own value, and the instance's own UID: the series'
	// lowest-UID file would answer for one of them only.
	if s.Tag == 0x00080018 {
		return Extra{}, errBuiltIn(kw, "each instance's search row holds it")
	}
	for _, a := range instanceAttributes {
		if a.Tag() == s.Tag {
			return Extra{}, errBuiltIn(kw, "each instance's search row holds it")
		}
	}
	reg := Registry()
	if len(reg.Levels(f)) > 0 {
		return Extra{}, errBuiltIn(kw, "the search tables hold it already")
	}
	if _, ok := reg.Alias(f); ok {
		return Extra{}, errBuiltIn(kw, "a condition names it already, as another name of a field the search tables hold")
	}
	return Extra{Keyword: query.FieldString(f), Kind: kind}, nil
}

// errBuiltIn returns the error of an attribute the search can name already.
func errBuiltIn(keyword, why string) error {
	return &builtIn{keyword: keyword, why: why}
}

// builtIn is an attribute refused as an extra one because the search can
// name it already. It wraps ErrExtraBuiltIn.
type builtIn struct{ keyword, why string }

func (e *builtIn) Error() string { return e.keyword + " is built in: " + e.why }
func (e *builtIn) Unwrap() error { return ErrExtraBuiltIn }

// extraKind returns the kind of an extra attribute of a VR, or why the VR is
// refused.
func extraKind(vr string) (string, error) {
	choices := strings.Split(vr, " or ")
	numbers := 0
	for _, c := range choices {
		switch c {
		case "SQ":
			return "", errors.New("an extra attribute holds values a search compares: a sequence (SQ) holds items, each a data set; name the attribute inside it in a condition's path instead")
		case "OB", "OD", "OF", "OL", "OV", "OW", "UN":
			return "", errors.New("an extra attribute holds values a search compares: " + vr + " holds binary or bulk data")
		case "AT":
			return "", errors.New("an extra attribute holds values a search compares: AT holds the tag of another attribute")
		case "IS", "DS", "FL", "FD", "SS", "US", "SL", "UL", "SV", "UV":
			numbers++
		}
	}
	if numbers > 0 {
		if numbers != len(choices) {
			return "", errors.New("an extra attribute has one kind: " + vr + " may hold numbers or something else")
		}
		return KindNumber, nil
	}
	switch vr {
	case "DA":
		return KindDate, nil
	case "TM":
		return KindTime, nil
	case "DT":
		return KindDateTime, nil
	case "UI":
		return KindUID, nil
	case "PN":
		return KindPersonName, nil
	case "CS":
		return KindCode, nil
	}
	return KindText, nil
}

// Type returns the type of the extra attribute's values.
func (x Extra) Type() query.ColumnType {
	switch x.Kind {
	case KindNumber:
		return query.TypeNumber
	case KindDate:
		return query.TypeDate
	case KindTime:
		return query.TypeTime
	case KindDateTime:
		return query.TypeDateTime
	}
	return query.TypeText
}

// folded reports whether the attribute keeps its values folded too: text,
// codes and names, compared without case and accents; a UID has none to
// fold.
func (x Extra) folded() bool {
	return x.Type() == query.TypeText && x.Kind != KindUID
}

// Field returns the attribute as a condition's field.
func (x Extra) Field() query.Field {
	f, err := query.ParseField(x.Keyword)
	if err != nil {
		// A keyword is stored only once CheckExtra has read it.
		return query.Field{}
	}
	return f
}

// Column returns the registry's column of the attribute: its values in
// ExtraTable under its number, in the exact column of its type (the number,
// or the text) and, for text, the folded column, each served by an index
// that begins with the number. No trigram index is kept over them: contains,
// words and a pattern that starts with a wildcard are refused on an extra
// attribute.
func (x Extra) Column() query.Column {
	c := query.Column{Field: x.Keyword, Level: query.LevelSeries, Type: x.Type(), Exact: "value", Index: query.IndexExact,
		Values: ExtraTable, PickColumn: ExtraPick, Pick: x.No, UID: x.Kind == KindUID}
	if x.Type() == query.TypeNumber {
		c.Exact = "number"
	}
	if x.folded() {
		c.Folded, c.Index = "folded", query.IndexExact|query.IndexFolded
	}
	return c
}

// Searchable reports whether a condition may name the attribute: one being
// removed is gone from the registry at once.
func (x Extra) Searchable() bool { return x.State == ExtraBuilding || x.State == ExtraReady }

// Written reports whether the archive writes the attribute's values: one
// being filled or ready, never one being removed.
func (x Extra) Written() bool { return x.Searchable() }

// The registries of the built-in fields with a tenant's extra attributes,
// by the extra attributes they hold (extraKey). The number of tenants, and
// the changes of their attributes, bound how many there are; past
// maxRegistries the cache is emptied rather than grown.
var (
	registriesMu sync.Mutex
	registries   = map[string]*query.Registry{}
)

// maxRegistries is the most registries with extra attributes kept.
const maxRegistries = 1024

// UsableExtras splits a tenant's extra attributes into those a registry can
// hold and those it cannot: one the rules of CheckExtra no longer pass, such
// as an attribute a later release made built in (a column of the series row
// or of the instance rows), whose name the registry would hold twice. A
// search of the tenant keeps working without it, and a condition naming its
// keyword names the built-in field, which holds the same attribute.
func UsableExtras(extras []Extra) (usable, dropped []Extra) {
	for _, x := range extras {
		if _, err := CheckExtra(x.Keyword); err != nil {
			dropped = append(dropped, x)
			continue
		}
		usable = append(usable, x)
	}
	return usable, dropped
}

// RegistryWith returns the registry of every built-in field and each extra
// attribute a search may name (Extra.Searchable), each a column of its own
// number (Extra.Column): what a search of a tenant with those extra
// attributes compiles with. With none it is Registry. Registries are kept by
// the extra attributes they hold, so a tenant's searches build one only
// when its attributes change.
func RegistryWith(extras []Extra) (*query.Registry, error) {
	var cols []query.Column
	var key strings.Builder
	for _, x := range extras {
		if !x.Searchable() {
			continue
		}
		if x.No < 1 || x.No > MaxExtras {
			return nil, errors.New("search: extra attribute " + x.Keyword + " has a number outside 1 to " + strconv.Itoa(MaxExtras))
		}
		cols = append(cols, x.Column())
		key.WriteString(strconv.Itoa(x.No) + " " + x.Keyword + " " + x.Kind + ";")
	}
	if len(cols) == 0 {
		return Registry(), nil
	}
	registriesMu.Lock()
	defer registriesMu.Unlock()
	if r, ok := registries[key.String()]; ok {
		return r, nil
	}
	r, err := query.NewRegistry(searchTables(), append(builtinColumns(), cols...), registryAliases()...)
	if err != nil {
		return nil, err
	}
	if len(registries) >= maxRegistries {
		registries = map[string]*query.Registry{}
	}
	registries[key.String()] = r
	return r, nil
}
