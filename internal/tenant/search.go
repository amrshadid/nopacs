// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
)

// MaxFacetValues is the most distinct values a facet answers; a facet of an
// attribute with more gives the most frequent of them.
const MaxFacetValues = 1000

// Searching is a tenant's search over its catalog: the condition language
// that routing shares (package query) compiled to the search tables (package
// search), which the same transactions that write the catalog keep right.
type Searching interface {
	// Search answers a search. It is refused as Invalid when the condition
	// names a field the search tables do not hold, compares it with a
	// value of another type, or is served by no index (an "and" is served
	// when one child is, an "or" when every child is, and a negation alone
	// never); as a precondition failure when it names an attribute still
	// being filled for the series already archived (SearchAttributeState),
	// or lists instances or reaches them (has instance) while the instance
	// rows are still being built (SearchInstanceRows).
	// The page is of the rows of the condition's level in order of their
	// ids, or in SearchQuery.Order, a keyset cursor resuming after the
	// last, so a row archived or removed meanwhile neither shifts a page
	// nor repeats a row. An order is refused as Invalid when a field does
	// not sort at the level (query.Registry.ResolveOrder), and as a
	// precondition failure when the database must sort the matches and
	// they are more than SearchQuery.SortRows.
	Search(ctx context.Context, q SearchQuery) (SearchResult, error)
	// SearchAttributes lists each attribute the search tables hold and
	// whether its column is filled for every series. The instance rows'
	// state (search.InstanceRows), kept beside them, is not an attribute's
	// and is not listed.
	SearchAttributes(ctx context.Context) ([]SearchAttributeState, error)
	// SearchInstanceRows says whether every instance has its row of the
	// instance search table: Field is search.InstanceRows, Ready false
	// while a search backfill still reads the instances archived before the
	// rows were kept, SeriesSkipped the series its last fill could not read.
	SearchInstanceRows(ctx context.Context) (SearchAttributeState, error)
}

// SearchQuery is a search.
type SearchQuery struct {
	// Level is the level whose rows are listed: patient, study, series or
	// instance.
	Level query.Level
	// Condition is the checked condition (query.Parse), nil for every row.
	Condition query.Node
	// StudyUID, when not empty, keeps only the series of the study with
	// this Study Instance UID, as an addition to Condition that needs no
	// index (the study is found by its unique UID). Only a search of
	// series takes it. It is how a search of the series of one study (PS3.18
	// 10.6) reads the same rows as the search service.
	StudyUID string
	// Page bounds the answer.
	Page master.Page
	// Count asks how many rows match, counted up to CountRows.
	Count bool
	// Facet, when not nil, asks for the distinct values of this field of
	// the rows that match with how many rows have each; the field must be
	// held at Level.
	Facet *query.Field
	// CountRows bounds the rows a count or a facet reads (the setting
	// search.facet-rows): a count that reaches it says so and stops, and a
	// facet of more rows is refused with the bound. It is at least one.
	CountRows int64
	// Order, when not empty, sorts the rows by up to query.MaxOrderFields
	// fields (query.ParseOrder), each held once at Level, ascending or
	// descending, an absent value last either way, then by the row's id the
	// first field's way; empty, the rows come by id. The page token is bound
	// to the order as query.PrintOrder writes it resolved, so a token of
	// another order is refused. An order of one field that has an index on
	// (field, id) (search.OrderIndexes), with no condition or one comparing
	// only that field, is read from the index whatever the tenant's size;
	// any other is sorted by the database, which the first page bounds by
	// SortRows. A field still being filled for the series already archived
	// is refused as a condition naming it is.
	Order []query.OrderField
	// SortRows bounds the rows a search the database must sort may match
	// (the setting search.sort-rows): the first page counts them up to it
	// and refuses a search of more; the later pages count nothing again. It
	// is at least one.
	SortRows int64
	// OrderCheck asks only whether the tenant can sort by Order: the order is
	// resolved and the fields it names are checked as a search checks them
	// (an unknown or multi-valued field, one still being filled), and
	// nothing is counted, sorted or read, so a search of any number of
	// matches passes. The result holds no row.
	OrderCheck bool
	// Fields, when not empty, asks for the values the search tables hold
	// of each row of the page: the fields (as a condition names them) held
	// at Level or at a level above it. They come back in SearchResult.Values.
	// A field that is not a search field, or is held below Level, is Invalid.
	Fields []string
	// Hide keeps from the search every series with a file archived as
	// received, and every study with such a series, so what a condition
	// matches says nothing of a value read from those files: for a caller
	// that may not learn the original values. A patient with no study
	// left is hidden too, and one with some is answered the totals of
	// those studies alone; a series' fields of a study archived as
	// received are left out of its Values. An instance is hidden with its
	// series: every instance of a series holding one archived as received.
	Hide bool
	// HideMixed, with Hide, keeps from a search of series those archived
	// de-identified in a study that holds another as received: for an answer
	// that gives the study's values beside the series'. Without it such a
	// series is found, its study's fields left out of its Values.
	HideMixed bool
	// Newest lists the rows by id from the highest, the one archived last,
	// down. It is refused as Invalid with an Order, which says its own way.
	Newest bool
	// Now is when the search runs: relative dates count back from its day.
	Now time.Time
	// PatientFloor, when above zero, asks how many patients the rows a count
	// or a facet counts belong to, each counted up to it: the matches'
	// (SearchResult.PatientCount, with Count) and each facet value's
	// (FacetCount.Patients). A caller that answers a count smaller than a
	// few patients only as "fewer than" the floor (a masked key's search
	// through the mask) needs no more than to know whether it is reached,
	// so no count of distinct patients reads past it but a facet's, which
	// counts them per value in the facet's one read.
	PatientFloor int64
}

// SearchResult is the answer to a search: the rows of the page, of the
// level asked.
type SearchResult struct {
	// Patients, Studies, Series or Instances hold the page, whichever Level
	// names.
	Patients  []CatalogPatient
	Studies   []CatalogStudy
	Series    []CatalogSeries
	Instances []SearchInstance
	// Values holds, when SearchQuery.Fields asked, one entry for each row of
	// the page, in its order.
	Values []SearchValues
	// Topics holds, for a page of patients, studies or series, one entry for
	// each row of the page, in its order: the row's own topics, in order of
	// name, none for a row that holds none. A page of instances has none: an
	// instance holds no topic.
	Topics [][]string
	// Next is the cursor of the next page, empty after the last.
	Next string
	// Total is how many rows match, when counted. AtLeast says the count
	// stopped at SearchQuery.CountRows: more rows match.
	Total   int64
	Counted bool
	AtLeast bool
	// PatientCount is how many patients the matches belong to, counted up
	// to SearchQuery.PatientFloor, when a count with a floor was asked;
	// zero otherwise.
	PatientCount int64
	// Facet holds, when asked, the distinct values and their counts, the
	// most frequent first, with the rows that have no value of the field
	// counted under NoValue (WithNoValue).
	Facet []FacetCount
}

// SearchInstance is an instance as a search of instances answers it: where
// it is, its identifiers as archived, and what the catalog keeps of its
// file.
type SearchInstance struct {
	// SeriesID, StudyID and PatientID are the stable ids of its series and
	// the rows above it (catalog_ids.go).
	SeriesID, StudyID, PatientID string
	// PatientLabel, StudyLabel and SeriesLabel place it.
	PatientLabel, StudyLabel, SeriesLabel string
	// SeriesUID is its series' Series Instance UID, as received.
	SeriesUID string
	// SOPInstanceUID is its SOP Instance UID, as archived.
	SOPInstanceUID string
	// SOPClassUID is its SOP Class UID, empty when its row holds none.
	SOPClassUID string
	// InstanceNumber is its Instance Number, when HasInstanceNumber: a
	// value its row holds that is an integer.
	InstanceNumber    int64
	HasInstanceNumber bool
	// Size is the bytes of its file, as archived.
	Size int64
	// Archived is when its file was archived.
	Archived time.Time
}

// SearchValues are the values the search tables hold of one row, by field:
// each text as its column holds it, a number written in its shortest exact
// form, a timestamp as RFC 3339 text in UTC to the microsecond (the same
// from either database). A field the row has no value for is absent; a field with several
// values lists them in the order the file wrote them, an empty value between
// two others as "" so each keeps its place, and a person's name whole, its
// component groups joined by "=" (PS3.5 6.2.1.2).
type SearchValues map[string][]string

// FacetCount is one value of a facet and how many rows have it.
type FacetCount struct {
	// Value is the value as written in the search table: a number or a
	// date in the form of its column; NoValue for the rows without one.
	Value string
	// Count is how many rows have it.
	Count int64
	// Patients is how many patients those rows belong to, when the search
	// asked with SearchQuery.PatientFloor; zero otherwise.
	Patients int64
}

// NoValue is the value a facet counts the rows without a value of its field
// under, whatever the field's kind: an attribute the row's file does not
// hold, a catalog field left empty, or a multi-valued attribute with no
// value. So a facet's counts add up to the rows that match, a row with
// several values of a multi-valued field counting once under each.
const NoValue = ""

// WithNoValue returns a facet's values, the most frequent first, with the
// rows without a value (missing of them, none when 0) as one more value,
// NoValue, in its place by its count (before the values of the same count),
// at most MaxFacetValues in all.
func WithNoValue(facet []FacetCount, missing int64) []FacetCount {
	return WithNone(facet, FacetCount{Value: NoValue, Count: missing})
}

// WithNone is WithNoValue for the rows without a value counted as none, its
// Value set to NoValue and its Patients kept: none.Count of them, none when
// 0.
func WithNone(facet []FacetCount, none FacetCount) []FacetCount {
	missing := none.Count
	if missing <= 0 {
		return facet
	}
	i := 0
	for i < len(facet) && facet[i].Count > missing {
		i++
	}
	out := make([]FacetCount, 0, len(facet)+1)
	out = append(out, facet[:i]...)
	out = append(out, FacetCount{Value: NoValue, Count: missing, Patients: none.Patients})
	out = append(out, facet[i:]...)
	if len(out) > MaxFacetValues {
		out = out[:MaxFacetValues]
	}
	return out
}

// SearchAttributeState says whether the search tables' column of an
// attribute is filled for every series.
type SearchAttributeState struct {
	// Field is the attribute's keyword.
	Field string
	// Ready is false while the series archived before the attribute was
	// added are still being filled.
	Ready bool
	// SeriesSkipped is how many series the last backfill that covered the
	// attribute could not read (their metadata was missing or not in its
	// form), which keep no value for it: a fill that ended partial is
	// visible here. Zero for an attribute no backfill covered.
	SeriesSkipped int64
}
