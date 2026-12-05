// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/network"
)

// The DICOM Conformance Statement (PS3.2) is written by hand at the
// repository's root. The tests below read three kinds of its tables and
// compare them with the code: the Storage SOP classes and the transfer
// syntaxes a receiver accepts by default, and the DIMSE statuses each
// service answers. A table the code no longer agrees with tells a modality
// or a viewer something false about the archive.

// repoRoot is the repository's root, seen from this package's directory,
// where go test runs.
const repoRoot = "../../.."

// statementFile is the Conformance Statement, from the root.
const statementFile = "CONFORMANCE.md"

// keepDated is what every failure adds: PS3.2 A.3.1 asks a statement to
// carry its date and a revision history, so a reader can tell which
// statement describes the build they run.
const keepDated = "; when a table changes, change the date on the statement's cover and keep its revision history true (one row until the first release, a row per release after it)"

// readStatement returns the statement's lines.
func readStatement(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, statementFile))
	if err != nil {
		t.Fatalf("reading the Conformance Statement: %v", err)
	}
	return strings.Split(string(b), "\n")
}

// headingNumber is the section number a heading may begin with ("4.2.1.4 ").
var headingNumber = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*\s+`)

// tableUnder returns the body rows of the first table after the heading
// whose title, its section number aside, is title: each row's cells,
// trimmed. A missing heading or table fails the test, naming it.
func tableUnder(t *testing.T, lines []string, title string) [][]string {
	t.Helper()
	start := -1
	for i, l := range lines {
		if !strings.HasPrefix(l, "#") {
			continue
		}
		h := strings.TrimSpace(strings.TrimLeft(l, "#"))
		if headingNumber.ReplaceAllString(h, "") == title {
			start = i + 1
			break
		}
	}
	if start < 0 {
		t.Fatalf("%s has no heading %q", statementFile, title)
	}
	var rows [][]string
	for i := start; i < len(lines); i++ {
		l := strings.TrimSpace(lines[i])
		if strings.HasPrefix(l, "#") && rows == nil {
			t.Fatalf("%s: no table under the heading %q", statementFile, title)
		}
		if !strings.HasPrefix(l, "|") {
			if rows != nil {
				break
			}
			continue
		}
		cells := strings.Split(strings.Trim(l, "|"), "|")
		for j := range cells {
			cells[j] = strings.TrimSpace(cells[j])
		}
		rows = append(rows, cells)
	}
	if len(rows) < 2 {
		t.Fatalf("%s: the table under %q has no rows", statementFile, title)
	}
	return rows[2:] // the header and the delimiter row
}

// compareUIDs fails for each UID of the table the code does not accept, and
// for each the code accepts that the table lacks, naming the row.
func compareUIDs(t *testing.T, title string, rows [][]string, code []string) {
	t.Helper()
	inDoc := map[string]bool{}
	for _, r := range rows {
		if len(r) < 2 {
			t.Errorf("%s, table %q: row %q has no UID column%s", statementFile, title, strings.Join(r, " | "), keepDated)
			continue
		}
		uid := strings.Trim(r[1], "` ")
		if inDoc[uid] {
			t.Errorf("%s, table %q: row %s (%s) is listed twice%s", statementFile, title, uid, r[0], keepDated)
		}
		inDoc[uid] = true
		if !slices.Contains(code, uid) {
			t.Errorf("%s, table %q: row %s (%s) is not accepted by a receiver's default set; remove the row%s",
				statementFile, title, uid, r[0], keepDated)
		}
	}
	for _, uid := range code {
		if !inDoc[uid] {
			t.Errorf("%s, table %q: a receiver accepts %s by default, and the table has no row for it; add one%s",
				statementFile, title, uid, keepDated)
			inDoc[uid] = true // once per UID, the code's list may hold it twice
		}
	}
}

// TestConformanceStorageSOPClasses guards the statement's table of Storage
// SOP classes: it holds exactly the classes a receiver with no list of its
// own negotiates (abstractSyntaxes), Verification aside, which the
// statement lists as a service of its own.
func TestConformanceStorageSOPClasses(t *testing.T) {
	var code []string
	for _, c := range abstractSyntaxes(nil) {
		if c != network.VerificationSOPClassUID {
			code = append(code, c)
		}
	}
	compareUIDs(t, "Storage SOP classes", tableUnder(t, readStatement(t), "Storage SOP classes"), code)
}

// TestConformanceTransferSyntaxes guards the statement's table of the
// transfer syntaxes a receiver accepts: exactly those a receiver with no
// list of its own negotiates (transferSyntaxes).
func TestConformanceTransferSyntaxes(t *testing.T) {
	const title = "Transfer syntaxes a receiver accepts"
	compareUIDs(t, title, tableUnder(t, readStatement(t), title), transferSyntaxes(nil))
}

// statusSource is code that chooses the statuses of one service.
type statusSource struct {
	// file is the Go file, from the repository's root.
	file string
	// funcs are the functions, methods and package variables read; the
	// whole file when empty. A name the file no longer declares fails, so a
	// renamed function is not silently left out.
	funcs []string
	// names are the status constants counted; every one when empty, raw
	// status values included. It is set where one function chooses the
	// statuses of two services, as a worklist refusal does for C-FIND and
	// MPPS.
	names []string
}

// statusTable is one table of statuses in the statement and the code that
// answers them.
type statusTable struct {
	// title is the heading the table follows, its section number aside.
	title string
	// sources are read for every status the code chooses.
	sources []statusSource
	// outside are the statuses no source can show, each with who answers
	// it: mostly the go-dicom library, which ends a streamed operation, a
	// cancel and the sub-operations of a retrieve on its own.
	outside map[uint16]string
}

// statusTables lists each table of statuses the statement holds with the
// code that answers it.
var statusTables = []statusTable{
	{
		title: "C-STORE statuses",
		sources: []statusSource{
			{file: "internal/receive/dimse/store.go", funcs: []string{"HandleCStoreStream", "statusOf", "HandleCStore"}},
			{file: "internal/receive/dimse/qr.go", funcs: []string{"storeAllowed"}},
		},
	},
	{
		title: "C-FIND statuses",
		sources: []statusSource{
			{file: "internal/receive/dimse/qr.go", funcs: []string{"request", "StreamCFind", "errStalled"}},
			{file: "internal/qr/find.go"},
			{file: "internal/qr/condition.go"},
			{file: "internal/qr/viewer.go"},
			{file: "internal/qr/service.go"},
			{file: "internal/qr/callers.go", names: []string{"StatusOutOfResources", "StatusUnableToProcess"}},
		},
		outside: map[uint16]string{
			network.StatusSuccess: "the library's final response once the matches end (PS3.4 C.4.1.3)",
			network.StatusCancel:  "the library's final response after a C-CANCEL (PS3.4 C.4.1.2.3)",
		},
	},
	{
		title: "C-MOVE and C-GET statuses",
		sources: []statusSource{
			{file: "internal/receive/dimse/qr.go", funcs: []string{"request", "errStalled"}},
			{file: "internal/qr/retrieve.go"},
			{file: "internal/qr/run.go"},
			{file: "internal/qr/series.go"},
			{file: "internal/qr/condition.go"},
			{file: "internal/qr/service.go"},
			{file: "internal/qr/callers.go"},
		},
		outside: map[uint16]string{
			network.StatusPending:           "the library's response after each sub-operation",
			network.StatusSuccess:           "the library's final response when every sub-operation succeeded",
			network.StatusGetWarningPartial: "the library's final response when some sub-operations failed",
			network.StatusCancel:            "the library's final response after a C-CANCEL",
		},
	},
	{
		title:   "N-ACTION statuses",
		sources: []statusSource{{file: "internal/commitment/service.go", funcs: []string{"DIMSEStatus"}}},
		outside: map[uint16]string{
			network.StatusSuccess: "the library's N-ACTION-RSP to a request the handler kept or answered",
		},
	},
	{
		title: "Failure reasons in the report",
		sources: []statusSource{
			{file: "internal/driver/sqlkit/commitments.go"},
			{file: "internal/commitment/classes.go", funcs: []string{"verifyClasses"}},
		},
	},
	{
		title: "Modality Worklist statuses",
		sources: []statusSource{
			{file: "internal/receive/dimse/worklist.go", funcs: []string{"StreamWorklist"}},
			{file: "internal/worklist/find.go"},
			{file: "internal/worklist/service.go", funcs: []string{"admit"}, names: []string{"statusOutOfResources", "statusUnableToProcess"}},
		},
		outside: map[uint16]string{
			network.StatusSuccess: "the library's final response once the matches end",
			network.StatusCancel:  "the library's final response after a C-CANCEL (PS3.4 K.4.1.3)",
		},
	},
	{
		title: "MPPS statuses",
		sources: []statusSource{
			{file: "internal/worklist/mpps.go"},
			{file: "internal/worklist/service.go", funcs: []string{"admit"}, names: []string{"statusNotAuthorized", "statusResourceLimitation"}},
		},
		outside: map[uint16]string{
			0x0000: "the zero worklist.Answer, which HandleNCreate and HandleNSet send as success",
		},
	},
}

// libraryStatuses are the go-dicom status constants the code may name, by
// name, so a reference to one is read as its value. A name not here fails
// the test rather than being skipped.
var libraryStatuses = map[string]uint16{
	"StatusSuccess":                     network.StatusSuccess,
	"StatusCancel":                      network.StatusCancel,
	"StatusPending":                     network.StatusPending,
	"StatusPendingWarning":              network.StatusPendingWarning,
	"StatusWarning":                     network.StatusWarning,
	"StatusOutOfResources":              network.StatusOutOfResources,
	"StatusOutOfResourcesSubOperations": network.StatusOutOfResourcesSubOperations,
	"StatusUnableToProcess":             network.StatusUnableToProcess,
	"StatusDataSetNotMatch":             network.StatusDataSetNotMatch,
	"StatusMoveDestUnknown":             network.StatusMoveDestUnknown,
	"StatusClassNotSupported":           network.StatusClassNotSupported,
	"StatusDuplicateSOPInstance":        network.StatusDuplicateSOPInstance,
	"StatusGetWarningPartial":           network.StatusGetWarningPartial,
	"StatusNoSuchSOPInstance":           network.StatusNoSuchSOPInstance,
	"StatusRefusedSOPClassNotSupported": network.StatusRefusedSOPClassNotSupported,
	"StatusRefusedNotAuthorized":        network.StatusRefusedNotAuthorized,
	"StatusInvalidArgumentValue":        network.StatusInvalidArgumentValue,
	"StatusInvalidObjectInstance":       network.StatusInvalidObjectInstance,
	"StatusMissingAttribute":            network.StatusMissingAttribute,
	"StatusProcessingFailure":           network.StatusProcessingFailure,
	"StatusResourceLimitation":          network.StatusResourceLimitation,
}

// libraryTypes are names in go-dicom that begin with Status and are not
// statuses.
var libraryTypes = map[string]bool{"StatusDetail": true, "StatusError": true}

// constPackages are the packages whose status constants a source may name
// by selector, by the name it imports them as.
var constPackages = map[string]string{
	"qr":         "internal/qr",
	"worklist":   "internal/worklist",
	"commitment": "internal/commitment",
	"tenant":     "internal/tenant",
}

// statusConstName is the name of a constant that holds a status or a
// Failure Reason, as the packages name them; a tag, an error ID or a
// status a peer sends back is named otherwise.
var statusConstName = regexp.MustCompile(`(?i)status|^Commitment`)

// statusConsts returns the uint16 status constants a package declares, by
// name, read from its source.
func statusConsts(t *testing.T, dir string, cache map[string]map[string]uint16) map[string]uint16 {
	t.Helper()
	if m, ok := cache[dir]; ok {
		return m
	}
	m := map[string]uint16{}
	files, err := filepath.Glob(filepath.Join(repoRoot, dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", f, err)
		}
		for _, d := range parsed.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, s := range g.Specs {
				vs := s.(*ast.ValueSpec)
				if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != "uint16" {
					continue
				}
				for i, n := range vs.Names {
					if i >= len(vs.Values) || !statusConstName.MatchString(n.Name) {
						continue
					}
					if v, ok := literal(vs.Values[i]); ok {
						m[n.Name] = v
					}
				}
			}
		}
	}
	cache[dir] = m
	return m
}

// literal returns the value of an integer literal.
func literal(e ast.Expr) (uint16, bool) {
	b, ok := e.(*ast.BasicLit)
	if !ok || b.Kind != token.INT {
		return 0, false
	}
	v, err := strconv.ParseUint(b.Value, 0, 16)
	return uint16(v), err == nil
}

// scanStatuses returns every status the source chooses, each with where.
func scanStatuses(t *testing.T, src statusSource, cache map[string]map[string]uint16, found map[uint16]string) {
	t.Helper()
	path := filepath.Join(repoRoot, src.file)
	parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parsing %s: %v", src.file, err)
	}
	own := statusConsts(t, filepath.Dir(src.file), cache)
	counted := func(name string) bool { return len(src.names) == 0 || slices.Contains(src.names, name) }
	add := func(v uint16, what string) {
		if _, ok := found[v]; !ok {
			found[v] = src.file + " (" + what + ")"
		}
	}
	var visit func(n ast.Node) bool
	visit = func(n ast.Node) bool {
		switch e := n.(type) {
		case *ast.SelectorExpr:
			// A field or method name is not a constant of the package:
			// only what it is selected from is read further.
			x, ok := e.X.(*ast.Ident)
			if !ok {
				ast.Inspect(e.X, visit)
				return false
			}
			name := e.Sel.Name
			if x.Name == "network" {
				if v, ok := libraryStatuses[name]; ok {
					if counted(name) {
						add(v, "network."+name)
					}
				} else if strings.HasPrefix(name, "Status") && !libraryTypes[name] {
					t.Errorf("%s names network.%s, which this test cannot read; add it to libraryStatuses", src.file, name)
				}
				return false
			}
			if dir, ok := constPackages[x.Name]; ok {
				if v, ok := statusConsts(t, dir, cache)[name]; ok && counted(name) {
					add(v, x.Name+"."+name)
				}
			}
			return false
		case *ast.Ident:
			if v, ok := own[e.Name]; ok && counted(e.Name) {
				add(v, e.Name)
			}
		case *ast.KeyValueExpr:
			// A status written as a number: Status: 0xA900.
			if k, ok := e.Key.(*ast.Ident); ok && k.Name == "Status" && len(src.names) == 0 {
				if v, ok := literal(e.Value); ok {
					add(v, fmt.Sprintf("Status: 0x%04X", v))
				}
			}
		case *ast.CallExpr:
			// network.NewStatusError(0xC000, ...).
			if s, ok := e.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "NewStatusError" && len(e.Args) > 0 && len(src.names) == 0 {
				if v, ok := literal(e.Args[0]); ok {
					add(v, fmt.Sprintf("NewStatusError(0x%04X)", v))
				}
			}
		}
		return true
	}
	declared := map[string]bool{}
	for _, d := range parsed.Decls {
		var names []string
		switch g := d.(type) {
		case *ast.FuncDecl:
			names = []string{g.Name.Name}
		case *ast.GenDecl:
			// Constants are declarations of a status, not answers of one.
			if g.Tok != token.VAR {
				continue
			}
			for _, s := range g.Specs {
				for _, n := range s.(*ast.ValueSpec).Names {
					names = append(names, n.Name)
				}
			}
		}
		read := len(src.funcs) == 0
		for _, n := range names {
			declared[n] = true
			read = read || slices.Contains(src.funcs, n)
		}
		if read {
			ast.Inspect(d, visit)
		}
	}
	for _, f := range src.funcs {
		if !declared[f] {
			t.Errorf("%s no longer declares %s; name in this test the code that answers its statuses now", src.file, f)
		}
	}
}

// statusCode reads the status a row of a status table begins with.
var statusCode = regexp.MustCompile(`^([0-9A-F]{4})\b`)

// TestConformanceStatuses guards each table of DIMSE statuses in the
// statement: every status a row names is one the code that serves the
// service chooses, or one the library answers on its own (statusTables);
// every status that code chooses has a row.
func TestConformanceStatuses(t *testing.T) {
	lines := readStatement(t)
	cache := map[string]map[string]uint16{}
	for _, tab := range statusTables {
		t.Run(tab.title, func(t *testing.T) {
			code := map[uint16]string{}
			for _, src := range tab.sources {
				scanStatuses(t, src, cache, code)
			}
			for v, who := range tab.outside {
				if _, ok := code[v]; !ok {
					code[v] = who
				}
			}
			inDoc := map[uint16]bool{}
			for _, r := range tableUnder(t, lines, tab.title) {
				m := statusCode.FindStringSubmatch(r[0])
				if m == nil {
					t.Errorf("%s, table %q: row %q does not begin with a status in four hex digits%s", statementFile, tab.title, r[0], keepDated)
					continue
				}
				v64, _ := strconv.ParseUint(m[1], 16, 16)
				v := uint16(v64)
				if inDoc[v] {
					t.Errorf("%s, table %q: row %04X is listed twice%s", statementFile, tab.title, v, keepDated)
				}
				inDoc[v] = true
				if _, ok := code[v]; !ok {
					t.Errorf("%s, table %q: row %04X (%s) is a status the code does not answer; remove the row, or name here the code that answers it%s",
						statementFile, tab.title, v, r[0], keepDated)
				}
			}
			for v, who := range code {
				if !inDoc[v] {
					t.Errorf("%s, table %q: the code answers %04X (%s), and the table has no row for it; add one%s",
						statementFile, tab.title, v, who, keepDated)
				}
			}
		})
	}
}
