// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The catalog's reads (tenant.CatalogReads) as SQL both drivers run, so the
// statements, their indexes and their cursors are one implementation. Each
// list reads one table through the one index its filter and order name,
// with no join: a page is a range of that index, read in its order, cut to
// its limit, so neither database sorts or hashes rows, whatever the size of
// the tables. That is why a study and a series keep the labels of their
// parents beside their own (both are never changed once given), and a series
// its study's storage. A study's modalities are read by a second
// statement, for the page's studies only.
//
// Every statement is built from the constant fragments below; values are
// always parameters.

// The catalog lists' names, the first field of their cursors.
const (
	ListCatalogPatients = "tenant-catalog-patients"
	ListCatalogStudies  = "tenant-catalog-studies"
	ListCatalogSeries   = "tenant-catalog-series"
	ListHeldInstances   = "tenant-catalog-instances"
)

// The columns each catalog row is read with, in this order: its key (id,
// created and the texts its orders sort by), then what the reads answer.
const (
	PatientColumns = `id, created, folded, label, study_count, instance_count, bytes, updated, ref`
	StudyColumns   = `id, created, patient_folded, folded, study_date, patient_label, label, study_uid, series_count,
		instance_count, bytes, storage, receiver, updated, as_received, ref, patient_ref, visit_number, ` + visitIndexColumn
	SeriesColumns = `id, created, patient_folded, study_folded, folded, description_folded, patient_label, study_label, label,
		series_uid, modality, series_description, series_number, instances, bytes, storage, manifest_sha256, receiver, updated,
		as_received, ref, study_ref, patient_ref, run_base, run_number`
	// visitIndexColumn is a study's place in its patient's visit order
	// (tenant.OrderVisit), counted on each read: one more than the
	// patient's studies before it on studies_by_patient_visit, a range of
	// that index of a few rows (a patient's studies).
	visitIndexColumn = `(SELECT count(*) FROM studies AS v WHERE v.patient_id = studies.patient_id
		AND (v.study_date, v.created, v.id) < (studies.study_date, studies.created, studies.id)) + 1`
	// seriesSidecarColumn is the digest of a series' metadata file that holds
	// with its manifest digest (series_sidecars), read beside SeriesColumns by
	// the read of one series only: series_sidecars' key, one lookup.
	seriesSidecarColumn = `(SELECT c.sha256 FROM series_sidecars AS c WHERE c.series_uid = series.series_uid
		AND c.manifest_sha256 = series.manifest_sha256)`
	// HeldInstanceColumns are what an instance row keeps of
	// tenant.SeriesInstance, as the pipeline's SeriesInstances reads them; the
	// storage and the labels its key is made from are its series'
	// (tenant.InstanceKey), and its archived checksum is the received one
	// when the row keeps none. The profile version that de-identified it
	// is read by the primary key of profile_versions, '' and 0 for one
	// archived as received; the finding that marked it, '' for none, by the
	// primary key of instance_damage, a table that is empty while the
	// archive is whole. A scalar subquery rather than EXISTS: Postgres may
	// answer an EXISTS by hashing the whole table once, where this is one
	// probe of its key per row read. Whether a pixel risk was accepted is the
	// row's own (tenant.SendRefusal).
	HeldInstanceColumns = `sop_instance_uid, reception_id, storage_key, byte_offset, byte_length, size, sha256,
		coalesce(archived_sha256, sha256), held_at,
		coalesce((SELECT pv.name FROM profile_versions AS pv WHERE pv.id = instances.profile_version_id), ''),
		coalesce((SELECT pv.version FROM profile_versions AS pv WHERE pv.id = instances.profile_version_id), 0),
		coalesce((SELECT d.finding_id FROM instance_damage AS d WHERE d.sop_instance_uid = instances.sop_instance_uid), ''),
		pixel_risk_accepted`
)

// The bounds of a newest-first range of keyRange with no time given. Every
// row is created in the years 1970 to 9999
// (master.ValidateTime), so these bound nothing; both databases hold them.
var (
	catalogTimeStart = time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)
	catalogTimeEnd   = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
)

// CatalogSQL writes the catalog's reads in one driver's terms.
type CatalogSQL struct {
	// Param returns the placeholder of the nth parameter, from 1: "?" or
	// "$n".
	Param func(n int) string
	// Time returns a time as the driver's columns hold it.
	Time func(time.Time) any
	// InIDs returns the condition that column is one of the ids of the
	// one parameter whose placeholder is p.
	InIDs func(column, p string) string
	// IDs returns a list of ids as InIDs's parameter takes it.
	IDs func(ids []int64) (any, error)
}

// CatalogRead is one statement and its arguments.
type CatalogRead struct {
	// SQL is the statement.
	SQL string
	// Args are its parameters' values, in order.
	Args []any
}

// builder gathers a statement's conditions and their arguments.
type builder struct {
	c    CatalogSQL
	args []any
	cond []string
}

// arg adds a value and returns its placeholder.
func (b *builder) arg(v any) string {
	b.args = append(b.args, v)
	return b.c.Param(len(b.args))
}

// where adds a condition; each %s in it is replaced by the next value's
// placeholder, in order.
func (b *builder) where(cond string, values ...any) {
	for _, v := range values {
		cond = strings.Replace(cond, "%s", b.arg(v), 1)
	}
	b.cond = append(b.cond, cond)
}

// read returns the statement over table with the conditions, order and
// limit. The limit is written into the text, not passed as a parameter:
// a plan made for any value of the parameters (the generic plan Postgres
// settles on for a prepared statement) then still knows a page is a few
// rows, and reads them from the index in its order rather than sorting
// what a filter keeps. It is an int a page has validated, so the text
// holds digits only.
func (b *builder) read(columns, table, order string, limit int) CatalogRead {
	q := "SELECT " + columns + " FROM " + table
	if len(b.cond) > 0 {
		q += " WHERE " + strings.Join(b.cond, " AND ")
	}
	q += " ORDER BY " + order + " LIMIT " + strconv.Itoa(limit)
	return CatalogRead{SQL: q, Args: b.args} // #nosec G202 -- every fragment is a constant of this file; values are parameters.
}

// one returns the statement of one row over table with the conditions.
func (b *builder) one(columns, table string) CatalogRead {
	return CatalogRead{SQL: "SELECT " + columns + " FROM " + table + " WHERE " + strings.Join(b.cond, " AND "), Args: b.args}
}

// newest adds a newest-first list's time range and cursor on the columns
// given. After a cursor the range's end is left out: the cursor's row was
// before it (timeFits refuses a cursor that is not), so the cursor's
// condition is the tighter upper bound, and a planner given both estimates
// fewer rows than there are and may choose to sort them.
func (b *builder) newest(created, id string, r tenant.TimeRange, after *CatalogKey) {
	if !r.Start.IsZero() {
		b.where(created+" >= %s", b.c.Time(r.Start))
	}
	if !r.End.IsZero() && after == nil {
		b.where(created+" < %s", b.c.Time(r.End))
	}
	if after != nil {
		b.where("("+created+", "+id+") < (%s, %s)", b.c.Time(after.Created), after.ID)
	}
}

// keyRange adds the rows whose column equals value as a range of the index
// on (column, key, id): from (value, low, lowID) on, to before (value,
// high, highID). A list that keeps one value of a column many rows share
// (a receiver, a modality) states it this way rather than as column =
// value, and orders by all three columns. With an equality, Postgres takes
// the column as constant, so the order (key, id) is one an index on (key,
// id) gives too, and it may walk that index and test each row: the plan it
// keeps for a statement run often, made for any value, does so for a value
// that a third of the rows hold, and for a value a few rows hold, or none,
// it then reads the whole index (tens of milliseconds at fifty thousand
// rows, growing with the table); so does a plan for a value whose rows are
// all old. As a range of the composite key, only the index that begins
// with the column yields the order, whatever the value; no other index
// begins with these columns.
func (b *builder) keyRange(column, key, id string, value, low any, lowID int64, high any, highID int64) {
	cols := "(" + column + ", " + key + ", " + id + ")"
	b.where(cols+" >= (%s, %s, %s)", value, low, lowID)
	b.where(cols+" < (%s, %s, %s)", value, high, highID)
}

// newestOf adds a newest-first list of the rows whose column equals value
// (keyRange), with its time range and cursor: ids are positive, so id 0
// places a bound before every row of its time. After a cursor the upper
// bound is the cursor, which is inside the range (timeFits).
func (b *builder) newestOf(column string, value any, created, id string, r tenant.TimeRange, after *CatalogKey) {
	low, high, highID := catalogTimeStart, catalogTimeEnd, int64(0)
	if !r.Start.IsZero() {
		low = r.Start
	}
	if !r.End.IsZero() {
		high = r.End
	}
	if after != nil {
		high, highID = after.Created, after.ID
	}
	b.keyRange(column, created, id, value, b.c.Time(low), 0, b.c.Time(high), highID)
}

// newestOrder is the order of newestOf over column.
func newestOrder(column, created, id string) string {
	return column + " DESC, " + created + " DESC, " + id + " DESC"
}

// The rows archived as received: a series that holds an instance recording no
// profile version, a study with such a series (the rule of jobs_deid.go's
// plainSeriesSQL, and of the API's withheld catalog values). Each row keeps
// the answer in its as_received column, written in the transaction of every
// write that changes it, so these conditions read no instance. The id column
// is the one the statement reads the row's id from; the condition is a probe
// of the row's primary key. A statement over the series or studies table
// itself reads the column directly (seriesReceivedColumn, studyReceivedColumn).
const (
	seriesReceivedSQL = `EXISTS (SELECT 1 FROM series AS xs WHERE xs.id = %s AND xs.as_received)`
	studyReceivedSQL  = `EXISTS (SELECT 1 FROM studies AS xe WHERE xe.id = %s AND xe.as_received)`

	seriesReceivedColumn = `series.as_received`
	studyReceivedColumn  = `studies.as_received`
)

// originals adds, for a list with an order or a filter on a value read from
// the files (valued), the condition o asks for: none for OriginalsAll, the
// rows not archived as received for OriginalsHidden, only those for
// OriginalsOnly. cond is the as_received column of the statement's own table
// (seriesReceivedColumn, studyReceivedColumn), or seriesReceivedSQL or
// studyReceivedSQL on its id column, written with its own id in place of
// the %s.
func (b *builder) originals(o tenant.Originals, valued bool, cond string) {
	switch {
	case o == tenant.OriginalsOnly:
		b.cond = append(b.cond, cond)
	case o == tenant.OriginalsOmitted, o == tenant.OriginalsHidden && valued:
		b.cond = append(b.cond, "NOT "+cond)
	}
}

func receivedOf(cond, id string) string { return strings.Replace(cond, "%s", id, 1) }

// prefix adds the range of the texts of column that start with p, folded
// already; nothing for an empty prefix. After a cursor (resumed) the
// cursor's own condition is the lower bound, past the prefix's start since
// the cursor's text starts with the prefix (its key check), so only
// the end is added: a planner given two lower bounds on one column reads its
// index from one of them, and could choose the prefix's start, walking
// every row before the cursor again.
func (b *builder) prefix(column, p string, resumed bool) {
	if p == "" {
		return
	}
	if !resumed {
		b.where(column+" >= %s", p)
	}
	if end, ok := tenant.PrefixEnd(p); ok {
		b.where(column+" < %s", end)
	}
}

// Patients returns the page of ListPatients after the row after, nil for
// the first page, read with limit rows.
func (c CatalogSQL) Patients(f tenant.PatientFilter, after *CatalogKey, limit int) CatalogRead {
	b := &builder{c: c}
	if f.Order == tenant.OrderLabel {
		b.prefix("folded", label.Fold(f.LabelPrefix), after != nil)
		if after != nil {
			b.where("folded > %s", after.Folded)
		}
		return b.read(PatientColumns, "patients", "folded", limit)
	}
	b.newest("created", "id", f.Range, after)
	return b.read(PatientColumns, "patients", "created DESC, id DESC", limit)
}

// Studies returns the page of ListStudies; patientID is the id of the
// patient the filter names, zero for none. The modality filter reads the
// study_modalities index only: it returns the page's study ids and
// creation times (StudiesOfModality), and the studies are read by id.
func (c CatalogSQL) Studies(f tenant.StudyFilter, patientID int64, after *CatalogKey, limit int) CatalogRead {
	b := &builder{c: c}
	switch f.Order {
	case tenant.OrderLabel:
		b.originals(f.Originals, false, studyReceivedColumn)
		if f.PatientLabel != "" {
			b.where("patient_id = %s", patientID)
			b.prefix("folded", label.Fold(f.LabelPrefix), after != nil)
			if after != nil {
				b.where("folded > %s", after.Folded)
			}
			return b.read(StudyColumns, "studies", "folded", limit)
		}
		if after != nil {
			b.where("(patient_folded, folded) > (%s, %s)", after.PatientFolded, after.Folded)
		}
		return b.read(StudyColumns, "studies", "patient_folded, folded", limit)
	case tenant.OrderStudyDate:
		// A study with no study date holds '', before every date, so
		// a lower bound of "0" leaves it out when no start is given.
		start := f.StudyDateStart
		if start == "" {
			start = "0"
		}
		b.originals(f.Originals, true, studyReceivedColumn)
		if f.PatientLabel != "" {
			b.where("patient_id = %s", patientID)
		}
		b.where("study_date >= %s", start)
		if f.StudyDateEnd != "" && after == nil {
			// After a cursor its own condition is the upper bound (newest
			// says why the end is then left out).
			b.where("study_date <= %s", f.StudyDateEnd)
		}
		if after != nil {
			b.where("(study_date, id) < (%s, %s)", after.StudyDate, after.ID)
		}
		return b.read(StudyColumns, "studies", "study_date DESC, id DESC", limit)
	case tenant.OrderVisit:
		// One patient's studies, earliest first on studies_by_patient_visit;
		// a study with no study date holds '', before every date.
		b.originals(f.Originals, true, studyReceivedColumn)
		b.where("patient_id = %s", patientID)
		if after != nil {
			b.where("(study_date, created, id) > (%s, %s, %s)", after.StudyDate, c.Time(after.Created), after.ID)
		}
		return b.read(StudyColumns, "studies", "study_date, created, id", limit)
	}
	switch {
	case !f.ChangedSince.IsZero():
		// Most recently changed first, on the index of (updated, id). The
		// cursor's key is the update time, so the shared newest condition
		// is given it as the creation time of the key it reads.
		b.originals(f.Originals, false, studyReceivedColumn)
		var key *CatalogKey
		if after != nil {
			key = &CatalogKey{ID: after.ID, Created: after.Updated}
		}
		b.newest("updated", "id", tenant.TimeRange{Start: f.ChangedSince}, key)
		return b.read(StudyColumns, "studies", "updated DESC, id DESC", limit)
	case f.Modality != "":
		b.originals(f.Originals, true, receivedOf(studyReceivedSQL, "study_modalities.study_id"))
		b.newestOf("modality", f.Modality, "created", "study_id", f.Range, after)
		return b.read("study_id, created", "study_modalities", newestOrder("modality", "created", "study_id"), limit)
	case f.PatientLabel != "":
		// A patient's id, unlike a receiver or a modality, is held by a few
		// rows each, so the plan made for any value is the one for a few
		// rows; and other indexes begin with it (by label, by study date),
		// so a range of its key would let a planner read one of them and
		// sort. It stays an equality, as a study's id does in Series.
		b.originals(f.Originals, false, studyReceivedColumn)
		b.where("patient_id = %s", patientID)
		b.newest("created", "id", f.Range, after)
		return b.read(StudyColumns, "studies", "created DESC, id DESC", limit)
	case f.Receiver != "":
		b.originals(f.Originals, false, studyReceivedColumn)
		b.newestOf("receiver", f.Receiver, "created", "id", f.Range, after)
		return b.read(StudyColumns, "studies", newestOrder("receiver", "created", "id"), limit)
	}
	b.originals(f.Originals, false, studyReceivedColumn)
	b.newest("created", "id", f.Range, after)
	return b.read(StudyColumns, "studies", "created DESC, id DESC", limit)
}

// StudiesOfModality reports whether Studies reads study_modalities for
// the filter, whose rows are a study's id and creation time.
func StudiesOfModality(f tenant.StudyFilter) bool {
	return f.Order == tenant.OrderNewest && f.Modality != ""
}

// Series returns the page of ListSeries; studyID is the id of the study
// the filter names, zero for none.
func (c CatalogSQL) Series(f tenant.SeriesFilter, studyID int64, after *CatalogKey, limit int) CatalogRead {
	b := &builder{c: c}
	switch f.Order {
	case tenant.OrderLabel:
		b.originals(f.Originals, false, seriesReceivedColumn)
		switch {
		case f.StudyLabel != "":
			b.where("study_id = %s", studyID)
			b.prefix("folded", label.Fold(f.LabelPrefix), after != nil)
			if after != nil {
				b.where("folded > %s", after.Folded)
			}
			return b.read(SeriesColumns, "series", "folded", limit)
		case f.PatientLabel != "":
			b.where("patient_folded = %s", label.Fold(f.PatientLabel))
			if after != nil {
				b.where("(study_folded, folded) > (%s, %s)", after.StudyFolded, after.Folded)
			}
			return b.read(SeriesColumns, "series", "study_folded, folded", limit)
		}
		if after != nil {
			b.where("(patient_folded, study_folded, folded) > (%s, %s, %s)", after.PatientFolded, after.StudyFolded, after.Folded)
		}
		return b.read(SeriesColumns, "series", "patient_folded, study_folded, folded", limit)
	case tenant.OrderSeriesDescription:
		b.originals(f.Originals, true, seriesReceivedColumn)
		// A series with no description holds '', before every other text,
		// and a cursor's description is never empty (seriesKeyFits), so
		// the cursor is the lower bound once there is one (prefix says why
		// only one).
		if p := tenant.FoldDescriptionPrefix(f.DescriptionPrefix); p != "" {
			b.prefix("description_folded", p, after != nil)
		} else if after == nil {
			b.where("description_folded > %s", "")
		}
		if after != nil {
			b.where("(description_folded, id) > (%s, %s)", after.DescriptionFolded, after.ID)
		}
		return b.read(SeriesColumns, "series", "description_folded, id", limit)
	}
	switch {
	case f.StudyLabel != "":
		b.originals(f.Originals, false, seriesReceivedColumn)
		b.where("study_id = %s", studyID)
		b.newest("created", "id", f.Range, after)
		return b.read(SeriesColumns, "series", "created DESC, id DESC", limit)
	case f.Modality != "":
		b.originals(f.Originals, true, seriesReceivedColumn)
		b.newestOf("modality", f.Modality, "created", "id", f.Range, after)
		return b.read(SeriesColumns, "series", newestOrder("modality", "created", "id"), limit)
	case f.Receiver != "":
		b.originals(f.Originals, false, seriesReceivedColumn)
		b.newestOf("receiver", f.Receiver, "created", "id", f.Range, after)
		return b.read(SeriesColumns, "series", newestOrder("receiver", "created", "id"), limit)
	}
	b.originals(f.Originals, false, seriesReceivedColumn)
	b.newest("created", "id", f.Range, after)
	return b.read(SeriesColumns, "series", "created DESC, id DESC", limit)
}

// PatientByLabel returns the read of one patient by its label: the
// patients' unique index on folded, the label then compared exactly.
func (c CatalogSQL) PatientByLabel(patientLabel string) CatalogRead {
	b := &builder{c: c}
	b.where("folded = %s", label.Fold(patientLabel))
	b.where("label = %s", patientLabel)
	return b.one(PatientColumns, "patients")
}

// StudyByLabels returns the read of one study by its labels: the
// studies' unique index on its patient's folded label and its own, the
// labels then compared exactly.
func (c CatalogSQL) StudyByLabels(patientLabel, studyLabel string) CatalogRead {
	b := &builder{c: c}
	b.where("patient_folded = %s", label.Fold(patientLabel))
	b.where("folded = %s", label.Fold(studyLabel))
	b.where("patient_label = %s", patientLabel)
	b.where("label = %s", studyLabel)
	return b.one(StudyColumns, "studies")
}

// SeriesByLabels returns the read of one series by its labels: the series'
// unique index on the folded labels of its patient, its study and its
// own, the labels then compared exactly.
func (c CatalogSQL) SeriesByLabels(p label.Path) CatalogRead {
	b := &builder{c: c}
	b.where("patient_folded = %s", label.Fold(p.Patient))
	b.where("study_folded = %s", label.Fold(p.Study))
	b.where("folded = %s", label.Fold(p.Series))
	b.where("patient_label = %s", p.Patient)
	b.where("study_label = %s", p.Study)
	b.where("label = %s", p.Series)
	return b.one(SeriesColumns+", "+seriesSidecarColumn, "series")
}

// The reads of one row by its stable id: the unique index on ref of its
// table, one probe.
func (c CatalogSQL) patientByRef(ref string) CatalogRead {
	b := &builder{c: c}
	b.where("ref = %s", ref)
	return b.one(PatientColumns, "patients")
}

func (c CatalogSQL) studyByRef(ref string) CatalogRead {
	b := &builder{c: c}
	b.where("ref = %s", ref)
	return b.one(StudyColumns, "studies")
}

func (c CatalogSQL) seriesByRef(ref string) CatalogRead {
	b := &builder{c: c}
	b.where("ref = %s", ref)
	return b.one(SeriesColumns, "series")
}

// mergedRef returns the read of the merge that absorbed an id: merged_refs'
// key.
func (c CatalogSQL) mergedRef(ref string) CatalogRead {
	b := &builder{c: c}
	b.where("ref = %s", ref)
	return b.one("into_ref, correction_id", "merged_refs")
}

// StudiesByID returns the read of the studies of these ids, each a
// lookup of the primary key: the studies of a page of a modality's.
func (c CatalogSQL) StudiesByID(ids []int64) (CatalogRead, error) {
	list, err := c.IDs(ids)
	if err != nil {
		return CatalogRead{}, err
	}
	b := &builder{c: c}
	b.where(c.InIDs("id", "%s"), list)
	return b.one(StudyColumns, "studies"), nil
}

// ModalitiesOf returns the read of the modalities of the studies of these
// ids: study_modalities' primary key. They are put in order by the
// reader, a few a study, rather than sorted by the database.
func (c CatalogSQL) ModalitiesOf(ids []int64) (CatalogRead, error) {
	list, err := c.IDs(ids)
	if err != nil {
		return CatalogRead{}, err
	}
	b := &builder{c: c}
	b.where(c.InIDs("study_id", "%s"), list)
	return b.one("study_id, modality", "study_modalities"), nil
}

// HeldInstances returns the page of a series' held instances after the UID
// after: a range of the instances' primary key, (series_id,
// sop_instance_uid), in order of SOP Instance UID.
func (c CatalogSQL) HeldInstances(seriesID int64, after string, limit int) CatalogRead {
	b := &builder{c: c}
	b.where("series_id = %s", seriesID)
	b.where("sop_instance_uid > %s", after)
	return b.read(HeldInstanceColumns, "instances", "sop_instance_uid", limit)
}

// HeldInstance returns the read of the instance held under uid in the series
// of id seriesID: the instances' primary key.
func (c CatalogSQL) HeldInstance(seriesID int64, uid string) CatalogRead {
	b := &builder{c: c}
	b.where("series_id = %s", seriesID)
	b.where("sop_instance_uid = %s", uid)
	return b.one(HeldInstanceColumns, "instances")
}
