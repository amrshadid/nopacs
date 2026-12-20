// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// SearchExtraAttributes are the extra search attributes the drivers' plan
// tests add, in order, to a tenant holding no series yet, so each is ready
// at once under the number of its place from one: a text and a number.
var SearchExtraAttributes = []string{"ContrastBolusAgent", "PatientWeight"}

// AddSearchExtras adds SearchExtraAttributes to a store holding no series
// through its port and returns them, each ready.
func AddSearchExtras(tb testing.TB, s tenant.SearchExtras) []search.Extra {
	tb.Helper()
	var out []search.Extra
	for i, a := range SearchExtraAttributes {
		id := "sx-" + strconv.Itoa(i+1)
		x, _, err := s.AddSearchExtra(context.Background(), tenant.SearchExtraAdd{JobID: id, Attribute: a, Now: time.Now()},
			master.AuditEntry{ID: "audit-" + id, Time: time.Now(), LocalUser: "synthetic", Method: "Test", Outcome: master.OutcomeDone}, nil)
		if err != nil {
			tb.Fatalf("AddSearchExtra %s: %v", a, err)
		}
		if x.No != i+1 || x.State != search.ExtraReady {
			tb.Fatalf("%s was added as %+v, want ready under number %d", a, x, i+1)
		}
		out = append(out, x.Extra)
	}
	return out
}

// SearchExtraHeader is a header holding a value of each of
// SearchExtraAttributes, in the DICOM JSON form a series' metadata keeps,
// for BenchCommitSeriesHeader.
var SearchExtraHeader = []byte(`{"00080060":{"vr":"CS","Value":["MR"]},"00180010":{"vr":"LO","Value":["Omnipaque 350"]},` +
	`"00101030":{"vr":"DS","Value":[72.5]}}`)

// SearchExtraFill writes the rows of SearchExtraAttributes for every series
// of the catalog the drivers' fillCatalog writes, in SQL both databases
// read: each series' contrast agent "Agent N" with N its id modulo 5,000
// (six series a value), and its weight its id modulo 10,000; and the same
// agents again under six numbers no attribute holds, so only the
// attribute's number, which leads each index, tells its rows from the
// others'.
var SearchExtraFill = []string{
	`INSERT INTO ` + search.ExtraTable + ` (series_id, attr_no, place, name_group, value, folded, number)
	 SELECT id, 1, 0, 0, 'Agent ' || CAST(id % 5000 AS TEXT), 'agent ' || CAST(id % 5000 AS TEXT), NULL FROM series`,
	`INSERT INTO ` + search.ExtraTable + ` (series_id, attr_no, place, name_group, value, folded, number)
	 SELECT id, 2, 0, 0, CAST(id % 10000 AS TEXT), NULL, id % 10000 FROM series`,
	`INSERT INTO ` + search.ExtraTable + ` (series_id, attr_no, place, name_group, value, folded, number)
	 SELECT s.id, n.attr_no, 0, 0, 'Agent ' || CAST(s.id % 5000 AS TEXT), 'agent ' || CAST(s.id % 5000 AS TEXT), NULL
	 FROM series s CROSS JOIN (SELECT 3 AS attr_no UNION ALL SELECT 4 UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7
	   UNION ALL SELECT 8) n`,
}

// SearchExtraCase is a search of an extra attribute whose plan a driver
// checks: the index it is to be served by and the statement that reads its
// answer from the catalog.
type SearchExtraCase struct {
	// Cond is the condition.
	Cond string
	// Level is the level of the rows listed.
	Level query.Level
	// Index is the index of the values table the plan is to use.
	Index string
	// Want reads the references of the rows the search keeps, in SQL both
	// databases read.
	Want string
}

// SearchExtraPlans are searches of SearchExtraAttributes over the catalog
// SearchExtraFill completes: an exact and a folded comparison, a list, a
// prefix, a range of a number and a "has" of a study from its series.
var SearchExtraPlans = []SearchExtraCase{
	{`ContrastBolusAgent == "Agent 7"`, query.LevelSeries, "series_search_extra_by_value", `SELECT ref FROM series WHERE id % 5000 = 7`},
	{`ContrastBolusAgent in ("Agent 7", "Agent 9")`, query.LevelSeries, "series_search_extra_by_value",
		`SELECT ref FROM series WHERE id % 5000 IN (7, 9)`},
	{`ContrastBolusAgent = "AGENT 7"`, query.LevelSeries, "series_search_extra_by_folded", `SELECT ref FROM series WHERE id % 5000 = 7`},
	{`ContrastBolusAgent nocase prefix "agent 499"`, query.LevelSeries, "series_search_extra_by_folded",
		`SELECT ref FROM series WHERE id % 5000 = 499 OR id % 5000 BETWEEN 4990 AND 4999`},
	{`PatientWeight between 10 and 11`, query.LevelSeries, "series_search_extra_by_number", `SELECT ref FROM series WHERE id % 10000 IN (10, 11)`},
	{`has series (ContrastBolusAgent == "Agent 7")`, query.LevelStudy, "series_search_extra_by_value",
		`SELECT ref FROM studies WHERE id IN (SELECT study_id FROM series WHERE id % 5000 = 7)`},
}
