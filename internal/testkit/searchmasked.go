// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// SearchMaskedPatients is how many patients the catalog of the masked
// search cases holds (the drivers' fillCatalog, five studies a patient and
// six series a study): 200 studies, 1,200 series.
const SearchMaskedPatients = 40

// SearchMaskedFixture marks some of that catalog archived as received, in
// SQL both databases read: the first series of every third study of the
// first 20 patients (so a study holds hidden and seen series, and a
// patient hidden and seen studies, while the other 20 hold none), and
// every series of pat-000002 (a patient with no study left to see); then
// each study holding such a series, as the catalog keeps it.
var SearchMaskedFixture = []string{
	`UPDATE series SET as_received = TRUE WHERE (id % 6 = 1 AND study_id % 3 = 0 AND study_id <= 100) OR study_id BETWEEN 6 AND 10`,
	`UPDATE studies SET as_received = EXISTS (SELECT 1 FROM series c WHERE c.study_id = studies.id AND c.as_received)`,
}

// SearchMaskedPerturb changes values read from the files of the rows
// archived as received: their studies' dates and their series' modality
// in the search table. A masked search answers the same before and after.
var SearchMaskedPerturb = []string{
	`UPDATE studies SET study_date = '20240101' WHERE as_received`,
	`UPDATE series_search SET modality = 'MR', modality_folded = 'mr' WHERE series_id IN (SELECT id FROM series WHERE as_received)`,
}

// searchMaskedHidden reads the references of the rows a masked key may not
// see: the series and studies archived as received, and the patients with
// no other study.
var searchMaskedHidden = []string{
	`SELECT ref FROM series WHERE as_received`,
	`SELECT ref FROM studies WHERE as_received`,
	`SELECT p.ref FROM patients p WHERE NOT EXISTS (SELECT 1 FROM studies s WHERE s.patient_id = p.id AND NOT s.as_received)`,
}

// SearchMaskedCase is a search a masked key makes over that catalog.
type SearchMaskedCase struct {
	// Cond is the condition, as query.Parse reads it.
	Cond string
	// Level is the level of the rows listed.
	Level query.Level
	// Some says the masked answer holds a row, None that it holds none
	// (a condition that depends on whether a patient holds rows it may not
	// see); neither, that it may hold rows or none.
	Some, None bool
}

// SearchMaskedCases are "has", "every" and their negations of a study and
// a patient from series, of series and a patient from studies, and of
// studies and series from patients, alone, in an "or" with a condition of
// the row, and one inside the other up and down the levels; each beside a
// condition an index serves.
var SearchMaskedCases = []SearchMaskedCase{
	{Cond: `Modality == "MR" and has study (study.label == "stu-1")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not has study (study.label == "stu-1")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and every study (study.label == "stu-1")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not every study (study.label == "stu-1")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and has study (study.date >= 2020-01-01)`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not has study (study.date >= 2020-01-01)`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and has patient (patient.label == "pat-000002")`, Level: query.LevelSeries, None: true},
	{Cond: `Modality == "MR" and not has patient (patient.label == "pat-000002")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and every patient (patient.label prefix "pat-00000")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not every patient (patient.label prefix "pat-00000")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality in ("MR", "CT") and (not has study (study.label == "stu-1") or Modality == "CT")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not has study (has patient (patient.label prefix "pat-00001"))`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and has study (not has series (Modality == "XA"))`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not has study (has series (Modality == "PT"))`, Level: query.LevelSeries},
	{Cond: `Modality == "MR" and not has study (every series (Modality in ("MR", "CT", "PT", "SR")))`, Level: query.LevelSeries},
	{Cond: `Modality == "MR" and has patient (has study (study.date >= 2020-01-01))`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not has patient (has study (study.label == "stu-3"))`, Level: query.LevelSeries, None: true},
	{Cond: `Modality == "MR" and has patient (not has study (study.label == "stu-9"))`, Level: query.LevelSeries, None: true},
	{Cond: `study.label == "stu-1" and has series (Modality == "MR")`, Level: query.LevelStudy, Some: true},
	{Cond: `study.label == "stu-1" and not has series (Modality == "XA")`, Level: query.LevelStudy, Some: true},
	{Cond: `study.label == "stu-1" and every series (Modality in ("MR", "CT", "PT", "SR"))`, Level: query.LevelStudy, Some: true},
	{Cond: `study.label == "stu-1" and not every series (Modality == "MR")`, Level: query.LevelStudy, Some: true},
	{Cond: `study.label == "stu-1" and not has patient (patient.label == "pat-000003")`, Level: query.LevelStudy, Some: true},
	{Cond: `study.label == "stu-1" and has patient (every study (study.date >= 2010-01-01))`, Level: query.LevelStudy, None: true},
	{Cond: `study.label == "stu-1" and has patient (not every study (study.date >= 2020-01-01))`, Level: query.LevelStudy, Some: true},
	{Cond: `study.label == "stu-2" and (not has patient (patient.label prefix "pat-00001") or study.date >= 2020-01-01)`, Level: query.LevelStudy, Some: true},
	{Cond: `patient.label prefix "pat-0000" and has study (study.label == "stu-2" and study.date >= 2020-01-01)`, Level: query.LevelPatient, Some: true},
	{Cond: `patient.label prefix "pat-0000" and not has study (study.label == "stu-9")`, Level: query.LevelPatient, None: true},
	{Cond: `patient.label prefix "pat-0000" and every study (study.date >= 2010-01-01)`, Level: query.LevelPatient, None: true},
	{Cond: `patient.label prefix "pat-0000" and not every study (study.date >= 2020-01-01)`, Level: query.LevelPatient, Some: true},
	{Cond: `patient.label prefix "pat-0000" and has series (Modality == "MR")`, Level: query.LevelPatient, Some: true},
	{Cond: `patient.label prefix "pat-0000" and not has series (Modality == "XA")`, Level: query.LevelPatient, None: true},
}

// SearchMaskedPlans are the negations of "has" and "every" a masked key's
// search writes as a probe of the rows that belong with each row found
// (a correlated EXISTS or NOT EXISTS), whose plans the drivers check on the
// catalog of SearchHasCases: from series, studies and patients.
var SearchMaskedPlans = []SearchMaskedCase{
	{Cond: `Modality == "PT" and not has study (study.label == "stu-1")`, Level: query.LevelSeries},
	{Cond: `Modality == "PT" and every study (study.label == "stu-1")`, Level: query.LevelSeries},
	{Cond: `Modality == "PT" and not every study (study.label == "stu-1")`, Level: query.LevelSeries},
	{Cond: `Modality == "PT" and not has patient (patient.label == "pat-000500")`, Level: query.LevelSeries},
	{Cond: `study.label == "stu-1" and not has series (Modality == "XA")`, Level: query.LevelStudy},
	{Cond: `study.label == "stu-1" and not every series (Modality == "XA")`, Level: query.LevelStudy},
	{Cond: `patient.label prefix "pat-00050" and not every study (study.label == "stu-1")`, Level: query.LevelPatient},
	{Cond: `patient.label prefix "pat-00050" and not has study (study.label == "stu-1")`, Level: query.LevelPatient},
}

// SearchMasked is what CheckSearchMasked runs on a driver: its search, the
// references a statement reads, and statements to run.
type SearchMasked struct {
	// Search is the tenant's search.
	Search func(context.Context, tenant.SearchQuery) (tenant.SearchResult, error)
	// Refs returns the references a statement reads.
	Refs func(tb testing.TB, statement string) []string
	// Exec runs statements, failing tb on an error.
	Exec func(tb testing.TB, statements ...string)
}

// CheckSearchMasked marks a catalog of SearchMaskedPatients patients
// (searched already, its series' search rows written) with
// SearchMaskedFixture and runs each of SearchMaskedCases with and without a
// masked key's restriction, paged and counted, before and after
// SearchMaskedPerturb. The masked answer holds no hidden row, no row the
// unrestricted answer lacks, and is the same before and after the hidden
// rows' values change; its count is its rows.
func CheckSearchMasked(t *testing.T, d SearchMasked) {
	t.Helper()
	d.Exec(t, SearchMaskedFixture...)
	hidden := map[string]bool{}
	for _, s := range searchMaskedHidden {
		refs := d.Refs(t, s)
		if len(refs) == 0 {
			t.Fatalf("%s reads no row: the catalog hides nothing and proves nothing", s)
		}
		for _, r := range refs {
			hidden[r] = true
		}
	}
	before := make([][]string, len(SearchMaskedCases))
	for i, c := range SearchMaskedCases {
		before[i] = checkMaskedCase(t, d, c, hidden)
	}
	d.Exec(t, SearchMaskedPerturb...)
	for i, c := range SearchMaskedCases {
		if got := checkMaskedCase(t, d, c, hidden); !slices.Equal(got, before[i]) {
			t.Errorf("%s at %s: the masked answer changed with the values of rows archived as received: %v, then %v", c.Cond, c.Level, before[i], got)
		}
	}
}

// checkMaskedCase returns the masked answer of c, checked against the
// hidden rows and the unrestricted answer.
func checkMaskedCase(t *testing.T, d SearchMasked, c SearchMaskedCase, hidden map[string]bool) []string {
	t.Helper()
	n, err := query.Parse(c.Cond)
	if err != nil {
		t.Fatal(err)
	}
	open := maskedAnswer(t, d, n, c.Level, false)
	masked := maskedAnswer(t, d, n, c.Level, true)
	opened := map[string]bool{}
	for _, r := range open {
		opened[r] = true
	}
	for _, r := range masked {
		if hidden[r] {
			t.Errorf("%s at %s: the masked answer holds %s, which is archived as received", c.Cond, c.Level, r)
		}
		if !opened[r] {
			t.Errorf("%s at %s: the masked answer holds %s, which the unrestricted answer lacks", c.Cond, c.Level, r)
		}
	}
	if c.Some && len(masked) == 0 {
		t.Errorf("%s at %s: the masked answer holds no row; it proves nothing", c.Cond, c.Level)
	}
	if c.None && len(masked) != 0 {
		t.Errorf("%s at %s: the masked answer holds %v, which depends on rows the key may not learn of", c.Cond, c.Level, masked)
	}
	return masked
}

// maskedAnswer returns the references of every row a search keeps, read in
// pages of seven, and checks the pages repeat no row and the count is the
// rows.
func maskedAnswer(t *testing.T, d SearchMasked, n query.Node, level query.Level, hide bool) []string {
	t.Helper()
	q := tenant.SearchQuery{Level: level, Condition: n, Page: master.Page{Limit: 7}, Hide: hide, Now: time.Now()}
	var out []string
	seen := map[string]bool{}
	for range 1000 {
		r, err := d.Search(context.Background(), q)
		if err != nil {
			t.Fatalf("%s at %s (masked %v): %v", query.Print(n), level, hide, err)
		}
		var ids []string
		for _, c := range r.Patients {
			ids = append(ids, c.ID)
		}
		for _, c := range r.Studies {
			ids = append(ids, c.ID)
		}
		for _, c := range r.Series {
			ids = append(ids, c.ID)
		}
		for _, id := range ids {
			if seen[id] {
				t.Errorf("%s at %s (masked %v): %s is on two pages", query.Print(n), level, hide, id)
			}
			seen[id] = true
		}
		out = append(out, ids...)
		if r.Next == "" {
			break
		}
		q.Page.Cursor = r.Next
	}
	q.Page, q.Count, q.CountRows = master.Page{Limit: 1}, true, 100000
	r, err := d.Search(context.Background(), q)
	if err != nil {
		t.Fatalf("%s at %s (masked %v), counted: %v", query.Print(n), level, hide, err)
	}
	if !r.Counted || r.AtLeast || r.Total != int64(len(out)) {
		t.Errorf("%s at %s (masked %v): counted %d (at least %v), paged %d rows", query.Print(n), level, hide, r.Total, r.AtLeast, len(out))
	}
	slices.Sort(out)
	return out
}
