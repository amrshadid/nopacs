// SPDX-License-Identifier: Apache-2.0

package keyrotate

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/sealedplace"
)

// sealers are every function of the programs that seals with the key of a
// key file, by "directory.function": the place its value is kept, which a
// rotation seals again, or else why a rotation has nothing to do there.
var sealers = map[string]struct {
	kind   master.SealedKind
	reason string
}{
	"internal/registry.findOrWrite":        {kind: master.SealedTenantAddress},
	"internal/backup.register":             {kind: master.SealedTenantAddress},
	"internal/registry.ensureSecret":       {kind: master.SealedTenantSecret},
	"internal/place.sealSecret":            {kind: master.SealedStorageSecret},
	"internal/place.SealBackupSecret":      {kind: master.SealedBackupSecret},
	"internal/place.SealCredential":        {kind: master.SealedSenderCredential},
	"internal/place.SealNodeCredential":    {kind: master.SealedNodeCredential},
	"internal/place.SealRetrieveSelection": {kind: master.SealedRetrieveSelection},
	"internal/place.SealWebhookSecret":     {kind: master.SealedWebhookSecret},
	"internal/place.SealWebhookCredential": {kind: master.SealedWebhookCredential},
	"internal/place.SealCommitmentRequest": {kind: master.SealedCommitmentRequest},
	"internal/place.SealWorklistStep":      {kind: master.SealedWorklistStep},
	"internal/installation.SealKeyCheck":   {reason: "the key check, a setting of the master, which a rotation seals again by itself"},
	"internal/keyrotate.reseal":            {reason: "the rotation"},
	"internal/backup.carry":                {reason: "an export's rows, sealed again between the key file and the transfer key"},
	"internal/api.sealPageToken":           {reason: "a page token, kept nowhere, which names its version"},
	"internal/cli/mcpgate.seal":            {reason: "the assistants' gateway seals with a key file of its own"},
	"internal/cli/mcpgate.loadFamilies":    {reason: "the assistants' gateway seals with a key file of its own"},
	"internal/cli/mcpgate.RotateKeyFile":   {reason: "the assistants' gateway rotates a key file of its own (nopacs mcp rotate-key)"},
}

// TestEveryCallerThatSealsIsCovered guards the list of what a rotation seals
// again against the source itself: every call of Keys.Seal (a method Seal
// with a context and a plaintext) or SealCursor outside the tests is in a
// function listed above. A caller added without a line fails here, before a
// value it seals is missed.
func TestEveryCallerThatSealsIsCovered(t *testing.T) {
	root := filepath.Join("..", "..")
	found := map[string]bool{}
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			rel, err := filepath.Rel(root, filepath.Dir(path))
			if err != nil {
				return err
			}
			dir := filepath.ToSlash(rel)
			if dir == "internal/secret" || strings.HasPrefix(dir, "internal/testkit") {
				return nil // Where Seal is, and what only tests import.
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			for _, decl := range file.Decls {
				name := "a declaration"
				if fn, ok := decl.(*ast.FuncDecl); ok {
					name = fn.Name.Name
				}
				ast.Inspect(decl, func(n ast.Node) bool {
					if call, ok := n.(*ast.CallExpr); ok && seals(call) {
						found[dir+"."+name] = true
					}
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for name := range found {
		if _, ok := sealers[name]; !ok {
			t.Errorf("%s seals with a key file's key and is not listed here: a rotation must seal its value again, or have a reason not to", name)
		}
	}
	covered := map[master.SealedKind]bool{}
	for name, s := range sealers {
		if !found[name] {
			t.Errorf("%s is listed here and seals nothing", name)
		}
		if (s.kind == "") == (s.reason == "") {
			t.Errorf("%s needs a kind or a reason, not both", name)
		}
		if s.kind != "" && !slices.Contains(sealedplace.Kinds(), s.kind) {
			t.Errorf("%s: the kind %s has no context here", name, s.kind)
		}
		covered[s.kind] = true
	}
	for _, kind := range sealedplace.Kinds() {
		if !covered[kind] {
			t.Errorf("the kind %s is sealed by no function listed here", kind)
		}
	}
}

// seals reports whether call is x.Seal(context, plaintext) or
// x.SealCursor(...). The cipher's own Seal (crypto/cipher.AEAD) takes four
// arguments.
func seals(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && (sel.Sel.Name == "Seal" && len(call.Args) == 2 || sel.Sel.Name == "SealCursor")
}
