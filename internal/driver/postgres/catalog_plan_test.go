// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// catalogIndexes are the names Postgres gives the catalog's unique
// constraints, as the schema names them.
var catalogIndexes = testkit.CatalogIndexes{PatientsFolded: "patients_folded_key", StudiesFolded: "studies_folded_key",
	SeriesFolded: "series_folded_key", InstancesKey: "instances_pkey",
	InstancesBySeries: "instances_by_series"}

// fillCatalog writes a catalog of patients patients, five studies each and
// six series a study with two instances each, straight through SQL into a
// migrated tenant schema, with the values the reads filter by spread as a
// real tenant's are, the rare values of testkit given to the oldest rows,
// and analyzes it. The series are written in an order unrelated to their
// patients, as receptions of many patients at once write them: a patient's
// series are then spread through the table, and the planner weighs an ordered
// walk of an index (a page read for each row) against sorting the rows.
func fillCatalog(tb testing.TB, conn *pgx.Conn, patients int) {
	tb.Helper()
	studies, seriesList := patients*5, patients*30
	at := func(expr string) string {
		return `timestamptz 'epoch' + (` + expr + `)::bigint * interval '1 microsecond'`
	}
	patient := `'pat-' || lpad(((i - 1) / 5 + 1)::text, 6, '0')`
	seriesPatient := `'pat-' || lpad(((i - 1) / 30 + 1)::text, 6, '0')`
	seriesStudy := `'stu-' || (((i - 1) / 6) % 5)`
	description := `CASE i % 5 WHEN 0 THEN 'T1 MPRAGE ' || i WHEN 1 THEN 'Localizer' WHEN 2 THEN 'DWI b1000' WHEN 3 THEN '' ELSE 'Scout ' || i END`
	mustExec(tb, conn,
		`SET maintenance_work_mem = '256MB'`,
		fmt.Sprintf(`INSERT INTO patients (id, label, folded, created, updated, study_count, instance_count, bytes, ref) OVERRIDING SYSTEM VALUE
		 SELECT i, 'pat-' || lpad(i::text, 6, '0'), 'pat-' || lpad(i::text, 6, '0'), %s, %s, 5, 60, 60000, 'pat_' || lpad((i)::text, 16, '0')
		 FROM generate_series(1::bigint, %d) i`,
			at("i * 5000000"), at("i * 5000000"), patients),
		fmt.Sprintf(`INSERT INTO studies (id, study_uid, patient_id, label, folded, storage, created, patient_label, patient_folded, study_date,
		   receiver, series_count, instance_count, bytes, updated, ref, patient_ref) OVERRIDING SYSTEM VALUE
		 SELECT i, '2.25.1.' || i, (i - 1) / 5 + 1, 'stu-' || ((i - 1) %% 5), 'stu-' || ((i - 1) %% 5), 'store', %s, %s, %s,
		   CASE WHEN i %% 50 = 0 THEN '' ELSE (2010 + i %% 15)::text || lpad((i %% 12 + 1)::text, 2, '0') || lpad((i %% 28 + 1)::text, 2, '0') END,
		   'recv' || (i %% 3), 6, 12, 12000, %s, 'stu_' || lpad((i)::text, 16, '0'), 'pat_' || lpad(((i - 1) / 5 + 1)::text, 16, '0')
		 FROM generate_series(1::bigint, %d) i`,
			at("i * 1000000"), patient, patient, at("i * 1000000"), studies),
		fmt.Sprintf(`INSERT INTO series (id, study_id, series_uid, label, folded, instances, bytes, manifest_sha256, created, updated,
		   patient_label, patient_folded, study_label, study_folded, storage, modality, series_description, description_folded,
		   series_number, receiver, ref, study_ref, patient_ref) OVERRIDING SYSTEM VALUE
		 SELECT i, (i - 1) / 6 + 1, '2.25.2.' || i, 'ser-' || ((i - 1) %% 6), 'ser-' || ((i - 1) %% 6), 2, 2000, NULL, %s, %s,
		   %s, %s, %s, %s, 'store', CASE i %% 4 WHEN 0 THEN 'MR' WHEN 1 THEN 'CT' WHEN 2 THEN 'PT' ELSE 'SR' END, %s, lower(%s),
		   (i - 1) %% 6 + 1, 'recv' || (((i - 1) / 6 + 1) %% 3), 'ser_' || lpad((i)::text, 16, '0'), 'stu_' || lpad(((i - 1) / 6 + 1)::text, 16, '0'),
		   'pat_' || lpad(((i - 1) / 30 + 1)::text, 16, '0') FROM generate_series(1::bigint, %d) i ORDER BY hashint8(i)`,
			at("((i - 1) / 6 + 1) * 1000000 + i"), at("((i - 1) / 6 + 1) * 1000000 + i"), seriesPatient, seriesPatient, seriesStudy, seriesStudy,
			description, description, seriesList),
		`UPDATE studies SET receiver = '`+testkit.RareReceiver+`' WHERE id <= 10`,
		`UPDATE series SET receiver = '`+testkit.RareReceiver+`' WHERE study_id <= 10`,
		`UPDATE series SET modality = '`+testkit.RareModality+`' WHERE id <= 10`,
		`INSERT INTO study_modalities (study_id, modality, created)
		 SELECT DISTINCT c.study_id, c.modality, s.created FROM series AS c JOIN studies AS s ON s.id = c.study_id`,
		fmt.Sprintf(`INSERT INTO instances SELECT '2.25.3.' || i, (i - 1) / 2 + 1, 'rc', sha256(i::text::bytea), NULL, '', 0, 1000, 1000, now()
		   FROM generate_series(1::bigint, %d) i`, seriesList*2),
		// What a read looks up beside each row: a table with no rows is read
		// whole, which says nothing of its key.
		`INSERT INTO series_sidecars (series_uid, manifest_sha256, sha256)
		 SELECT series_uid, sha256(series_uid::bytea), sha256(series_uid::bytea) FROM series`,
		fmt.Sprintf(`INSERT INTO profile_versions (name, version, checksum, note, created_by_key, created, source, expanded)
		 SELECT 'profile-' || i, 1, repeat('0', 64), '', '', now(), '\x01', '\x01' FROM generate_series(1, %d) i`, max(patients/5, 1)),
		fmt.Sprintf(`INSERT INTO instance_damage (sop_instance_uid, finding_id, marked_at)
		 SELECT '2.25.3.' || i, 'finding', now() FROM generate_series(1::bigint, %d) i`, patients),
		`ANALYZE`)
}

// sampleCatalog reads the plan checks' arguments from the catalog: the
// rows of the series in the middle of its table, and of its study and
// patient.
func sampleCatalog(tb testing.TB, conn *pgx.Conn) testkit.CatalogSample {
	tb.Helper()
	ctx := context.Background()
	var v testkit.CatalogSample
	var created, sesCreated, subCreated time.Time
	var n int64
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM series`).Scan(&n); err != nil {
		tb.Fatal(err)
	}
	err := conn.QueryRow(ctx, `SELECT c.id, c.patient_label, c.study_label, c.label, c.patient_folded, c.study_folded, c.folded,
		c.description_folded, c.created, c.modality, c.receiver, s.id, s.created, s.patient_id, s.study_date, s.folded, sub.created,
		(SELECT min(sop_instance_uid) FROM instances WHERE series_id = c.id)
		FROM series AS c JOIN studies AS s ON s.id = c.study_id JOIN patients AS sub ON sub.id = s.patient_id
		WHERE c.id >= $1 AND c.modality <> '' AND s.study_date <> '' ORDER BY c.id LIMIT 1`, n/2).Scan(
		&v.SeriesID, &v.Series.Patient, &v.Series.Study, &v.Series.Series, &v.SeriesKey.PatientFolded, &v.SeriesKey.StudyFolded, &v.SeriesKey.Folded,
		&v.SeriesKey.DescriptionFolded, &created, &v.Modality, &v.Receiver, &v.StudyID, &sesCreated, &v.PatientID, &v.StudyDate,
		&v.StudyKey.Folded, &subCreated, &v.UID)
	if err != nil {
		tb.Fatal(err)
	}
	v.Patient, v.Study = v.Series.Patient, [2]string{v.Series.Patient, v.Series.Study}
	v.SeriesKey.ID, v.SeriesKey.Created = v.SeriesID, created.UTC()
	v.StudyKey.ID, v.StudyKey.Created, v.StudyKey.PatientFolded, v.StudyKey.StudyDate = v.StudyID, sesCreated.UTC(),
		label.Fold(v.Patient), v.StudyDate
	v.PatientKey = sqlkit.CatalogKey{ID: v.PatientID, Created: subCreated.UTC(), Folded: label.Fold(v.Patient)}
	return v
}

// pgPlanFault returns why a Postgres plan of a catalog read is not one
// range of the index the case names read in the list's order, or "": a
// sequential scan of any table, an explicit sort (Sort or Incremental
// Sort), a read of another index (but the one the case allows as well),
// for a page after a cursor (paged) an index scan with no Index Cond,
// which walks its index from one end, and for a list that keeps one value
// of a column an index scan that tests the column in a Filter with no
// Index Cond on it, which walks rows the value does not hold: a value few
// rows hold, or none, then reads the whole index.
//
// A subquery's plan (SubPlan) is a lookup run for each row, on a table or an
// index of its own: it must find its rows by an Index Cond, whichever index
// it reads.
//
// One sort is allowed: a list that keeps one value of a column (the series of
// one patient or one study) may find the value's rows by any index on that
// column and sort them, when the sort takes fewer rows than a page (pageRows,
// counted in the plan as it ran, or as the planner estimates it for a
// generic plan). Sorting what one page would hold costs about what reading
// the page does, and the planner chooses it when the rows of one value are
// scattered through the table, where an ordered walk costs a page read for
// each row; a value with many rows is estimated above a page and is checked
// as before.
func pgPlanFault(plan string, c testkit.CatalogPlanCase, pageRows int) string {
	index, column, paged := c.Index, c.Column, c.Paged
	small := column != "" && smallSort(plan, pageRows) && strings.Contains(plan, "Index Cond: ("+column+" =") || strings.Contains(plan, "Index Cond: (("+column+" =")
	if c.Also != "" && !usesIndex(plan, index) {
		index = c.Also
	}
	if !small && !usesIndex(plan, index) {
		return "it does not read " + c.Index
	}
	lines := strings.Split(plan, "\n")
	lookup := -1 // the indent of the SubPlan the line is in
	for i, line := range lines {
		l := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "->"))
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent <= lookup {
			lookup = -1
		}
		if lookup < 0 && strings.HasPrefix(l, "SubPlan ") {
			lookup = indent
		}
		switch {
		case strings.HasPrefix(l, "Seq Scan"):
			return "it reads a table whole: " + l
		case small && strings.HasPrefix(l, "Sort "):
		case strings.HasPrefix(l, "Sort") || strings.HasPrefix(l, "Incremental Sort"):
			return "it sorts rows instead of reading them in order: " + l
		case strings.HasPrefix(l, "Index Scan") || strings.HasPrefix(l, "Index Only Scan") || strings.HasPrefix(l, "Bitmap"):
			if lookup < 0 && !small && !usesIndex(l, index) && !strings.HasPrefix(l, "Bitmap Heap") {
				return "it reads another index than " + index + ": " + l
			}
			var cond, filter string
			for _, next := range lines[i+1:] {
				n := strings.TrimSpace(next)
				if strings.HasPrefix(n, "->") {
					break
				}
				switch {
				case strings.HasPrefix(n, "Index Cond:"):
					cond = n
				case strings.HasPrefix(n, "Filter:"):
					filter = n
				}
			}
			if lookup >= 0 {
				if cond == "" && !strings.HasPrefix(l, "Bitmap Heap") {
					return "a lookup beside each row walks its index from one end, with no Index Cond: " + l
				}
				continue
			}
			if paged && cond == "" && !strings.HasPrefix(l, "Bitmap Heap") {
				return "a page after a cursor walks its index from one end, with no Index Cond: " + l
			}
			if column != "" && strings.Contains(filter, column) && !strings.Contains(cond, column) {
				return "it tests " + column + " row by row (" + filter + ") instead of finding its value in the index: " + l
			}
		}
	}
	return ""
}

// sortRows matches the rows of a plan node: counted when it ran
// ("actual rows=30.00") or estimated ("rows=30 width").
var sortRows = regexp.MustCompile(`rows=(\d+)(?:\.\d+)? `)

// smallSort reports whether plan has an explicit Sort and every one of its
// sorts takes fewer than pageRows rows.
func smallSort(plan string, pageRows int) bool {
	found := false
	for _, line := range strings.Split(plan, "\n") {
		l := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "->"))
		if !strings.HasPrefix(l, "Sort ") || strings.HasPrefix(l, "Sort Key") || strings.HasPrefix(l, "Sort Method") {
			continue
		}
		m := sortRows.FindStringSubmatch(l)
		if m == nil {
			return false
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n >= pageRows {
			return false
		}
		found = true
	}
	return found
}

// tolerated reports whether a fault is one to log and not fail: a sort in a
// generic plan whose plan made for the values (the one before it, with
// fault customFault) has none.
func tolerated(why string, generic bool, customFault string) bool {
	return why != "" && generic && customFault == "" && strings.HasPrefix(why, "it sorts rows")
}

// usesIndex reports whether plan reads index.
func usesIndex(plan, index string) bool {
	return strings.Contains(plan, " using "+index+" ") || strings.Contains(plan, " on "+index+" ")
}

// TestCatalogPlans guards that every read of the catalog is a range of the
// index named for it in the order the list answers, on a catalog of tens of
// thousands of patients and hundreds of thousands of series, analyzed: for
// each statement the driver sends, the plan Postgres makes for the values
// used (EXPLAIN ANALYZE) and its generic plan (the one a prepared statement
// keeps, made for any value) are checked (pgPlanFault), a read of another
// index than the one named for it included. A list that keeps one value of
// a column is checked with a value a third of the rows hold, one ten rows
// hold and one no row holds. The statements of a modality's studies read
// by id and of a page's modalities are checked too.
func TestCatalogPlans(t *testing.T) {
	skipScale(t)
	address := newSchema(t)
	openTenantAt(t, address, "plans")
	conn := admin(t, address)
	began := time.Now()
	fillCatalog(t, conn, 10000)
	t.Logf("built in %v", time.Since(began))
	checkCatalogPlans(t, conn, sampleCatalog(t, conn), 0)
}

// fromTable matches the table a catalog read reads.
var fromTable = regexp.MustCompile(` FROM ([a-z_]+)`)

// tableRows returns the rows of the table a statement reads, as the
// planner's statistics count them.
func tableRows(t *testing.T, conn *pgx.Conn, statement string) int64 {
	t.Helper()
	m := fromTable.FindStringSubmatch(statement)
	if m == nil {
		t.Fatalf("no table in %s", statement)
	}
	var rows float64
	if err := conn.QueryRow(context.Background(), `SELECT reltuples FROM pg_class WHERE oid = $1::regclass`, m[1]).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	return int64(rows)
}

// checkCatalogPlans checks both plans of every catalog read with arguments
// from v (testkit.CatalogPlanCases and the two reads by a list of ids) and
// logs them. A read of a table of fewer than strictRows rows has its
// faults logged, not failed: reading a few thousand rows whole and
// sorting them is the planner's right choice, as a tenant of ten million
// instances has only that many patients and studies; TestCatalogPlans
// checks those reads at a size where it is not.
func checkCatalogPlans(t *testing.T, conn *pgx.Conn, v testkit.CatalogSample, strictRows int64) {
	t.Helper()
	const pageRows = 101
	cases := testkit.CatalogPlanCases(catalogSQL, v, catalogIndexes, pageRows)
	ids := []int64{v.StudyID, v.StudyID + 1, v.StudyID + 2}
	byID, err := catalogSQL.StudiesByID(ids)
	if err != nil {
		t.Fatal(err)
	}
	modalities, err := catalogSQL.ModalitiesOf(ids)
	if err != nil {
		t.Fatal(err)
	}
	cases = append(cases,
		testkit.CatalogPlanCase{Name: "a modality's studies by id", Read: byID, Index: "studies_pkey", Paged: true},
		testkit.CatalogPlanCase{Name: "a page's modalities", Read: modalities, Index: "study_modalities_pkey", Paged: true})
	for _, c := range cases {
		customFault := ""
		for _, generic := range []bool{false, true} {
			plan := planOf(t, connQuerier{conn}, generic, c.Read.SQL, c.Read.Args...)
			what := c.Name
			if generic {
				what += " (generic)"
			}
			t.Logf("%s:\n%s", what, plan)
			why := pgPlanFault(plan, c, pageRows)
			if !generic {
				customFault = why
			}
			if tolerated(why, generic, customFault) {
				// A prepared statement keeps a generic plan only when its
				// estimated cost is no higher than the plans made for the
				// values used (plancache.c), and the planner's default
				// estimate of a range with unknown bounds (a prefix) is a
				// few hundred rows, so it prices a sort of them below an
				// index walk; the plan made for the values is the one the
				// driver runs while it is the cheaper.
				t.Logf("%s: the generic plan sorts, and the plan made for the values does not: %s", what, why)
				continue
			}
			if why != "" {
				if rows := tableRows(t, conn, c.Read.SQL); rows < strictRows {
					t.Logf("%s, a table of %d rows: %s", what, rows, why)
				} else {
					t.Errorf("%s: %s", what, why)
				}
			}
		}
	}
}

// TestPlanFaultOfALookup guards how the plan check reads a subquery run for
// each row: by a key of its own index it passes; read whole, or walked with
// no condition, it is a fault, and so is a second index outside of it.
func TestPlanFaultOfALookup(t *testing.T) {
	plan := func(lookup string) string {
		return "Limit (actual rows=101.00 loops=1)\n  ->  Index Scan using studies_by_created on studies (actual rows=101.00 loops=1)\n" +
			"        SubPlan 1\n          ->  Aggregate (actual rows=1.00 loops=101)\n                ->  " + lookup
	}
	list := testkit.CatalogPlanCase{Index: "studies_by_created"}
	const key = "Index Only Scan using studies_by_patient_visit on studies v (actual rows=2.00 loops=101)\n                      Index Cond: (patient_id = studies.patient_id)"
	for _, c := range []struct {
		name  string
		plan  string
		fault bool
	}{
		{"a lookup by its key", plan(key), false},
		{"a lookup that reads a table whole", plan("Seq Scan on studies v (actual rows=2.00 loops=101)"), true},
		{"a lookup that walks its index", plan("Index Only Scan using studies_by_patient_visit on studies v (actual rows=2.00 loops=101)"), true},
		{"another index after the lookup", plan(key) + "\n  ->  Index Scan using studies_by_label on studies (actual rows=1.00 loops=1)\n        Index Cond: (label = 'a'::text)", true},
	} {
		if got := pgPlanFault(c.plan, list, 101); (got != "") != c.fault {
			t.Errorf("%s: fault %q, want a fault: %v", c.name, got, c.fault)
		}
	}
}

// TestPlanFaultSortAllowance guards what the plan check lets through: the
// sort of fewer rows than a page in a list that keeps one value of a column,
// and the sort of a generic plan whose plan for the values has no fault; and
// what it still refuses: a sort of a page's rows or more, a sort in a list
// that keeps no value, and a sort with no index condition on the column.
func TestPlanFaultSortAllowance(t *testing.T) {
	plan := func(rows string, cond string) string {
		return "Limit (actual rows=" + rows + ".00 loops=1)\n  ->  Sort (actual rows=" + rows + ".00 loops=1)\n" +
			"        Sort Key: study_folded COLLATE \"C\", folded COLLATE \"C\"\n" +
			"        ->  Bitmap Heap Scan on series (actual rows=" + rows + ".00 loops=1)\n" +
			"              Recheck Cond: " + cond + "\n" +
			"              ->  Bitmap Index Scan on series_by_label (actual rows=" + rows + ".00 loops=1)\n" +
			"                    Index Cond: " + cond
	}
	one := testkit.CatalogPlanCase{Index: "series_by_label", Column: "patient_folded"}
	for _, c := range []struct {
		name  string
		plan  string
		cs    testkit.CatalogPlanCase
		fault bool
	}{
		{"a sort of fewer rows than a page", plan("30", "(patient_folded = 'a'::text)"), one, false},
		{"a sort after a cursor", plan("30", "((patient_folded = 'a'::text) AND (ROW(a, b) > ROW(1, 2)))"), one, false},
		{"a sort of a page's rows", plan("101", "(patient_folded = 'a'::text)"), one, true},
		{"a sort in a list of no one value", plan("30", "(patient_folded = 'a'::text)"), testkit.CatalogPlanCase{Index: "other"}, true},
		{"a sort not conditioned on the column", plan("30", "(study_id = 1)"), one, true},
	} {
		if got := pgPlanFault(c.plan, c.cs, 101); (got != "") != c.fault {
			t.Errorf("%s: fault %q, want a fault: %v", c.name, got, c.fault)
		}
	}
	const sorts = "it sorts rows instead of reading them in order: Sort"
	if !tolerated(sorts, true, "") || tolerated(sorts, true, "it reads a table whole") || tolerated(sorts, false, "") ||
		tolerated("it reads a table whole", true, "") {
		t.Error("a generic plan's sort is let through only when the plan for the values has no fault")
	}
}
