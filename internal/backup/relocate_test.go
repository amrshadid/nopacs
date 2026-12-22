// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// copyTree copies every file under src to dst, as a site copies a storage
// with its own tools.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o700)
		}
		in, err := os.Open(p) // #nosec G122 G304 -- the test's own temporary directory, which nothing else writes while it is copied.
		if err != nil {
			return err
		}
		defer func() { _ = in.Close() }()
		out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600) // #nosec G304 -- the test's own directory.
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			return err
		}
		return out.Close()
	})
	if err != nil {
		t.Fatal(err)
	}
}

// treeDigest returns one SHA-256 over every file's path and bytes under
// root, in order of path: equal digests are equal trees.
func treeDigest(t *testing.T, root string) string {
	t.Helper()
	h := sha256.New()
	var paths []string
	if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			paths = append(paths, p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(paths)
	for _, p := range paths {
		b, err := os.ReadFile(p) // #nosec G304 -- the test's own directory.
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, p)
		sum := sha256.Sum256(b)
		_, _ = io.WriteString(h, rel+"\x00"+hex.EncodeToString(sum[:])+"\n")
	}
	return hex.EncodeToString(h.Sum(nil))
}

// restoreConfig returns the configuration of a restore of the backup at
// path into the data directory named name beside the rig's, emptying the
// rig's Postgres schemas first on Postgres.
func (r *rig) restoreConfig(path, name string) RestoreConfig {
	r.t.Helper()
	target := filepath.Join(filepath.Dir(r.dataDir), name)
	// The rig's clock, which archived every instance, runs ahead of the
	// machine's: on the machine's clock the check's scrub job would be made
	// before the instances were held, and its stream would hold none.
	cfg := RestoreConfig{File: path, Keys: r.keys, KeyFile: r.keyPath, DataDir: target,
		MasterAddress: driver.SQLiteScheme + filepath.Join(target, "master.db"), seams: restoreSeams{checkNow: r.clock.Now}}
	if r.postgres {
		r.emptyPostgres()
		cfg.MasterAddress = r.masterAddr
		cfg.Scratch, _ = testkit.PostgresScratch(r.t)
	}
	return cfg
}

// ownerAt reads the owner record of the tenant's storage under root, and
// whether there is one.
func ownerAt(t *testing.T, root string) (record.Owner, bool) {
	t.Helper()
	f, err := os.Open(filepath.Join(root, "lab", filepath.FromSlash(layout.OwnerKey))) // #nosec G304 -- the test's own directory.
	if errors.Is(err, fs.ErrNotExist) {
		return record.Owner{}, false
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	o, err := record.DecodeOwner(f)
	if err != nil {
		t.Fatal(err)
	}
	return o, true
}

// TestRestoreOntoACopy guards a restore told to read a copy of a directory
// storage (--directory-root), on each database type, on a machine where the
// original storage is still there at the path the backup names: the restore
// reads the copy, takes the copy's owner record at generation 1, and leaves
// the original byte for byte as it was, with no owner record written on it;
// the restored installation keeps the copy's path in
// storage.directory-roots; the report and the restore's audit entry name
// the root and its new path; and the catalog rebuilt from the copy holds
// every patient.
func TestRestoreOntoACopy(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		ctx := r.ctx
		r.archive(studyFiles[:3]...)
		want := r.patients(r.p)
		path, _ := r.backup()
		copyRoot := filepath.Join(filepath.Dir(r.dataDir), "copy")
		copyTree(t, r.root, copyRoot)
		before := treeDigest(t, r.root)
		if _, ok := ownerAt(t, r.root); ok {
			t.Fatal("the original storage holds an owner record before the restore")
		}
		_ = r.st.Close()
		_ = r.m.Close()

		cfg := r.restoreConfig(path, "restored")
		cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: copyRoot}}}
		rep, err := Restore(ctx, cfg)
		if err != nil {
			t.Fatalf("the restore onto the copy failed: %v", err)
		}
		if got := treeDigest(t, r.root); got != before {
			t.Fatal("the restore changed the original storage, which it was told to leave for its copy")
		}
		if o, ok := ownerAt(t, r.root); ok {
			t.Fatalf("the restore wrote an owner record on the original storage: %+v", o)
		}
		if o, ok := ownerAt(t, copyRoot); !ok || o.Installation != r.id || o.Generation != 1 {
			t.Fatalf("the copy's owner record is %+v (%v), want this installation's at generation 1", o, ok)
		}
		if len(rep.Relocated) != 1 || rep.Relocated[0] != (Relocated{What: "root", Name: "archive", From: r.root, To: copyRoot}) {
			t.Fatalf("the report's relocations are %+v", rep.Relocated)
		}
		var out strings.Builder
		if err := rep.Print(&out); err != nil || !strings.Contains(out.String(), "root archive: "+copyRoot+" (was "+r.root+")") {
			t.Fatalf("the report does not name the root read at its copy (%v):\n%s", err, out.String())
		}

		r.dataDir, r.masterAddr = cfg.DataDir, cfg.MasterAddress
		r.openMaster()
		r.openTenant()
		if v, err := r.m.Setting(ctx, settings.StorageDirectoryRoots); err != nil || v != "archive="+copyRoot {
			t.Fatalf("the restored storage.directory-roots is %q (%v), want the copy's path", v, err)
		}
		entries, _, err := r.m.ListAudit(ctx, master.AuditFilter{}, master.Page{Limit: 1000})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range entries {
			if e.Method == restoreMethod && e.Object == r.id && strings.Contains(e.Details["relocated"], "root archive at "+copyRoot) {
				found = true
			}
		}
		if !found {
			t.Fatalf("no restore audit entry names the root read at its copy: %+v", entries)
		}
		if got := r.patients(r.p); !slices.Equal(got, want) {
			t.Fatalf("the catalog rebuilt from the copy holds %v, want %v", got, want)
		}
	})
}

// TestRestoreRefusesAPlaceTheBackupDoesNotHold guards the check of a
// relocation before anything is written: a root, an endpoint or a storage
// the backup's installation does not name, or a root named twice, is
// refused as Invalid naming it, and the data directory is never made.
func TestRestoreRefusesAPlaceTheBackupDoesNotHold(t *testing.T) {
	r := newRig(t, false)
	path, _ := r.backup()
	_ = r.st.Close()
	_ = r.m.Close()
	other := filepath.Join(filepath.Dir(r.dataDir), "elsewhere")
	for _, c := range []struct {
		name string
		mv   Relocation
		want string
	}{
		{"an unknown root", Relocation{Roots: []settings.DirectoryRoot{{Name: "nosuch", Path: other}}}, "the root nosuch, which the backup's installation does not name; its roots are: archive"},
		{"a root twice", Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: other}, {Name: "archive", Path: other + "2"}}}, "names the root archive twice"},
		{"a relative path", Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: "copy"}}}, "is not absolute"},
		{"an unknown endpoint", Relocation{Endpoints: []EndpointMove{{From: "https://s3.example.org", To: "https://copy.example.org"}}}, "does not list in storage.s3-endpoints"},
		{"an unknown tenant", Relocation{Buckets: []BucketMove{{Tenant: "nosuch", Storage: "main", Bucket: "copy"}}}, "the tenant nosuch, which the backup does not hold"},
		{"a directory storage", Relocation{Buckets: []BucketMove{{Tenant: "lab", Storage: "main", Bucket: "copy"}}}, "lab/main, which is not an S3 storage"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := r.restoreConfig(path, "never")
			cfg.Relocation = c.mv
			_, err := Restore(r.ctx, cfg)
			if fault.KindOf(err) != fault.Invalid || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "nothing was written") {
				t.Fatalf("the restore answered %v, want Invalid naming %q", err, c.want)
			}
			if _, err := os.Stat(cfg.DataDir); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("a refused relocation left the data directory (%v)", err)
			}
		})
	}
	if _, err := installation.ReadInstallationID(filepath.Join(filepath.Dir(r.dataDir), "never")); err == nil {
		t.Fatal("a refused restore wrote an installation id")
	}
}
