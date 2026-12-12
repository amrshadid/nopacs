// SPDX-License-Identifier: Apache-2.0

// Package logschema finds every call that writes a line of the server's log,
// with its message, level, package and attribute keys, from the source of the
// tree and its type information.
//
// The server's log is read by programs, so a line's message and keys are a
// contract: a message built from a variable cannot be searched for, and a key
// nobody wrote down has no meaning a reader can look up. The scan is what the
// test of the registry (internal/obs/fields.go) and the generated log page
// (docs/reference/log.md) both stand on. It uses only the standard library:
// `go list -export` for the compiled form of the imports, go/parser and
// go/types for the packages themselves.
//
// It is a test-only package: nothing the server or the command line runs
// imports it.
package logschema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Call is one call that writes a log line.
type Call struct {
	// File is the source file's path from the repository root, with slashes.
	File string
	// Line is the line of the call.
	Line int
	// Package is the package's directory from the repository root.
	Package string
	// Level is DEBUG, INFO, WARN or ERROR; it is "varies" when a call of Log
	// or LogAttrs takes its level from a variable.
	Level string
	// Message is the constant message; empty when it is not a constant.
	Message string
	// With is set for a call of With, which fixes attributes for the lines a
	// logger writes later and writes none itself.
	With bool
	// Keys are the constant attribute keys the call names, in order.
	Keys []string
	// Problems say, in words, what the scan could not hold to the rules: a
	// message that is not a constant, a key that is not a constant string, an
	// odd key and value list, an attribute list the scan cannot read.
	Problems []string
}

// listed is the part of `go list -json` the scan reads.
type listed struct {
	ImportPath string
	Dir        string
	GoFiles    []string
	CgoFiles   []string
	Export     string
	Standard   bool
	ImportMap  map[string]string
	Module     *struct{ Path, Dir string }
}

// Scan type-checks every non-test package under internal/ and cmd/ of the
// module at root, for the platform it runs on, and returns every log call in
// them sorted by file and line.
func Scan(root string) ([]Call, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	// go list names folders by their real path, so the root is given the same.
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return nil, err
	}
	pkgs, err := goList(root)
	if err != nil {
		return nil, err
	}
	exports := map[string]string{}
	for _, p := range pkgs {
		if p.Export != "" {
			exports[p.ImportPath] = p.Export
		}
	}
	fset := token.NewFileSet()
	gc := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		file, ok := exports[path]
		if !ok {
			return nil, fmt.Errorf("no compiled form of %s", path)
		}
		return os.Open(file)
	})
	var calls []Call
	for _, p := range pkgs {
		rel, ok := relDir(root, p)
		if !ok {
			continue
		}
		cs, err := scanPackage(fset, gc, p, root, rel)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.ImportPath, err)
		}
		calls = append(calls, cs...)
	}
	sort.SliceStable(calls, func(i, j int) bool {
		if calls[i].File != calls[j].File {
			return calls[i].File < calls[j].File
		}
		return calls[i].Line < calls[j].Line
	})
	return calls, nil
}

// goList lists the packages under internal/ and cmd/ and everything they
// import, with the compiled form of each.
func goList(root string) ([]listed, error) {
	args := []string{"list", "-export", "-deps", "-json=ImportPath,Dir,GoFiles,CgoFiles,Export,Standard,ImportMap,Module"}
	for _, top := range []string{"internal", "cmd"} {
		if st, err := os.Stat(filepath.Join(root, top)); err == nil && st.IsDir() {
			args = append(args, "./"+top+"/...")
		}
	}
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go list: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	var pkgs []listed
	dec := json.NewDecoder(&out)
	for dec.More() {
		var p listed
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("go list output: %w", err)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

// relDir returns the directory of p from root when p is a package of the
// module under internal/ or cmd/.
func relDir(root string, p listed) (string, bool) {
	if p.Standard || p.Module == nil {
		return "", false
	}
	rel, err := filepath.Rel(root, p.Dir)
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	if !strings.HasPrefix(rel, "internal/") && !strings.HasPrefix(rel, "cmd/") {
		return "", false
	}
	return rel, true
}

// scanPackage type-checks one package from its source and returns its log
// calls.
func scanPackage(fset *token.FileSet, imp types.Importer, p listed, root, rel string) ([]Call, error) {
	var files []*ast.File
	for _, name := range append(append([]string{}, p.GoFiles...), p.CgoFiles...) {
		f, err := parser.ParseFile(fset, filepath.Join(p.Dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	conf := types.Config{Importer: mapped{imp, p.ImportMap}}
	if _, err := conf.Check(p.ImportPath, fset, files, info); err != nil {
		return nil, err
	}
	sc := &scanner{fset: fset, info: info, root: root, rel: rel, decls: map[types.Object]*ast.FuncDecl{}}
	for _, f := range files {
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Body != nil {
				sc.decls[info.Defs[fd.Name]] = fd
			}
		}
	}
	for _, f := range files {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if ce, ok := n.(*ast.CallExpr); ok {
					sc.logCall(ce, fd)
				}
				return true
			})
		}
	}
	return sc.calls, nil
}

// scanner holds one type-checked package while its calls are read.
type scanner struct {
	fset  *token.FileSet
	info  *types.Info
	root  string
	rel   string
	decls map[types.Object]*ast.FuncDecl
	calls []Call
}

// mapped resolves an import path through a package's ImportMap before the
// compiled form is looked up.
type mapped struct {
	types.Importer
	m map[string]string
}

// Import implements types.Importer.
func (m mapped) Import(path string) (*types.Package, error) {
	if to, ok := m.m[path]; ok {
		path = to
	}
	return m.Importer.Import(path)
}

// methods names the log methods of *slog.Logger and the package functions of
// the same names, with where the message sits among the arguments and the
// level the name fixes ("" when the call takes it as an argument).
var methods = map[string]struct {
	msg   int
	level string
	with  bool
}{
	"Debug": {0, "DEBUG", false}, "Info": {0, "INFO", false}, "Warn": {0, "WARN", false}, "Error": {0, "ERROR", false},
	"DebugContext": {1, "DEBUG", false}, "InfoContext": {1, "INFO", false}, "WarnContext": {1, "WARN", false}, "ErrorContext": {1, "ERROR", false},
	"Log": {2, "", false}, "LogAttrs": {2, "", false},
	"With": {0, "", true},
}

// logCall records ce when it writes a log line or sets the attributes of a
// logger, inside the function decl.
func (sc *scanner) logCall(ce *ast.CallExpr, decl *ast.FuncDecl) {
	sel, ok := ce.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	spec, ok := methods[sel.Sel.Name]
	if !ok {
		return
	}
	fn, ok := sc.info.Uses[sel.Sel].(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != "log/slog" {
		return
	}
	if recv := fn.Type().(*types.Signature).Recv(); recv != nil && !isNamed(recv.Type(), "Logger") {
		return
	}
	pos := sc.fset.Position(ce.Pos())
	file, err := filepath.Rel(sc.root, pos.Filename)
	if err != nil {
		file = pos.Filename
	}
	c := Call{File: filepath.ToSlash(file), Line: pos.Line, Package: sc.rel, Level: spec.level, With: spec.with}
	defer func() { sc.calls = append(sc.calls, c) }()
	if len(ce.Args) < spec.msg || (!spec.with && len(ce.Args) == spec.msg) {
		c.Problems = append(c.Problems, "the call has no message")
		return
	}
	if spec.level == "" && !spec.with {
		c.Level = sc.levelOf(ce.Args[1])
	}
	rest := ce.Args
	if !spec.with {
		if tv := sc.info.Types[ce.Args[spec.msg]]; tv.Value != nil && tv.Value.Kind() == constant.String {
			c.Message = constant.StringVal(tv.Value)
		} else {
			c.Problems = append(c.Problems, "the message is not a constant string")
		}
		rest = ce.Args[spec.msg+1:]
	}
	if ce.Ellipsis.IsValid() {
		c.Keys, c.Problems = sc.argKeys(rest[:len(rest)-1], c.Problems)
		more, probs := sc.spread(rest[len(rest)-1], decl, map[types.Object]bool{})
		c.Keys = append(c.Keys, more...)
		c.Problems = append(c.Problems, probs...)
		return
	}
	c.Keys, c.Problems = sc.argKeys(rest, c.Problems)
}

// levelOf names the level a call of Log or LogAttrs is given: a constant of
// log/slog, or "varies".
func (sc *scanner) levelOf(e ast.Expr) string {
	tv := sc.info.Types[e]
	if tv.Value == nil || tv.Value.Kind() != constant.Int {
		return "varies"
	}
	v, ok := constant.Int64Val(tv.Value)
	if !ok {
		return "varies"
	}
	switch {
	case v < 0:
		return "DEBUG"
	case v < 4:
		return "INFO"
	case v < 8:
		return "WARN"
	default:
		return "ERROR"
	}
}

// isNamed reports whether t is, or points to, the named type name of log/slog.
func isNamed(t types.Type, name string) bool {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := t.(*types.Named)
	return ok && n.Obj().Name() == name && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "log/slog"
}

// argKeys reads a list of attributes in either of slog's forms: alternating
// keys and values, or slog.Attr values (the constructors of the slog package
// and slog.Group, whose own list is read the same way). Anything it cannot
// read is a problem.
func (sc *scanner) argKeys(args []ast.Expr, problems []string) ([]string, []string) {
	var keys []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if isNamed(sc.info.Types[a].Type, "Attr") {
			k, p := sc.attrKeys(a)
			keys = append(keys, k...)
			problems = append(problems, p...)
			continue
		}
		tv := sc.info.Types[a]
		if tv.Value == nil || tv.Value.Kind() != constant.String {
			problems = append(problems, fmt.Sprintf("the key %s is not a constant string", exprText(a)))
		} else {
			keys = append(keys, constant.StringVal(tv.Value))
		}
		if i+1 >= len(args) {
			problems = append(problems, fmt.Sprintf("the key %s has no value", exprText(a)))
			break
		}
		i++
	}
	return keys, problems
}

// attrKeys reads the key of one attribute expression.
func (sc *scanner) attrKeys(e ast.Expr) ([]string, []string) {
	unread := []string{fmt.Sprintf("the attribute %s is not a call of the slog package, so its key cannot be read", exprText(e))}
	ce, ok := e.(*ast.CallExpr)
	if !ok {
		return nil, unread
	}
	sel, ok := ce.Fun.(*ast.SelectorExpr)
	if !ok {
		return nil, unread
	}
	fn, ok := sc.info.Uses[sel.Sel].(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != "log/slog" || len(ce.Args) == 0 {
		return nil, unread
	}
	tv := sc.info.Types[ce.Args[0]]
	if tv.Value == nil || tv.Value.Kind() != constant.String {
		return nil, []string{fmt.Sprintf("the key of %s is not a constant string", exprText(e))}
	}
	keys := []string{constant.StringVal(tv.Value)}
	if fn.Name() == "Group" {
		if ce.Ellipsis.IsValid() {
			return keys, []string{fmt.Sprintf("the group %s takes its attributes from a list passed with ...", exprText(e))}
		}
		k, p := sc.argKeys(ce.Args[1:], nil)
		return append(keys, k...), p
	}
	return keys, nil
}

// spread reads the keys of a list of attributes passed with ...: a literal,
// an append, a variable (every value the function gives it) or a function of
// the package that returns one. seen stops a variable that is appended to
// itself from being followed round.
func (sc *scanner) spread(e ast.Expr, decl *ast.FuncDecl, seen map[types.Object]bool) ([]string, []string) {
	var keys, problems []string
	each := func(elems []ast.Expr) {
		k, p := sc.argKeys(elems, nil)
		keys, problems = append(keys, k...), append(problems, p...)
	}
	again := func(x ast.Expr, d *ast.FuncDecl) {
		k, p := sc.spread(x, d, seen)
		keys, problems = append(keys, k...), append(problems, p...)
	}
	switch x := e.(type) {
	case *ast.ParenExpr:
		again(x.X, decl)
	case *ast.CompositeLit:
		each(x.Elts)
	case *ast.CallExpr:
		if id, ok := x.Fun.(*ast.Ident); ok {
			if _, builtin := sc.info.Uses[id].(*types.Builtin); builtin && id.Name == "append" && len(x.Args) > 0 {
				again(x.Args[0], decl)
				if x.Ellipsis.IsValid() {
					again(x.Args[len(x.Args)-1], decl)
					each(x.Args[1 : len(x.Args)-1])
				} else {
					each(x.Args[1:])
				}
				return keys, problems
			}
			if d, ok := sc.decls[sc.info.Uses[id]]; ok {
				ast.Inspect(d.Body, func(n ast.Node) bool {
					if r, ok := n.(*ast.ReturnStmt); ok && len(r.Results) == 1 {
						again(r.Results[0], d)
					}
					return true
				})
				return keys, problems
			}
		}
		problems = append(problems, fmt.Sprintf("the attributes %s cannot be read", exprText(x)))
	case *ast.Ident:
		if x.Name == "nil" {
			return nil, nil
		}
		obj := sc.info.Uses[x]
		if obj == nil || seen[obj] {
			return nil, nil
		}
		seen[obj] = true
		found := false
		ast.Inspect(decl.Body, func(n ast.Node) bool {
			switch s := n.(type) {
			case *ast.AssignStmt:
				for i, l := range s.Lhs {
					if id, ok := l.(*ast.Ident); ok && i < len(s.Rhs) && (sc.info.Defs[id] == obj || sc.info.Uses[id] == obj) {
						found = true
						again(s.Rhs[i], decl)
					}
				}
			case *ast.ValueSpec:
				for i, id := range s.Names {
					if sc.info.Defs[id] == obj && i < len(s.Values) {
						found = true
						again(s.Values[i], decl)
					}
				}
			}
			return true
		})
		if !found {
			problems = append(problems, fmt.Sprintf("the attributes %s are given to the function, so their keys cannot be read", x.Name))
		}
	default:
		problems = append(problems, fmt.Sprintf("the attributes %s cannot be read", exprText(e)))
	}
	return keys, problems
}

// exprText is a short text of an expression for a problem's words.
func exprText(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.BasicLit:
		return x.Value
	case *ast.SelectorExpr:
		return exprText(x.X) + "." + x.Sel.Name
	case *ast.CallExpr:
		return exprText(x.Fun) + "(...)"
	}
	return "(an expression)"
}
