// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"time"
	"unicode/utf8"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
)

// The catalog's reads: its patients, studies and series listed and got by
// their labels, and the instances a series holds. Each list answers only the
// combinations of filters and order that an index of the tenant's database
// serves in that order, which each filter's Validate states; any other is
// Invalid, with a message naming the ones served, never answered by
// reading a table. So a page costs about the same at ten thousand rows as
// at a hundred million.
//
// Every list is paged by an opaque cursor that holds the position of the
// last row answered (its order's key, then the row's own id, so the order
// is total) and is bound to the list, its filter, its order and the
// tenant. A page resumes exactly after that row however many rows are
// archived meanwhile: a row archived after the first page appears on a
// later page only if it sorts after the rows already answered.

// CatalogOrder is the order a catalog list answers in.
type CatalogOrder int

// The orders.
const (
	// OrderNewest is newest first: by the time the row was first archived,
	// latest first, then by the row's id, highest first. The zero value,
	// which a list takes when none is asked for.
	OrderNewest CatalogOrder = iota
	// OrderLabel is parent first: by the folded label of the patient, then
	// of the study, then of the series, down to the level listed, each in
	// byte order. Folded labels are unique at each level (label.Fold), so
	// the order is total.
	OrderLabel
	// OrderStudyDate lists studies by study date, latest first, then by
	// id, highest first. Studies with no study date are not listed in it.
	OrderStudyDate
	// OrderSeriesDescription lists series by their folded series
	// description (FoldDescription), in byte order, then by id, lowest
	// first. Series with no series description are not listed in it.
	OrderSeriesDescription
	// OrderVisit lists one patient's studies in the order they were
	// performed: by study date, earliest first, studies with no study date
	// before every dated one, then by the time each was first archived,
	// then by id. The catalog keeps no study time, so two studies of one
	// date fall to the order they reached the archive. A study's place in
	// it, from 1, is its CatalogStudy.VisitIndex.
	OrderVisit
)

// String names the order, as a list's binding and an audit entry's
// details write it.
func (o CatalogOrder) String() string {
	switch o {
	case OrderNewest:
		return "newest"
	case OrderLabel:
		return "label"
	case OrderStudyDate:
		return "study_date"
	case OrderSeriesDescription:
		return "series_description"
	case OrderVisit:
		return "visit"
	}
	return "unknown"
}

// TimeRange keeps the rows first archived at or after Start and before
// End; a zero bound is no bound.
type TimeRange struct {
	Start, End time.Time
}

// IsZero reports whether the range bounds nothing.
func (r TimeRange) IsZero() bool { return r.Start.IsZero() && r.End.IsZero() }

// validate returns an Invalid error unless each bound given is a time the
// store keeps and End is after Start when both are given.
func (r TimeRange) validate() error {
	if !r.Start.IsZero() {
		if err := master.ValidateTime("start of the time range", r.Start); err != nil {
			return err
		}
	}
	if !r.End.IsZero() {
		if err := master.ValidateTime("end of the time range", r.End); err != nil {
			return err
		}
	}
	if !r.Start.IsZero() && !r.End.IsZero() && !r.End.After(r.Start) {
		return invalid("the end of a time range is after its start")
	}
	return nil
}

// TotalSource says where a list's count of the rows that match comes
// from, when a running total gives it without counting rows.
type TotalSource int

// The sources of a count.
const (
	// TotalUnknown is a list whose count only a count of its rows could
	// tell: it is not answered.
	TotalUnknown TotalSource = iota
	// TotalTenant is the tenant's running total of the rows listed.
	TotalTenant
	// TotalParent is the running total of the patient's studies, or of
	// the study's series, the filter names.
	TotalParent
)

// CatalogPage is one page of a catalog list.
type CatalogPage[T any] struct {
	// Items are the rows of the page, in the order asked for.
	Items []T
	// Next is the cursor of the next page, empty after the last.
	Next string
	// Total is how many rows match, the same on every page, when a running
	// total gives it (the filter's Total); nil means not known, never zero.
	Total *int64
	// Topics holds, for a list of patients, studies or series, one entry
	// for each of Items in the same order: that row's topics in order of
	// name, none when it has none. Read with one query for the page, as the
	// search reads them (SearchResult.Topics).
	Topics [][]string
}

// PatientFilter is what ListPatients keeps and its order. The
// combinations served:
//
//   - OrderNewest, with Range or without it;
//   - OrderLabel, with LabelPrefix or without it.
type PatientFilter struct {
	// LabelPrefix keeps the patients whose folded label starts with its
	// folded form: a label or the start of one. OrderLabel only.
	LabelPrefix string
	// Range keeps the patients first archived in it. OrderNewest only.
	Range TimeRange
	// Order is the order of the answer: OrderNewest or OrderLabel.
	Order CatalogOrder
}

// Validate returns an Invalid error unless the filter is one an index
// serves, each value well formed.
func (f PatientFilter) Validate() error {
	const served = "patients are listed newest first with a time range or without one, or by label with a label prefix or without one"
	switch f.Order {
	case OrderNewest:
		if f.LabelPrefix != "" {
			return invalid(served)
		}
		return f.Range.validate()
	case OrderLabel:
		if !f.Range.IsZero() {
			return invalid(served)
		}
		return validateLabelPrefix(f.LabelPrefix)
	}
	return invalid(served)
}

// Total says where the list's count comes from: the tenant's total of its
// patients with no filter, and none otherwise.
func (f PatientFilter) Total() TotalSource {
	if f.LabelPrefix == "" && f.Range.IsZero() {
		return TotalTenant
	}
	return TotalUnknown
}

// Originals says how a list treats the rows archived as received: those
// with an instance that records no profile version, whose values read from
// their files (study date, modality, series description) are the sender's
// originals. A caller that may not learn an original value, a masked key,
// must not learn it either by asking which rows a filter on it keeps or in
// what order it sorts them.
type Originals uint8

const (
	// OriginalsAll treats a row archived as received as any other.
	OriginalsAll Originals = iota
	// OriginalsHidden keeps a row archived as received out of what a filter
	// on a value read from the files keeps (a modality, a range of study
	// dates, a series description prefix), and, in an order by such a
	// value, lists it after every other row, in label order.
	OriginalsHidden
	// OriginalsOnly keeps only the rows archived as received. A reader of
	// the catalog sets it to list the last part of an OriginalsHidden
	// order; a caller of a list does not.
	OriginalsOnly
	// OriginalsOmitted leaves every row archived as received out of the list,
	// whatever the list filters or orders by, for an answer that holds the
	// row's values whole (a DICOMweb search): a short page or a total
	// never tells how many rows were left out, as the list is cut in the
	// query. It has no count (Total).
	OriginalsOmitted
)

// StudyFilter is what ListStudies keeps and its order. The
// combinations served:
//
//   - OrderNewest, with at most one of PatientLabel, Modality and
//     Receiver, and with Range or without it;
//   - OrderLabel, with PatientLabel or without it, and LabelPrefix only
//     with PatientLabel;
//   - OrderStudyDate, with PatientLabel or without it, and with
//     StudyDateStart and StudyDateEnd or without them.
type StudyFilter struct {
	// PatientLabel keeps the studies of the patient with this label,
	// which must exist (NotFound otherwise).
	PatientLabel string
	// LabelPrefix keeps the studies whose folded label starts with its
	// folded form. OrderLabel with PatientLabel only.
	LabelPrefix string
	// StudyDateStart and StudyDateEnd keep the studies whose study date
	// is on or after the start and on or before the end, each "YYYYMMDD"
	// or empty for no bound; the end is not before the start.
	// OrderStudyDate only.
	StudyDateStart, StudyDateEnd string
	// Modality keeps the studies with a series of this Modality, compared
	// exactly (ValidateModality). OrderNewest only.
	Modality string
	// Receiver keeps the studies first archived through the receiver of
	// this name, whether or not it still exists. OrderNewest only.
	Receiver string
	// Range keeps the studies first archived in it. OrderNewest only.
	Range TimeRange
	// ChangedSince, when not zero, keeps the studies whose Updated time is
	// at or after it and lists them most recently changed first (then by
	// id, highest first), not newest archived first. Only a file archived
	// into the study that adds a series or an instance moves Updated; a
	// duplicate, a relabel and a deletion do not (a deletion recounts it
	// from the series that stay, as a rebuild would).
	// OrderNewest only, with no patient, modality, receiver or Range: the
	// one index on the update time serves it alone.
	ChangedSince time.Time
	// Order is the order of the answer: OrderNewest, OrderLabel or
	// OrderStudyDate.
	Order CatalogOrder
	// Originals says how the rows archived as received are treated.
	Originals Originals
}

// Validate returns an Invalid error unless the filter is one an index
// serves, each value well formed.
func (f StudyFilter) Validate() error {
	const served = "studies are listed newest first with at most one of a patient, a modality and a receiver, and a time range or none; " +
		"by label, of one patient (with a label prefix or without one) or of all; " +
		"by study date, of one patient or of all, with a range of study dates or without one; " +
		"or in visit order, of one patient"
	if f.PatientLabel != "" {
		if err := ValidateLabel("patient", f.PatientLabel); err != nil {
			return err
		}
	}
	switch f.Order {
	case OrderNewest:
		filters := 0
		for _, s := range []string{f.PatientLabel, f.Modality, f.Receiver} {
			if s != "" {
				filters++
			}
		}
		if filters > 1 || f.LabelPrefix != "" || f.StudyDateStart != "" || f.StudyDateEnd != "" {
			return invalid(served)
		}
		if !f.ChangedSince.IsZero() {
			if filters > 0 || !f.Range.IsZero() {
				return invalid("changed_since is listed on its own: it comes with no patient, modality, receiver or time range")
			}
			return master.ValidateTime("changed since", f.ChangedSince)
		}
		if f.Modality != "" {
			if err := ValidateModality(f.Modality); err != nil {
				return err
			}
		}
		if f.Receiver != "" {
			if err := ValidateName("receiver", f.Receiver); err != nil {
				return err
			}
		}
		return f.Range.validate()
	case OrderLabel:
		if f.Modality != "" || f.Receiver != "" || !f.Range.IsZero() || !f.ChangedSince.IsZero() || f.StudyDateStart != "" || f.StudyDateEnd != "" ||
			(f.LabelPrefix != "" && f.PatientLabel == "") {
			return invalid(served)
		}
		return validateLabelPrefix(f.LabelPrefix)
	case OrderStudyDate:
		if f.Modality != "" || f.Receiver != "" || !f.Range.IsZero() || !f.ChangedSince.IsZero() || f.LabelPrefix != "" {
			return invalid(served)
		}
		for _, d := range []string{f.StudyDateStart, f.StudyDateEnd} {
			if d != "" && !ValidStudyDate(d) {
				return invalid("a study date is a date that exists, written YYYYMMDD")
			}
		}
		if f.StudyDateStart != "" && f.StudyDateEnd != "" && f.StudyDateEnd < f.StudyDateStart {
			return invalid("the end of a range of study dates is not before its start")
		}
		return nil
	case OrderVisit:
		if f.PatientLabel == "" || f.Modality != "" || f.Receiver != "" || !f.Range.IsZero() || !f.ChangedSince.IsZero() ||
			f.LabelPrefix != "" || f.StudyDateStart != "" || f.StudyDateEnd != "" {
			return invalid(served)
		}
		return nil
	}
	return invalid(served)
}

// Total says where the list's count comes from: in the newest or label
// order with no filter, the tenant's total of its studies; with only a
// patient, the patient's count of its studies; none otherwise.
func (f StudyFilter) Total() TotalSource {
	if f.Order != OrderNewest && f.Order != OrderLabel || f.Originals == OriginalsOnly || f.Originals == OriginalsOmitted {
		return TotalUnknown
	}
	if f.LabelPrefix != "" || f.Modality != "" || f.Receiver != "" || !f.Range.IsZero() || !f.ChangedSince.IsZero() {
		return TotalUnknown
	}
	if f.PatientLabel != "" {
		return TotalParent
	}
	return TotalTenant
}

// SeriesFilter is what ListSeries keeps and its order. The combinations
// served:
//
//   - OrderNewest, with at most one of a study (PatientLabel and
//     StudyLabel), Modality and Receiver, and with Range or without it;
//   - OrderLabel, with a patient, a study or neither, and LabelPrefix
//     only with a study;
//   - OrderSeriesDescription, with DescriptionPrefix or without it, and
//     no other filter.
type SeriesFilter struct {
	// PatientLabel keeps the series of the patient with this label, which
	// must exist (NotFound otherwise).
	PatientLabel string
	// StudyLabel keeps the series of the study with this label in the
	// patient PatientLabel names, which it needs; the study must exist.
	StudyLabel string
	// LabelPrefix keeps the series whose folded label starts with its
	// folded form. OrderLabel with a study only.
	LabelPrefix string
	// Modality keeps the series of this Modality, compared exactly.
	// OrderNewest only.
	Modality string
	// DescriptionPrefix keeps the series whose folded series description
	// starts with its folded form (FoldDescriptionPrefix: case folded,
	// accents removed, spaces kept), at most MaxFoldedDescriptionLength
	// characters of UTF-8.
	// OrderSeriesDescription only.
	DescriptionPrefix string
	// Receiver keeps the series first archived through the receiver of
	// this name. OrderNewest only.
	Receiver string
	// Range keeps the series first archived in it. OrderNewest only.
	Range TimeRange
	// Order is the order of the answer: OrderNewest, OrderLabel or
	// OrderSeriesDescription.
	Order CatalogOrder
	// Originals says how the rows archived as received are treated.
	Originals Originals
}

// Validate returns an Invalid error unless the filter is one an index
// serves, each value well formed.
func (f SeriesFilter) Validate() error {
	const served = "series are listed newest first with at most one of a study, a modality and a receiver, and a time range or none; " +
		"by label, of one study (with a label prefix or without one), of one patient or of all; " +
		"or by series description, with a description prefix or without one and no other filter"
	if f.StudyLabel != "" && f.PatientLabel == "" {
		return invalid("a study is named with its patient's label")
	}
	if f.PatientLabel != "" {
		if err := ValidateLabel("patient", f.PatientLabel); err != nil {
			return err
		}
	}
	if f.StudyLabel != "" {
		if err := ValidateLabel("study", f.StudyLabel); err != nil {
			return err
		}
	}
	switch f.Order {
	case OrderNewest:
		filters := 0
		if f.PatientLabel != "" {
			if f.StudyLabel == "" {
				return invalid(served)
			}
			filters++
		}
		for _, s := range []string{f.Modality, f.Receiver} {
			if s != "" {
				filters++
			}
		}
		if filters > 1 || f.LabelPrefix != "" || f.DescriptionPrefix != "" {
			return invalid(served)
		}
		if f.Modality != "" {
			if err := ValidateModality(f.Modality); err != nil {
				return err
			}
		}
		if f.Receiver != "" {
			if err := ValidateName("receiver", f.Receiver); err != nil {
				return err
			}
		}
		return f.Range.validate()
	case OrderLabel:
		if f.Modality != "" || f.Receiver != "" || !f.Range.IsZero() || f.DescriptionPrefix != "" ||
			(f.LabelPrefix != "" && f.StudyLabel == "") {
			return invalid(served)
		}
		return validateLabelPrefix(f.LabelPrefix)
	case OrderSeriesDescription:
		if f.PatientLabel != "" || f.Modality != "" || f.Receiver != "" || !f.Range.IsZero() || f.LabelPrefix != "" {
			return invalid(served)
		}
		// The prefix is folded (FoldDescriptionPrefix), which may make it
		// longer than the 64 characters a reader may ask for.
		if !utf8.ValidString(f.DescriptionPrefix) || utf8.RuneCountInString(f.DescriptionPrefix) > MaxFoldedDescriptionLength {
			return invalid("a series description prefix is at most 64 characters of UTF-8")
		}
		return nil
	}
	return invalid(served)
}

// Total says where the list's count comes from: in the newest or label
// order with no filter, the tenant's total of its series; with only a
// study, the study's count of its series; none otherwise, a patient
// alone included, since a patient keeps no count of its series.
func (f SeriesFilter) Total() TotalSource {
	if f.Order != OrderNewest && f.Order != OrderLabel || f.Originals == OriginalsOnly || f.Originals == OriginalsOmitted {
		return TotalUnknown
	}
	if f.LabelPrefix != "" || f.Modality != "" || f.Receiver != "" || !f.Range.IsZero() {
		return TotalUnknown
	}
	switch {
	case f.StudyLabel != "":
		return TotalParent
	case f.PatientLabel != "":
		return TotalUnknown
	}
	return TotalTenant
}

// ValidateLabel returns an Invalid error unless s is a label (label.Check)
// of the level named ("patient", "study" or "series").
func ValidateLabel(level, s string) error {
	if label.IDShaped(s) {
		return invalid("a " + level + "'s label never has the shape of a stable id (pat_, stu_ or ser_ and 16 of a-z and 2-7): give the id as an id")
	}
	if !label.Valid(s) {
		return invalid("a " + level + "'s label is 1 to 128 of A-Z, a-z, 0-9, \".\", \"_\" and \"-\"")
	}
	return nil
}

// validateLabelPrefix returns an Invalid error unless p is empty, or a
// label or the start of one: at most 128 of the bytes a label holds.
func validateLabelPrefix(p string) error {
	if len(p) > label.MaxLength {
		return invalid("a label prefix is at most 128 bytes")
	}
	for i := range len(p) {
		if !label.Allowed(p[i]) {
			return invalid("a label prefix holds only what a label does: A-Z, a-z, 0-9, \".\", \"_\" and \"-\"")
		}
	}
	return nil
}

// ValidateSeriesPath returns an Invalid error unless each of the three labels
// is a label.
func ValidateSeriesPath(p label.Path) error {
	for _, l := range []string{p.Patient, p.Study, p.Series} {
		if label.IDShaped(l) {
			return invalid("a label never has the shape of a stable id (pat_, stu_ or ser_ and 16 of a-z and 2-7): give the id as an id")
		}
	}
	if err := p.Check(); err != nil {
		return invalid("a series is named by three labels, each 1 to 128 of A-Z, a-z, 0-9, \".\", \"_\" and \"-\"")
	}
	return nil
}

// CatalogPatient is a patient as the catalog's reads answer it.
type CatalogPatient struct {
	// ID is its stable id (catalog_ids.go), which no correction changes.
	ID string
	// Label is its label, unique in the tenant.
	Label string
	// Studies, Instances and Bytes are its running totals: its studies,
	// the instances they hold and the bytes of those files.
	Studies, Instances, Bytes int64
	// Created is when its first file was archived: the earliest held time
	// (SeriesInstance.Held) of the instances beneath it, whatever the order
	// their commits landed in, so a rebuild from the storage gives the
	// same; Updated when a file was last archived into it.
	Created, Updated time.Time
}

// CatalogStudy is a study as the catalog's reads answer it.
type CatalogStudy struct {
	// ID is its stable id, PatientID its patient's (catalog_ids.go).
	ID, PatientID string
	// PatientLabel and Label place it.
	PatientLabel, Label string
	// StudyUID is its Study Instance UID, as received.
	StudyUID string
	// StudyDate is its study date (SeriesValues.StudyDate), or empty.
	StudyDate string
	// Modalities are its series' modalities, each once, in byte order.
	Modalities []string
	// Series, Instances and Bytes are its running totals.
	Series, Instances, Bytes int64
	// AsReceived says a series of it holds an instance archived as received
	// (no profile version de-identified it): the values read from its files
	// are then the sender's originals. Kept on the row, in the transaction
	// of every write that changes it, so a reader never reads the instances
	// to learn it.
	AsReceived bool
	// Storage is the storage its files are on.
	Storage string
	// Receiver is the receiver whose reception first archived into it.
	Receiver string
	// VisitNumber is the number it was given among its patient's studies
	// when it was first archived (NamingCounters.ReserveVisit): 1 for the
	// patient's first study to reach the archive, then one more for each
	// next. It never changes: a study received late, though performed
	// earlier, takes the next number, and a study moved to another patient
	// keeps its own, so two studies of one patient may share a number after
	// a move. Zero for none.
	VisitNumber int64
	// VisitIndex is its place, from 1, among its patient's studies in
	// OrderVisit, computed on each read: it changes as studies of the
	// patient are archived, moved or removed.
	VisitIndex int64
	// Created is when its first file was archived, the earliest held time
	// beneath it as CatalogPatient's; Updated when a file was last
	// archived into it.
	Created, Updated time.Time
}

// CatalogSeries is a series as the catalog's reads answer it.
type CatalogSeries struct {
	// ID is its stable id, StudyID and PatientID its study's and its
	// patient's (catalog_ids.go).
	ID, StudyID, PatientID string
	// PatientLabel, StudyLabel and Label place it.
	PatientLabel, StudyLabel, Label string
	// SeriesUID is its Series Instance UID, as received.
	SeriesUID string
	// Values are its modality, series description and series number;
	// StudyDate is left empty (it is its study's).
	Values SeriesValues
	// Instances and Bytes are its running totals.
	Instances, Bytes int64
	// AsReceived says an instance it holds was archived as received (no
	// profile version de-identified it): the values read from its files are
	// then the sender's originals, and one mixed series counts, since its
	// values come from whichever file was read first. Kept on the row, in
	// the transaction of every write that changes it, so a reader never
	// reads the instances to learn it.
	AsReceived bool
	// Storage is its study's storage.
	Storage string
	// ManifestSHA256 is the checksum of its manifest as last written.
	ManifestSHA256 SHA256
	// SidecarSHA256 is the checksum of its metadata file as written with
	// that manifest; zero when the catalog keeps none for it (a series
	// archived before the digest was kept, or changed since by a writer
	// that did not tell it), whose metadata file is then not checked
	// against one.
	SidecarSHA256 SHA256
	// Receiver is the receiver whose reception first archived into it.
	Receiver string
	// Run is the run number its label was given among its study's series
	// of the same label but for the number (NamingCounters.ReserveRun);
	// zero for a series whose label holds none.
	Run SeriesRun
	// Created is when its first file was archived, the earliest held time
	// of its instances as CatalogPatient's; Updated when a file was last
	// archived into it.
	Created, Updated time.Time
}

// PatientReads reads the catalog's patients.
type PatientReads interface {
	// CatalogPatient returns the patient with this label, compared
	// exactly, or NotFound: a label asked for in another case is not
	// found.
	CatalogPatient(ctx context.Context, patientLabel string) (CatalogPatient, error)
	// ListPatients returns a page of the patients the filter keeps, in its
	// order.
	ListPatients(ctx context.Context, filter PatientFilter, page master.Page) (CatalogPage[CatalogPatient], error)
}

// StudyReads reads the catalog's studies.
type StudyReads interface {
	// CatalogStudy returns the study with these labels, or NotFound.
	CatalogStudy(ctx context.Context, patientLabel, studyLabel string) (CatalogStudy, error)
	// ListStudies returns a page of the studies the filter keeps, in its
	// order. A patient the filter names that the tenant does not have is
	// NotFound.
	ListStudies(ctx context.Context, filter StudyFilter, page master.Page) (CatalogPage[CatalogStudy], error)
}

// SeriesReads reads the catalog's series.
type SeriesReads interface {
	// CatalogSeries returns the series with these labels, or NotFound.
	CatalogSeries(ctx context.Context, path label.Path) (CatalogSeries, error)
	// ListSeries returns a page of the series the filter keeps, in its
	// order. A patient or study the filter names that the tenant does
	// not have is NotFound.
	ListSeries(ctx context.Context, filter SeriesFilter, page master.Page) (CatalogPage[CatalogSeries], error)
}

// InstanceReads reads the instances a series holds, by the series' labels.
type InstanceReads interface {
	// ListHeldInstances returns a page of the instances held in the series
	// with these labels, in order of SOP Instance UID, whichever reception
	// confirmed each; a claim not confirmed is never listed. A series the
	// tenant does not have is NotFound. The cursor is bound to the series'
	// labels and the tenant. Each instance carries the profile version
	// that de-identified it (SeriesInstance.Profile).
	ListHeldInstances(ctx context.Context, path label.Path, page master.Page) ([]SeriesInstance, string, error)
	// HeldInstance returns the instance held under the SOP Instance UID in
	// the series with these labels, or NotFound: a UID the tenant holds in
	// another series, or only claims, is not found.
	HeldInstance(ctx context.Context, path label.Path, sopInstanceUID string) (SeriesInstance, error)
}

// InstanceSizes reads the bounds of what the catalog's instances take on a
// storage.
type InstanceSizes interface {
	// LargestInstance returns the most bytes one instance the catalog
	// holds takes on its storage (its file's size, or the end of its
	// range in the object that holds it, whichever is larger), 0 for a
	// catalog that holds none. It reads every instance row: a caller reads
	// it seldom (a repair's check of its lease), never per request.
	LargestInstance(ctx context.Context) (int64, error)
}

// MaxHiddenRows bounds the studies or series one read of the rows a delete
// hides answers: a whole patient's delete hides every study of the patient,
// and a read answers the first this many by label, never an unbounded list.
const MaxHiddenRows = 10_000

// HiddenReads reads the catalog's rows a delete committed and not yet
// purged hides: no list of the catalog shows them, but a reader that sent a
// study on (a webhook, a FHIR server) learns from them which studies the
// delete took, with their stable ids, and whether they were archived as
// received. Labels compare folded (label.Fold); a patient or study no such
// delete hides answers an empty list, never NotFound.
type HiddenReads interface {
	// ListHiddenStudies lists the studies of the patient a delete not yet
	// purged hides (ID, PatientID, PatientLabel, Label, StudyUID,
	// StudyDate, AsReceived, Created), in order of label, at most
	// MaxHiddenRows.
	ListHiddenStudies(ctx context.Context, patientLabel string) ([]CatalogStudy, error)
	// ListHiddenSeries lists the series of the study such a delete hides
	// (ID, StudyID, PatientID, the labels, SeriesUID, AsReceived), in order
	// of label, at most MaxHiddenRows.
	ListHiddenSeries(ctx context.Context, patientLabel, studyLabel string) ([]CatalogSeries, error)
}

// CatalogReads is every read of the catalog, which PipelineParts embeds.
type CatalogReads interface {
	PatientReads
	StudyReads
	SeriesReads
	InstanceReads
	InstanceSizes
	CatalogIDReads
	HiddenReads
}

// ValidateInstanceUID returns an Invalid error unless s is a SOP Instance
// UID (PS3.5 9.1).
func ValidateInstanceUID(s string) error { return validateUID("SOP Instance UID", s) }
