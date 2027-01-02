// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tenant's search (tenant.Searching) as SQL both drivers run: the
// condition compiled by package query for the driver's dialect over the
// registry of package search, so every identifier in the statement is the
// registry's and every value a parameter; the rows of the page read by
// their ids from the catalog's own tables, with the columns and the
// reading the catalog's lists use.

// ListSearch is the name of the search's cursors.
const ListSearch = "tenant-search"

// SearchReader is the search on a SQL database.
type SearchReader[T any] struct {
	CatalogReader[T]
	// Dialect writes what differs between the databases in a compiled
	// search.
	Dialect query.Dialect
}

// SearchAttributes implements tenant.Searching. The instance rows' state
// (search.InstanceRows) is kept beside the attributes' but names none, and
// is not listed.
func (r SearchReader[T]) SearchAttributes(ctx context.Context) ([]tenant.SearchAttributeState, error) {
	states, err := r.states(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(states, func(s tenant.SearchAttributeState) bool { return s.Field == search.InstanceRows }), nil
}

// states returns the state of each attribute and of the instance rows, as
// the search attributes' table keeps them.
func (r SearchReader[T]) states(ctx context.Context) ([]tenant.SearchAttributeState, error) {
	states, err := rows(ctx, r.Run, "the search attributes cannot be read", CatalogRead{SQL: `SELECT field, state FROM search_attributes ORDER BY field`},
		func(row Row, s *tenant.SearchAttributeState) error {
			var state string
			err := row.Scan(&s.Field, &state)
			s.Ready = state == "ready"
			return err
		})
	if err != nil {
		return nil, err
	}
	// What each attribute's last backfill could not read: the jobs in the
	// order they were made, the later one's count replacing the earlier's.
	type filled struct {
		fields  string
		skipped int64
	}
	jobs, err := rows(ctx, r.Run, "the search backfills cannot be read", CatalogRead{SQL: `SELECT b.fields, b.skipped FROM search_backfill_jobs b
		JOIN jobs j ON j.id = b.job_id WHERE j.state IN ('done', 'partial') ORDER BY j.created, j.id`},
		func(row Row, f *filled) error { return row.Scan(&f.fields, &f.skipped) })
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		for _, f := range strings.Split(j.fields, ",") {
			for i := range states {
				if states[i].Field == f {
					states[i].SeriesSkipped = j.skipped
				}
			}
		}
	}
	return states, nil
}

// notReady returns the attributes whose column is still being filled, and
// search.InstanceRows while the instance rows are.
func (r SearchReader[T]) notReady(ctx context.Context) (map[string]bool, error) {
	states, err := r.states(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, s := range states {
		if !s.Ready {
			out[s.Field] = true
		}
	}
	return out, nil
}

// Hidden is the condition, in fixed text, that a row at a level was not
// archived as received, written for the table under alias: a series with no
// instance that records no profile version, a study with no such series
// (the catalog's own rule of the rows archived as received, read from the
// rows' as_received columns, never from the instances), an instance of a
// series that is seen. A series mixing instances archived as received with
// de-identified ones hides them all, as the DICOMweb search of instances
// does: the de-identified ones of such a series may carry the same
// original values (a UID the profile kept, a date a later file shares).
// A patient is archived under a label the archive gave, never a value read
// from a file, but its totals count every study it holds: a patient none
// of whose studies is seen is hidden, and one with some is seen with the
// totals of those studies alone (seenTotals).
func Hidden(level query.Level, alias string) string {
	switch level {
	case query.LevelInstance:
		return "NOT " + receivedOf(seriesReceivedSQL, alias+".parent_series_id")
	case query.LevelSeries:
		return "NOT " + receivedOf(seriesReceivedSQL, alias+".series_id")
	case query.LevelStudy:
		return "NOT " + receivedOf(studyReceivedSQL, alias+".id")
	case query.LevelPatient:
		return "EXISTS (SELECT 1 FROM studies xh WHERE xh.patient_id = " + alias + ".id AND NOT xh.as_received)"
	}
	return ""
}

// Concealed reports whether a caller held to Hidden may not learn whether a
// row it sees at level from holds hidden rows at level to (the compiler's
// Concealed): below a patient. A patient it sees may hold studies archived
// as received, and series, whose existence its totals keep from it
// (seenTotals). A study or a series it sees holds none (Hidden), nor
// instances it may not see, and the study or the patient above a series or
// an instance it sees shows whether it is hidden: the fields of a study
// archived as received are left out of the values of the rows below it,
// and a patient with no study the caller sees is hidden.
func Concealed(from, to query.Level) bool {
	return from == query.LevelPatient && to != query.LevelPatient
}

// StudyScoped returns sq, the compiled search of series, kept to the series
// of the study whose Study Instance UID is studyUID (PS3.18 10.6.1, the series
// of a study). The condition is on the series' own id, never on the view's
// parent column: the view reads the catalog through outer joins, which
// SQLite does not reorder, so a condition on a column of the catalog joined
// to a search row would make it read every search row before the join; on the
// id, the database walks the series of the study by its index (study_id,
// created, id) and reads each search row by its key. The study is found by
// its unique UID.
func StudyScoped(sq query.SQL, d query.Dialect, studyUID string) query.SQL {
	sq.Args = append(slices.Clone(sq.Args), studyUID)
	sq.Where = "(" + sq.Where + ") AND " + sq.Alias + ".series_id IN (SELECT id FROM series WHERE study_id IN (SELECT id FROM studies WHERE study_uid = " +
		d.Placeholder(len(sq.Args)) + "))"
	return sq
}

// Search implements tenant.Searching.
func (r SearchReader[T]) Search(ctx context.Context, q tenant.SearchQuery) (tenant.SearchResult, error) {
	var out tenant.SearchResult
	if err := q.Page.Validate(); err != nil {
		return out, err
	}
	sq, reg, err := r.compiled(ctx, q)
	if err != nil {
		return out, err
	}
	if q.StudyUID != "" {
		if q.Level != query.LevelSeries {
			return out, fault.New(fault.Invalid, "only a search of series is kept to one study")
		}
		sq = StudyScoped(sq, r.Dialect, q.StudyUID)
	}
	if q.Newest && len(q.Order) > 0 {
		return out, fault.New(fault.Invalid, "a search lists its rows newest first or in an order of its own, not both")
	}
	parts := []string{string(q.Level), query.Print(q.Condition), strconv.FormatBool(q.Hide), q.StudyUID}
	if q.HideMixed || q.Newest {
		// Added only when asked for, so a token given before stays good.
		parts = append(parts, strconv.FormatBool(q.HideMixed), strconv.FormatBool(q.Newest))
	}
	var ids []int64
	if len(q.Order) > 0 {
		ids, out.Next, err = r.sortedPage(ctx, q, sq, parts)
	} else {
		ids, out.Next, err = r.idPage(ctx, q, sq, parts)
	}
	if err != nil {
		return out, err
	}
	if err := r.load(ctx, q.Level, ids, q.Fields, q.Hide, &out); err != nil {
		return out, err
	}
	if q.Count || q.Facet != nil {
		bound := max(q.CountRows, 1)
		n, err := r.countUpTo(ctx, sq, bound)
		if err != nil {
			return out, err
		}
		if q.Count {
			out.Total, out.Counted, out.AtLeast = min(n, bound), true, n > bound
			if q.PatientFloor > 0 {
				if out.PatientCount, err = r.patientsUpTo(ctx, q.Level, sq, q.PatientFloor); err != nil {
					return out, err
				}
			}
		}
		if q.Facet != nil {
			if n > bound {
				return out, fault.New(fault.Precondition, "the search matches more than "+strconv.FormatInt(bound, 10)+
					" rows, which a facet is not made of; narrow the search, or ask the tenant's admin to raise search.facet-rows")
			}
			if out.Facet, err = r.facet(ctx, reg, q, sq); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

// compiled checks a search and compiles its condition: its level, the
// instance rows' readiness when it lists or reaches instances, the fields it
// names (a condition's, an order's and a facet's) against the tenant's
// registry and those still being filled, and the fields it asks the values
// of; it returns the compiled condition, with a masked caller's restriction
// when q.Hide, and the registry. Search and a change of topics by search
// (TopicBatches) both read rows through it, so they find the same rows.
func (r SearchReader[T]) compiled(ctx context.Context, q tenant.SearchQuery) (query.SQL, *query.Registry, error) {
	switch q.Level {
	case query.LevelPatient, query.LevelStudy, query.LevelSeries, query.LevelInstance:
	default:
		return query.SQL{}, nil, fault.New(fault.Invalid, "a search lists patients, studies, series or instances")
	}
	if err := r.instanceRowsReady(ctx, q); err != nil {
		return query.SQL{}, nil, err
	}
	// The tenant's registry: the built-in fields and its extra attributes,
	// those still being filled refused like a built-in one being filled.
	reg, filling, err := r.searchRegistry(ctx)
	if err != nil {
		return query.SQL{}, nil, err
	}
	// A facet alone counts the values of its field: one being filled would
	// count only the series filled so far.
	if q.Condition != nil || len(q.Order) > 0 || q.Facet != nil {
		used := map[string]bool{}
		for _, f := range query.Fields(q.Condition) {
			used[f] = true
		}
		if q.Facet != nil {
			used[query.FieldString(*q.Facet)] = true
		}
		// A field being filled holds no value yet for the series archived
		// before it, which would sort them last as if absent.
		if order, err := reg.ResolveOrder(q.Order, q.Level); err == nil {
			for _, o := range order {
				used[query.FieldString(o.Field)] = true
			}
		}
		building, err := r.notReady(ctx)
		if err != nil {
			return query.SQL{}, nil, err
		}
		for _, f := range slices.Sorted(maps.Keys(used)) {
			if building[f] || filling[f] {
				return query.SQL{}, nil, fault.New(fault.Precondition, f+" is still being filled for the series already archived; search it when the fill ends")
			}
		}
	}
	if _, err := wantedFields(q.Level, q.Fields); err != nil {
		return query.SQL{}, nil, err
	}
	c := query.Compiler{Registry: reg, Dialect: r.Dialect, Now: q.Now}
	if q.Hide {
		c.Restrict, c.Concealed = Hidden, Concealed
	}
	sq, err := c.Compile(q.Condition, q.Level)
	if err != nil {
		return query.SQL{}, nil, searchError(err)
	}
	if q.Hide && q.HideMixed && q.Level == query.LevelSeries {
		// Each row's own study by its key, as Hidden reads its series.
		sq.Where = "(" + sq.Where + ") AND NOT EXISTS (SELECT 1 FROM series AS xm JOIN studies AS xn ON xn.id = xm.study_id WHERE xm.id = " +
			sq.Alias + ".series_id AND xn.as_received)"
	}
	return sq, reg, nil
}

// idPage reads the ids of one page of a search without an order, in the
// order of the ids, from the highest down for q.Newest, and the cursor of the
// next page, empty after the last; the cursor is bound to parts.
func (r SearchReader[T]) idPage(ctx context.Context, q tenant.SearchQuery, sq query.SQL, parts []string) ([]int64, string, error) {
	reg, _ := search.Registry().Table(q.Level)
	key := sq.Alias + "." + reg.Key
	binding := r.Run.Binding(parts...)
	after := int64(0)
	if q.Page.Cursor != "" {
		f, err := DecodeCursor(q.Page.Cursor, ListSearch, binding, 1)
		if err != nil {
			return nil, "", err
		}
		if after, err = DecodeCursorInt(f[0]); err != nil {
			return nil, "", err
		}
	}
	args := slices.Clone(sq.Args)
	where := sq.Where
	past, way := " > ", ""
	if q.Newest {
		past, way = " < ", " DESC"
	}
	if after > 0 {
		args = append(args, after)
		where = "(" + where + ") AND " + key + past + r.Dialect.Placeholder(len(args))
	}
	text := "SELECT " + key + " FROM " + sq.From + " WHERE " + where + " ORDER BY " + key + way + " LIMIT " + strconv.Itoa(q.Page.Limit+1) // #nosec G202 -- the compiler's text: registry names and placeholders; the limit a validated int.
	ids, err := rows(ctx, r.Run, "the search cannot be run", CatalogRead{SQL: text, Args: args}, func(row Row, id *int64) error { return row.Scan(id) })
	if err != nil {
		return nil, "", err
	}
	ids, _, more := Cut(ids, q.Page.Limit)
	if !more {
		return ids, "", nil
	}
	return ids, EncodeCursor(ListSearch, binding, strconv.FormatInt(ids[len(ids)-1], 10)), nil
}

// searchError returns the error of a refused condition as the contract's
// Invalid, with the compiler's own words.
func searchError(err error) error {
	return fault.Wrap(fault.Invalid, err, err.Error())
}

// countUpTo counts the rows a compiled search matches, reading at most
// bound+1 of them.
func (r SearchReader[T]) countUpTo(ctx context.Context, sq query.SQL, bound int64) (int64, error) {
	text := "SELECT count(*) FROM (SELECT 1 FROM " + sq.From + " WHERE " + sq.Where + " LIMIT " + strconv.FormatInt(bound+1, 10) + ") AS counted" // #nosec G202 -- as in Search.
	var n int64
	err := r.Run.One(ctx, "the search", "the search cannot be counted", CatalogRead{SQL: text, Args: sq.Args}, func(row Row) error { return row.Scan(&n) })
	return n, err
}

// patientColumn returns the column of a level's search table that holds the
// id of a row's patient: the patient's own id at the patient level.
func patientColumn(level query.Level) string {
	t, _ := search.Registry().Table(level)
	if level == query.LevelPatient {
		return t.Key
	}
	return t.Parents[query.LevelPatient]
}

// patientsUpTo counts the patients the rows a compiled search matches
// belong to, reading at most floor of them: a caller needs to know only
// whether the floor is reached.
func (r SearchReader[T]) patientsUpTo(ctx context.Context, level query.Level, sq query.SQL, floor int64) (int64, error) {
	pc := sq.Alias + "." + patientColumn(level)
	text := "SELECT count(*) FROM (SELECT DISTINCT " + pc + " FROM " + sq.From + " WHERE " + sq.Where + " LIMIT " + // #nosec G202 -- as in Search.
		strconv.FormatInt(floor, 10) + ") AS counted"
	var n int64
	err := r.Run.One(ctx, "the search", "the search's patients cannot be counted", CatalogRead{SQL: text, Args: sq.Args}, func(row Row) error { return row.Scan(&n) })
	return n, err
}

// facet counts the rows of a compiled search by the values of one field.
func (r SearchReader[T]) facet(ctx context.Context, fields *query.Registry, q tenant.SearchQuery, sq query.SQL) ([]tenant.FacetCount, error) {
	// A field held at several levels counts the values of the level
	// searched, or of the nearest above it.
	col, ok := fields.ColumnNear(*q.Facet, q.Level)
	if !ok {
		return nil, fault.New(fault.Invalid, "facet: "+query.FieldString(*q.Facet)+" is not a search attribute")
	}
	if col.Level != q.Level {
		return nil, fault.New(fault.Invalid, "facet: "+query.FieldString(*q.Facet)+" is held at level "+string(col.Level)+", not "+string(q.Level))
	}
	if col.Type == query.TypeTimestamp {
		// Nearly every row's moment is its own: a count by it would be a
		// list of the rows, one each.
		return nil, fault.New(fault.Invalid, "facet: "+query.FieldString(*q.Facet)+" is the moment a row was archived; sort by it instead")
	}
	reg, _ := search.Registry().Table(q.Level)
	from, value, count := sq.From, sq.Alias+"."+col.Exact, "count(*)"
	held := value + " IS NOT NULL"
	if col.EmptyAbsent {
		held += " AND " + value + " <> ''"
	}
	// The rows the facet counts under no value: those whose column is
	// absent, or whose key the values table does not hold.
	none := "NOT (" + held + ")"
	if col.Values != "" {
		// A values table shared by several attributes holds this one's rows
		// under its number (query.Column.PickColumn).
		vk := col.KeyIn(reg)
		from += " JOIN " + col.Values + " fv ON " + col.PickWhere("fv") + "fv." + vk + " = " + sq.Alias + "." + reg.Key
		value, count = "fv."+col.Exact, "count(DISTINCT "+sq.Alias+"."+reg.Key+")"
		held = value + " IS NOT NULL"
		none = "NOT EXISTS (SELECT 1 FROM " + col.Values + " nv WHERE " + col.PickWhere("nv") + "nv." + vk + " = " + sq.Alias + "." + reg.Key + ")"
	}
	// With a floor, each value's rows are also counted by their patients,
	// in the same read (SearchQuery.PatientFloor).
	patients, nonePatients := "", ""
	if q.PatientFloor > 0 {
		patients = ", count(DISTINCT " + sq.Alias + "." + patientColumn(q.Level) + ")"
		nonePatients = patients
	}
	text := "SELECT " + value + ", " + count + patients + " FROM " + from + " WHERE (" + sq.Where + ") AND " + held + " GROUP BY " + value + // #nosec G202 -- as in Search.
		" ORDER BY " + count + " DESC, " + value + " LIMIT " + strconv.Itoa(tenant.MaxFacetValues)
	var out []tenant.FacetCount
	err := r.Run.Rows(ctx, "the facet cannot be counted", CatalogRead{SQL: text, Args: sq.Args}, func(row Row) error {
		var f tenant.FacetCount
		counts := []any{&f.Count}
		if patients != "" {
			counts = append(counts, &f.Patients)
		}
		if col.Type == query.TypeNumber {
			var v sql.NullFloat64
			if err := row.Scan(append([]any{&v}, counts...)...); err != nil {
				return err
			}
			f.Value = strconv.FormatFloat(v.Float64, 'g', -1, 64)
		} else {
			var v sql.NullString
			if err := row.Scan(append([]any{&v}, counts...)...); err != nil {
				return err
			}
			f.Value = v.String
		}
		out = append(out, f)
		return nil
	})
	if err != nil {
		return nil, err
	}
	var missing tenant.FacetCount
	text = "SELECT count(*)" + nonePatients + " FROM " + sq.From + " WHERE (" + sq.Where + ") AND " + none // #nosec G202 -- as in Search.
	err = r.Run.One(ctx, "the facet", "the facet cannot be counted", CatalogRead{SQL: text, Args: sq.Args}, func(row Row) error {
		if nonePatients != "" {
			return row.Scan(&missing.Count, &missing.Patients)
		}
		return row.Scan(&missing.Count)
	})
	if err != nil {
		return nil, err
	}
	return tenant.WithNone(out, missing), nil
}

// load reads the rows of the ids from the catalog's tables, in the order
// of the ids, into out. With hide, what a caller who may not learn the
// original values is answered: a patient's totals over the studies it may
// see, and no study-level value of a series whose study is archived as
// received.
func (r SearchReader[T]) load(ctx context.Context, level query.Level, ids []int64, fields []string, hide bool, out *tenant.SearchResult) error {
	if len(ids) == 0 {
		return nil
	}
	list, err := r.SQL.IDs(ids)
	if err != nil {
		return err
	}
	b := &builder{c: r.SQL}
	b.where(r.SQL.InIDs("id", "%s"), list)
	order := map[int64]int{}
	for i, id := range ids {
		order[id] = i
	}
	switch level {
	case query.LevelInstance:
		return r.loadInstances(ctx, ids, fields, hide, out)
	case query.LevelSeries:
		got, err := rows(ctx, r.Run, "the series cannot be read", b.one(SeriesColumns, "series"), r.scanSeries)
		if err != nil {
			return err
		}
		slices.SortFunc(got, func(a, b seriesRow) int { return order[a.key.ID] - order[b.key.ID] })
		keys := make([]int64, 0, len(got))
		for _, g := range got {
			out.Series = append(out.Series, g.s)
			keys = append(keys, g.key.ID)
		}
		return r.addValues(ctx, level, keys, fields, hide, out)
	case query.LevelStudy:
		got, err := rows(ctx, r.Run, "the studies cannot be read", b.one(StudyColumns, "studies"), r.scanStudy)
		if err != nil {
			return err
		}
		if err := r.addModalities(ctx, got); err != nil {
			return err
		}
		slices.SortFunc(got, func(a, b studyRow) int { return order[a.key.ID] - order[b.key.ID] })
		keys := make([]int64, 0, len(got))
		for _, g := range got {
			out.Studies = append(out.Studies, g.s)
			keys = append(keys, g.key.ID)
		}
		return r.addValues(ctx, level, keys, fields, hide, out)
	default:
		got, err := rows(ctx, r.Run, "the patients cannot be read", b.one(PatientColumns, "patients"), r.scanPatient)
		if err != nil {
			return err
		}
		if hide {
			if err := r.seenTotals(ctx, got); err != nil {
				return err
			}
		}
		slices.SortFunc(got, func(a, b patientRow) int { return order[a.key.ID] - order[b.key.ID] })
		keys := make([]int64, 0, len(got))
		for _, g := range got {
			out.Patients = append(out.Patients, g.s)
			keys = append(keys, g.key.ID)
		}
		return r.addValues(ctx, level, keys, fields, hide, out)
	}
}

// addValues reads the topics of the rows just loaded, whose ids are keys in
// their order, into out.Topics (addTopics), and the values of the fields
// asked into out.Values, which it leaves empty when no field was asked.
func (r SearchReader[T]) addValues(ctx context.Context, level query.Level, keys []int64, fields []string, hide bool, out *tenant.SearchResult) error {
	if err := r.addTopics(ctx, level, keys, out); err != nil {
		return err
	}
	if len(fields) == 0 {
		return nil
	}
	v, err := r.values(ctx, level, keys, fields, hide)
	out.Values = v
	return err
}

// seenTotals replaces the totals of patients (their studies, instances and
// bytes) with the totals of the studies not archived as received: the
// patient's own counters include the others, and a caller who may not learn
// the original values would learn from the difference that they exist and how
// large they are.
func (r SearchReader[T]) seenTotals(ctx context.Context, patients []patientRow) error {
	ids := make([]int64, len(patients))
	for i, s := range patients {
		ids[i] = s.key.ID
	}
	list, err := r.SQL.IDs(ids)
	if err != nil {
		return err
	}
	b := &builder{c: r.SQL}
	b.where(r.SQL.InIDs("patient_id", "%s"), list)
	b.cond = append(b.cond, "NOT as_received")
	read := b.one("patient_id, count(*), CAST(COALESCE(SUM(instance_count), 0) AS BIGINT), CAST(COALESCE(SUM(bytes), 0) AS BIGINT)", "studies")
	read.SQL += " GROUP BY patient_id"
	type totals struct{ studies, instances, bytes int64 }
	seen := map[int64]totals{}
	err = r.Run.Rows(ctx, "the patients' totals cannot be read", read, func(row Row) error {
		var id int64
		var t totals
		if err := row.Scan(&id, &t.studies, &t.instances, &t.bytes); err != nil {
			return err
		}
		seen[id] = t
		return nil
	})
	if err != nil {
		return err
	}
	for i := range patients {
		t := seen[patients[i].key.ID]
		patients[i].s.Studies, patients[i].s.Instances, patients[i].s.Bytes = t.studies, t.instances, t.bytes
	}
	return nil
}
