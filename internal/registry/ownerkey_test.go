// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// layoutPath and recordPath are the import paths of the packages that name
// the owner record's key: the key itself, and the record whose Key method
// returns it.
const (
	layoutPath = "github.com/amrshadid/nopacs/internal/core/layout"
	recordPath = "github.com/amrshadid/nopacs/internal/core/record"
)

// ownerKeyUsers are the files of the binaries allowed to name the owner
// record's key: where it is defined, the record's own type, the one place
// that reads it and writes it held to the version read (ReadOwner,
// WriteOwnerIf), and the scrub's walk, which only skips it.
var ownerKeyUsers = []string{
	"internal/core/layout/layout.go",
	"internal/core/record/owner.go",
	"internal/registry/ownership.go",
	"internal/scrub/walk.go",
}

// TestOwnerKeyIsWrittenOnlyHeldToItsVersion guards the owner record's
// compare-and-swap against code added later: a plain Put to the owner key
// is not held to the version read, so two installations could both make
// it. No file of the binaries outside ownerKeyUsers names the key in any
// of the ways Go allows without the type checker: layout.OwnerKey, the
// package imported under another name or into the file's own scope (where
// OwnerKey would stand bare), or the key spelled as a string; so every
// write of the record goes through WriteOwnerIf. The calls of
// record.Owner's Key method, found with the type checker, are guarded by
// TestOwnerKeyMethodIsCalledOnlyByItsUsers.
func TestOwnerKeyIsWrittenOnlyHeldToItsVersion(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testkit" || d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if slices.Contains(ownerKeyUsers, rel) {
				return nil
			}
			if names, err := namesOwnerKey(path); err != nil {
				return err
			} else if names {
				found = append(found, rel)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(found) > 0 {
		t.Fatalf("these files name the owner record's key; write it only through WriteOwnerIf: %v", found)
	}
}

// namesOwnerKey reports whether the Go file at path names the owner
// record's key: as layout.OwnerKey, through an import of layout under
// another name or with a dot (the key then reachable as x.OwnerKey or bare
// OwnerKey), or as a string literal holding ".owner.json".
func namesOwnerKey(path string) (bool, error) {
	src, err := os.ReadFile(path) // #nosec G304 -- a file of this repository's tree.
	if err != nil {
		return false, err
	}
	f, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
	if err != nil {
		return false, err
	}
	for _, im := range f.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); p == layoutPath && im.Name != nil && im.Name.Name != "layout" && im.Name.Name != "_" {
			return true, nil
		}
	}
	names := false
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			if id, ok := x.X.(*ast.Ident); ok && id.Name == "layout" && x.Sel.Name == "OwnerKey" {
				names = true
			}
		case *ast.BasicLit:
			if x.Kind == token.STRING && strings.Contains(x.Value, ".owner.json") {
				names = true
			}
		}
		return !names
	})
	return names, nil
}

// ownerMethodUsers are the files of the binaries allowed to call
// record.Owner's Key method, which returns the owner record's key: the
// record's own package and the one place that writes it held to its
// version.
var ownerMethodUsers = []string{
	"internal/core/record/owner.go",
	"internal/registry/ownership.go",
}

// TestOwnerKeyMethodIsCalledOnlyByItsUsers guards the owner record's key
// against the one way of naming it the syntax alone cannot see:
// record.Owner's Key method, called on a value of any spelling, or taken
// as a method value or expression. Every package of the binaries that
// imports the record's package is type-checked against the compiled
// export data of its imports (go list -export), and a use of that method
// outside ownerMethodUsers is reported. It runs the go command, so -short
// skips it.
func TestOwnerKeyMethodIsCalledOnlyByItsUsers(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks the binaries' packages with the go command")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	pkgs, err := goList(root, "./internal/...", "./cmd/...")
	if err != nil {
		t.Fatal(err)
	}
	var check []string
	for _, p := range pkgs {
		if slices.Contains(p.Imports, recordPath) && !strings.Contains(p.ImportPath, "/testkit") {
			check = append(check, p.ImportPath)
		}
	}
	if len(check) == 0 {
		t.Fatal("no package of the binaries imports the owner record's package; the guard checks nothing")
	}
	deps, err := goList(root, append([]string{"-export", "-deps"}, check...)...)
	if err != nil {
		t.Fatal(err)
	}
	exports := map[string]string{}
	byPath := map[string]listed{}
	for _, p := range deps {
		exports[p.ImportPath], byPath[p.ImportPath] = p.Export, p
	}
	fset := token.NewFileSet()
	imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		if exports[path] == "" {
			return nil, errors.New("no export data for " + path)
		}
		return os.Open(exports[path]) // #nosec G304 -- a file the go command named.
	})
	var found []string
	for _, path := range check {
		p := byPath[path]
		var files []*ast.File
		for _, name := range p.GoFiles {
			f, err := parser.ParseFile(fset, filepath.Join(p.Dir, name), nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, f)
		}
		info := &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}}
		if _, err := (&types.Config{Importer: imp}).Check(path, fset, files, info); err != nil {
			t.Fatalf("type-checking %s: %v", path, err)
		}
		for sel, s := range info.Selections {
			fn, ok := s.Obj().(*types.Func)
			if !ok || fn.Name() != "Key" || fn.Pkg() == nil || fn.Pkg().Path() != recordPath {
				continue
			}
			recv := fn.Signature().Recv()
			if named, ok := types.Unalias(recv.Type()).(*types.Named); !ok || named.Obj().Name() != "Owner" {
				continue
			}
			rel, err := filepath.Rel(root, fset.Position(sel.Pos()).Filename)
			if err != nil {
				t.Fatal(err)
			}
			if rel = filepath.ToSlash(rel); !slices.Contains(ownerMethodUsers, rel) {
				found = append(found, rel+":"+strconv.Itoa(fset.Position(sel.Pos()).Line))
			}
		}
	}
	if len(found) > 0 {
		slices.Sort(found)
		t.Fatalf("these places take the owner record's key from record.Owner.Key; write it only through WriteOwnerIf: %v", found)
	}
}

// listed is what go list says of one package.
type listed struct {
	ImportPath, Dir, Export string
	GoFiles, Imports        []string
}

// goList runs go list -json with args in dir and returns its packages.
func goList(dir string, args ...string) ([]listed, error) {
	cmd := exec.Command("go", append([]string{"list", "-json=ImportPath,Dir,Export,GoFiles,Imports"}, args...)...) // #nosec G204 -- fixed arguments of this test.
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New("go list: " + err.Error() + ": " + stderr.String())
	}
	var pkgs []listed
	for dec := json.NewDecoder(bytes.NewReader(out)); dec.More(); {
		var p listed
		if err := dec.Decode(&p); err != nil {
			return nil, err
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}
