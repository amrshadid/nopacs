// SPDX-License-Identifier: Apache-2.0

package access_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestOwnerCredentialIsTheKeysAsItIsNow guards the credential of a request
// that presents a token the server itself found: it is the key's, with the
// key's grant as it stands at this request (a reader here), and it is
// refused, with an entry that says why, once the key is revoked, has
// expired, lost its grant or never existed, and it never prints the key.
func TestOwnerCredentialIsTheKeysAsItIsNow(t *testing.T) {
	e := newEnv(t)
	k := e.key(t0.Add(time.Hour), on(master.TenantScope(e.lab.ID), master.RoleReader))
	need := access.OnTenant("lab", master.RoleReader)
	d, err := e.access.Check(e.ctx, access.ForKey(k.id), need, facts("GET /owner"))
	if err != nil {
		t.Fatalf("the owner's check: %v", err)
	}
	if d.Principal().KeyID() != k.id {
		t.Errorf("the request is of key %q, want %q", d.Principal().KeyID(), k.id)
	}
	if s := access.ForKey(k.id).String(); strings.Contains(s, k.id) || !strings.Contains(s, "owner") {
		t.Errorf("an owner credential prints %q", s)
	}
	if access.ForKey(k.id).KeyShaped() {
		t.Error("an owner credential is key-shaped, so a blocked address could use it")
	}
	if _, err := e.access.Check(e.ctx, access.ForKey(k.id), access.OnTenant("lab", master.RoleOperator), facts("GET /owner")); fault.KindOf(err) != fault.Denied {
		t.Errorf("a role the key does not hold: %v", err)
	}
	if _, err := e.access.Check(e.ctx, access.ForKey("nosuchkey00"), need, facts("GET /owner")); fault.KindOf(err) != fault.Unauthenticated {
		t.Errorf("a key that does not exist: %v", err)
	}
	if _, err := e.access.UnsetGrant(e.ctx, e.admin("UnsetGrant"), k.id, access.TenantNamed("lab")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.access.Check(e.ctx, access.ForKey(k.id), need, facts("GET /owner")); fault.KindOf(err) != fault.Denied {
		t.Errorf("after the grant is removed: %v", err)
	}
	k2 := e.key(t0.Add(time.Hour), on(master.TenantScope(e.lab.ID), master.RoleReader))
	if _, err := e.access.RevokeKey(e.ctx, e.admin("RevokeKey"), k2.id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.access.Check(e.ctx, access.ForKey(k2.id), need, facts("GET /owner")); fault.KindOf(err) != fault.Unauthenticated {
		t.Errorf("a revoked key: %v", err)
	}
	k3 := e.key(t0.Add(time.Hour), on(master.TenantScope(e.lab.ID), master.RoleReader))
	e.clock.Set(t0.Add(2 * time.Hour))
	if _, err := e.access.Check(e.ctx, access.ForKey(k3.id), need, facts("GET /owner")); fault.KindOf(err) != fault.Unauthenticated {
		t.Errorf("a key that expired: %v", err)
	}
}

// TestForKeyOnlyFromTheServersHandlers guards the one credential that names
// a key without its secret: no Go file of the repository but the server's
// package, and the one handler of a download package's link in internal/api,
// calls access.ForKey, tests excepted. A package that needs it is reviewed
// as a change to how a request becomes a key's.
func TestForKeyOnlyFromTheServersHandlers(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	files := 0
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || d.Name() == "bin" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasPrefix(rel, "internal/server/") ||
			rel == "internal/api/download_link.go" || rel == "internal/api/study_link.go" || strings.HasPrefix(rel, "internal/access/") {
			return nil
		}
		files++
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && (sel.Sel.Name == "ForKey" || sel.Sel.Name == "ForStudyLink") {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == "access" {
					t.Errorf("%s calls access.%s; only internal/server and the links' handlers may", rel, sel.Sel.Name)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 20 {
		t.Fatalf("only %d Go files walked: the walk did not see the repository", files)
	}
}
