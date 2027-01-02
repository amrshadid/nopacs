// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/testkit"
)

// wholeRead is a statement a look may send that reads every row of the
// instances or the series.
type wholeRead struct {
	// statement is a part of it no other statement holds.
	statement string
	// reason says why it may.
	reason string
}

// wholeReads are the statements of the looks that may read every instance or
// every series. An entry no look sends any more fails too, so the list says
// what is still so.
var wholeReads = []wholeRead{
	{"MAX(size)", "the largest instance held, which the lease of a repair must outlast: asked only while a repair waits, at most once an hour"},
}

// checkPlans fails for each statement of a look that reads every row of the
// instances or the series and is not in wholeReads. The plan is asked of the
// database itself, so neither the text nor the order of a statement has to be
// read here.
func (g *growthRig) checkPlans(t *testing.T, results []testkit.GrowthResult) {
	t.Helper()
	var plan func(statement string) string
	if g.postgres != "" {
		plan = g.postgresPlan(t)
	} else {
		plan = g.sqlitePlan(t)
	}
	used := make([]bool, len(wholeReads))
	seen := map[string]bool{}
	for _, r := range results {
		for _, s := range r.Large.Statements {
			if seen[s] {
				continue
			}
			seen[s] = true
			why := plan(s)
			if why == "" {
				continue
			}
			at := slices.IndexFunc(wholeReads, func(w wholeRead) bool { return strings.Contains(s, w.statement) })
			if at < 0 {
				t.Errorf("%s reads every row of a tenant at each look (%s): %s", r.Name, why, s)
				continue
			}
			used[at] = true
		}
	}
	for i, w := range wholeReads {
		if !used[i] {
			t.Errorf("no look reads every row by %q any more: take it out of wholeReads", w.statement)
		}
	}
	t.Logf("%d statements planned, %d listed as reading every row", len(seen), len(wholeReads))
}

// bigTables are the tables of a tenant with a row per instance or series.
var bigTables = []string{"instances", "series"}

// sqlitePlan returns how a statement's plan is read on SQLite: it answers
// why the statement reads every row of a big table, or "". The program SQLite
// makes of the statement is read (EXPLAIN), not its description, which names
// a table by the alias the statement gave it: a cursor opened on a big table
// or on an index of it and taken to its first or last row, or counted whole,
// walks it, where one that looks a key up seeks.
func (g *growthRig) sqlitePlan(t *testing.T) func(statement string) string {
	t.Helper()
	db := g.raw()
	roots := map[int64]string{}
	rows, err := db.QueryContext(g.ctx, `SELECT rootpage, name, tbl_name FROM sqlite_master WHERE rootpage > 0`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var page int64
		var name, table string
		if err := rows.Scan(&page, &name, &table); err != nil {
			t.Fatal(err)
		}
		if slices.Contains(bigTables, table) {
			roots[page] = name
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(roots) <= len(bigTables) {
		t.Fatalf("the schema shows %d tables and indexes of the big tables", len(roots))
	}
	return func(statement string) string {
		// Enough values for any statement's parameters: what they are does
		// not change the program.
		args := make([]any, strings.Count(statement, "?"))
		rows, err := db.QueryContext(g.ctx, "EXPLAIN "+statement, args...) // #nosec G202 -- a statement the driver sent.
		if err != nil {
			t.Fatalf("no plan: %v\n%s", err, statement)
		}
		defer func() { _ = rows.Close() }()
		cursors := map[int64]string{}
		why := ""
		for rows.Next() {
			var addr, p1, p2, p3, p5 int64
			var opcode string
			var p4, comment any
			if err := rows.Scan(&addr, &opcode, &p1, &p2, &p3, &p4, &p5, &comment); err != nil {
				t.Fatal(err)
			}
			switch opcode {
			case "OpenRead", "OpenWrite", "ReopenIdx":
				if name, ok := roots[p2]; ok && p3 == 0 {
					cursors[p1] = name
				}
			case "Rewind", "Last", "Count":
				if name, ok := cursors[p1]; ok {
					why = fmt.Sprintf("%s over %s", opcode, name)
				}
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return why
	}
}

// TestAWholeReadIsSeen guards checkPlans itself on SQLite: a walk of the
// instances or the series is seen through an alias, an index or a count, and
// a read by key is not one.
func TestAWholeReadIsSeen(t *testing.T) {
	plan := newGrowthRig(t, "").sqlitePlan(t)
	for _, c := range []struct {
		statement string
		whole     bool
	}{
		{`SELECT MAX(i.size) FROM instances i`, true},
		{`SELECT COUNT(*) FROM series`, true},
		{`SELECT s.label FROM studies JOIN series s ON s.study_id = studies.id WHERE s.label <> ?`, true},
		{`SELECT size FROM instances WHERE sop_instance_uid = ?`, false},
		{`SELECT COUNT(*) FROM jobs`, false},
	} {
		if why := plan(c.statement); (why != "") != c.whole {
			t.Errorf("%s: answered %q, want a whole read %v", c.statement, why, c.whole)
		}
	}
}

// planNode is one node of a plan Postgres explains in JSON.
type planNode struct {
	Type     string     `json:"Node Type"`
	Relation string     `json:"Relation Name"`
	Cond     string     `json:"Index Cond"`
	Filter   string     `json:"Filter"`
	Plans    []planNode `json:"Plans"`
}

// postgresPlan is sqlitePlan on Postgres. What still scans a big table with
// that made the last choice, or walks an index of it with no condition, has
// no index to read less by.
func (g *growthRig) postgresPlan(t *testing.T) func(statement string) string {
	t.Helper()
	plan := testkit.PostgresPlans(t, g.postgres)
	return func(statement string) string {
		b := plan(statement)
		if b == nil {
			return ""
		}
		var plans []struct{ Plan planNode }
		if err := json.Unmarshal(b, &plans); err != nil || len(plans) != 1 {
			t.Fatalf("a plan that is not read: %v\n%s", err, b)
		}
		return wholeScan(plans[0].Plan, false)
	}
}

// wholeScan returns the scan at or below n that reads every row of a big
// table, or "". Under a limit a walk of an index that drops no row ends with
// the limit; a sort or a sum in between reads all of it again.
func wholeScan(n planNode, limited bool) string {
	switch {
	case n.Type == "Limit":
		limited = true
	case n.Type == "Sort", n.Type == "Aggregate", n.Type == "Hash", n.Type == "WindowAgg":
		limited = false
	case slices.Contains(bigTables, n.Relation):
		whole := n.Type == "Seq Scan" || strings.HasPrefix(n.Type, "Index") && n.Cond == ""
		if whole && (!limited || n.Filter != "") {
			return n.Type + " of " + n.Relation
		}
	}
	for _, c := range n.Plans {
		if s := wholeScan(c, limited); s != "" {
			return s
		}
	}
	return ""
}

// TestEveryTenantLoopIsCounted guards the table of looks against a loop
// added to startSet and not to it, whose statements nobody would have
// counted: the loops are read from startSet itself.
func TestEveryTenantLoopIsCounted(t *testing.T) {
	g := newGrowthRig(t, "")
	var listed []string
	for _, l := range g.looks() {
		listed = append(listed, l.loop)
	}
	started := loopsStarted(t)
	if len(started) < 10 {
		t.Fatalf("startSet was read as starting %q only", started)
	}
	for _, s := range started {
		if !slices.Contains(listed, s) {
			t.Errorf("startSet starts %s, which has no look in growthRig.looks: what each look of it costs is not held", s)
		}
	}
	for _, l := range listed {
		if !slices.Contains(started, l) {
			t.Errorf("growthRig.looks has a look of %s, which startSet does not start", l)
		}
	}
}

// loopsStarted returns the loops startSet starts, each as the function it
// gives run: the method of a worker ("ret.run"), of one made on the spot
// ("tenantBatches.run"), the function that makes the loop ("w.quota.watch"),
// or the first call of a function written there ("repl.Run").
func loopsStarted(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "tenantwork.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range file.Decls {
		f, ok := d.(*ast.FuncDecl)
		if !ok || f.Name.Name != "startSet" {
			continue
		}
		routines := 0
		ast.Inspect(f.Body, func(n ast.Node) bool {
			if _, ok := n.(*ast.GoStmt); ok {
				routines++
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if name, ok := call.Fun.(*ast.Ident); !ok || name.Name != "run" || len(call.Args) != 1 {
				return true
			}
			name := loopName(call.Args[0])
			if name == "" {
				t.Errorf("startSet starts a loop in a way loopsStarted does not read, at byte %d of tenantwork.go", call.Pos())
			}
			out = append(out, name)
			return true
		})
		if routines != 1 {
			t.Errorf("startSet has %d go statements, want the one of run: a loop started beside run is not seen here", routines)
		}
	}
	return out
}

// loopName returns the name loopsStarted gives the loop e is.
func loopName(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.ParenExpr:
		return loopName(e.X)
	case *ast.UnaryExpr:
		return loopName(e.X)
	case *ast.CompositeLit:
		return loopName(e.Type)
	case *ast.CallExpr:
		return loopName(e.Fun)
	case *ast.SelectorExpr:
		if x := loopName(e.X); x != "" {
			return x + "." + e.Sel.Name
		}
	case *ast.FuncLit:
		name := ""
		ast.Inspect(e.Body, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok && name == "" {
				name = loopName(call)
			}
			return name == ""
		})
		return name
	}
	return ""
}

// periodic are the functions of this package that work on a ticker of their
// own, and what each look of theirs reads. Those of a tenant's loops are
// counted (growthRig.looks); what the others read does not grow with a
// tenant's instances or series.
var periodic = map[string]string{
	"tenantWork.Start":         "the master's tenants, a page at a time, and each one's state",
	"listCacheBound.Start":     "one setting of the master",
	"keyExpiries.Start":        "the master's keys, a page at a time, and the time they were last looked at",
	"backupWatch.Start":        "the master's last backup, and its audit entries since",
	"backupSchedule.Start":     "the master's settings and its backups",
	"tenantStorages.sweepLoop": "no database: the temporary files of the directory storages open",
	"packageSweeper.Start":     "counted: packageSweeper.round",
	"commitmentSweeper.Start":  "counted: commitmentSweeper.round",
	"quarantineWatch.Run":      "counted: w.quarantine.watch",
	"quotaWatch.Run":           "counted: w.quota.watch",
	"operationsWatch.Run":      "counted: w.ops.watch",
	"tenantRepairs.autoLoop":   "counted: r.autoLoop",
	"tenantRetention.run":      "counted: ret.run",
	"tenantWorklist.run":       "counted: tenantWorklist.run",
	"tenantPrepared.run":       "counted: tenantPrepared.run",
}

// TestEveryPeriodicLookIsListed guards periodic against a ticker added to
// this package and not to it: whoever adds one says what its look reads.
func TestEveryPeriodicLookIsListed(t *testing.T) {
	packages, err := parser.ParseDir(token.NewFileSet(), ".", func(f fs.FileInfo) bool { return !strings.HasSuffix(f.Name(), "_test.go") }, 0) //nolint:staticcheck // SA1019: no build tag of this package hides a ticker, and no types are needed.
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, p := range packages {
		for _, file := range p.Files {
			for _, d := range file.Decls {
				f, ok := d.(*ast.FuncDecl)
				if !ok || f.Body == nil {
					continue
				}
				ast.Inspect(f.Body, func(n ast.Node) bool {
					if call, ok := n.(*ast.CallExpr); ok && loopName(call) == "time.NewTicker" {
						found[funcName(f)] = true
					}
					return true
				})
			}
		}
	}
	for f := range found {
		if periodic[f] == "" {
			t.Errorf("%s works on a ticker and is not in periodic: say there what each look of it reads", f)
		}
	}
	for f := range periodic {
		if !found[f] {
			t.Errorf("periodic lists %s, which works on no ticker any more", f)
		}
	}
}

// funcName returns the function's name after its receiver's type, if any.
func funcName(f *ast.FuncDecl) string {
	if f.Recv == nil || len(f.Recv.List) == 0 {
		return f.Name.Name
	}
	e := f.Recv.List[0].Type
	if p, ok := e.(*ast.StarExpr); ok {
		e = p.X
	}
	return loopName(e) + "." + f.Name.Name
}
