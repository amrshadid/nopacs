// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/manifest"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenantkey"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestThePassesKeepTheManifestSealed guards a series' manifest across the
// passes that rewrite its metadata file alone: the manifest is sealed with
// the metadata file's digest, so each rewrite seals it again beside the new
// file, and the catalog takes the new manifest's digest, so a rebuild still
// takes the series and a read still checks the manifest. A series whose
// metadata file was changed on the storage without its manifest is left as
// it is: the pass never seals a file it did not find sealed.
func TestThePassesKeepTheManifestSealed(t *testing.T) {
	keys := testkit.InstallationKeys(t)
	e := newEnv(t, envOptions{keys: keys})
	key, err := tenantkey.Manifest(e.ctx, e.store, keys, sealTenant)
	if err != nil {
		t.Fatal(err)
	}
	e.send(framedFiles...)
	rs := e.settle(3)
	paths := seriesPaths(t, e, rs)
	if len(paths) < 2 {
		t.Fatalf("%d series archived, want at least two", len(paths))
	}
	if err := e.p.Stop(e.ctx); err != nil {
		t.Fatal(err)
	}
	// Every series' metadata file is put back in the form before frame
	// tables, as an older archive wrote it; each but the last has its
	// manifest sealed beside it, as that archive sealed it.
	tampered := paths[len(paths)-1]
	file, err := (driver.SQLiteTenants{DataDir: e.dataDir}).Path("lab")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", file+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, path := range paths {
		_, ins := sidecarLines(t, e, path)
		texts := make([]string, len(ins))
		for i, in := range ins {
			in.Frames, in.FrameSHA256 = nil, nil
			b, err := json.Marshal(withoutV3(in))
			if err != nil {
				t.Fatal(err)
			}
			texts[i] = string(b)
		}
		sk, _ := layout.MetadataKey(path)
		old := `{"version":1,"instances":[` + "\n" + strings.Join(texts, ",\n") + "\n]}\n"
		if _, err := e.storage.Put(e.ctx, sk, strings.NewReader(old)); err != nil {
			t.Fatal(err)
		}
		if path == tampered {
			continue
		}
		mk, _ := layout.ManifestKey(path)
		m, err := manifest.Decode(bytes.NewReader(readObject(t, e.storage, mk)))
		if err != nil {
			t.Fatal(err)
		}
		b, err := record.SealManifest(m, sealTenant, key, sha256.Sum256([]byte(old)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.storage.Put(e.ctx, mk, bytes.NewReader(b)); err != nil {
			t.Fatal(err)
		}
		// The older archive's catalog named that manifest.
		sum := sha256.Sum256(b)
		if _, err := db.ExecContext(e.ctx, `UPDATE series SET manifest_sha256 = ? WHERE patient_label = ? AND study_label = ? AND label = ?`,
			sum[:], path.Patient, path.Study, path.Series); err != nil {
			t.Fatal(err)
		}
	}
	unmarked := &unmarkedPasses{}
	e.dbWrap = func(s tenant.Pipeline) tenant.Pipeline {
		unmarked.Pipeline, unmarked.Events = s, s.(tenant.Events)
		return unmarked
	}
	e.start()
	sealed := func(path label.Path) bool {
		mk, _ := layout.ManifestKey(path)
		sk, _ := layout.MetadataKey(path)
		m, err := manifest.Decode(bytes.NewReader(readObject(t, e.storage, mk)))
		return err == nil && record.VerifyManifest(m, sealTenant, key, sha256.Sum256(readObject(t, e.storage, sk))) == nil
	}
	e.waitFor("every sealed series rewritten to the current version, its manifest sealed beside it", 10*time.Millisecond, func() bool {
		for _, path := range paths {
			if v, _ := sidecarLines(t, e, path); path != tampered && (v != sidecar.Version || !sealed(path)) {
				return false
			}
		}
		return true
	})
	if err := e.p.Stop(e.ctx); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		mk, _ := layout.ManifestKey(path)
		sk, _ := layout.MetadataKey(path)
		raw := readObject(t, e.storage, mk)
		m, err := manifest.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		err = record.VerifyManifest(m, sealTenant, key, sha256.Sum256(readObject(t, e.storage, sk)))
		if path == tampered {
			if v, _ := sidecarLines(t, e, path); v != 1 {
				t.Errorf("series %s: a metadata file its manifest was not sealed beside was rewritten to version %d", path.Series, v)
			}
			if err == nil {
				t.Errorf("series %s: the manifest was sealed beside a metadata file changed on the storage", path.Series)
			}
			continue
		}
		if err != nil {
			t.Errorf("series %s: after the passes the manifest is not sealed beside its metadata file: %v", path.Series, err)
		}
		cs, err := e.store.CatalogSeries(e.ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		if cs.ManifestSHA256 != sha256.Sum256(raw) {
			t.Errorf("series %s: the catalog's manifest digest is not that of the manifest the passes wrote", path.Series)
		}
		if cs.SidecarSHA256 != sha256.Sum256(readObject(t, e.storage, sk)) {
			t.Errorf("series %s: the catalog's metadata digest is not that of the file the passes wrote", path.Series)
		}
	}
}

// swapOneRead is a storage that answers forged bytes for one whole read of
// key, the n-th (counted from one), and the object as it is for every
// other: a writer that puts a forged file on the storage and the genuine
// one back between two reads of a pass.
type swapOneRead struct {
	blob.Store
	key    string
	n      int64
	forged []byte
	reads  *atomic.Int64
}

// Read implements blob.Store.
func (s swapOneRead) Read(ctx context.Context, key string, off, n int64) (io.ReadCloser, error) {
	if key == s.key && off == 0 && n < 0 && s.reads.Add(1) == s.n {
		return io.NopCloser(bytes.NewReader(s.forged)), nil
	}
	return s.Store.Read(ctx, key, off, n)
}

// TestThePassRefusesAFileSwappedBetweenItsReads guards the pass that gives
// an older metadata file its frame tables against a file changed between
// its reads: the second whole read of the file, the one the rewrite merges,
// gives a forged value while every other read gives the file as the
// archive sealed it. The pass checks the digest of exactly the bytes it
// merges, so it puts nothing: the file, the manifest and the catalog's
// digest stay as they were, and the forged value is nowhere.
func TestThePassRefusesAFileSwappedBetweenItsReads(t *testing.T) {
	keys := testkit.InstallationKeys(t)
	e := newEnv(t, envOptions{keys: keys})
	key, err := tenantkey.Manifest(e.ctx, e.store, keys, sealTenant)
	if err != nil {
		t.Fatal(err)
	}
	e.send(framedFiles...)
	rs := e.settle(3)
	path := seriesPaths(t, e, rs)[0]
	if err := e.p.Stop(e.ctx); err != nil {
		t.Fatal(err)
	}
	file, err := (driver.SQLiteTenants{DataDir: e.dataDir}).Path("lab")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", file+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	// The series' metadata file is put back in the form before frame
	// tables, with its manifest sealed beside it and named by the catalog,
	// as an older archive left it.
	_, ins := sidecarLines(t, e, path)
	texts := make([]string, len(ins))
	for i, in := range ins {
		in.Frames, in.FrameSHA256 = nil, nil
		b, err := json.Marshal(withoutV3(in))
		if err != nil {
			t.Fatal(err)
		}
		texts[i] = string(b)
	}
	sk, _ := layout.MetadataKey(path)
	mk, _ := layout.ManifestKey(path)
	old := `{"version":1,"instances":[` + "\n" + strings.Join(texts, ",\n") + "\n]}\n"
	if _, err := e.storage.Put(e.ctx, sk, strings.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Decode(bytes.NewReader(readObject(t, e.storage, mk)))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := record.SealManifest(m, sealTenant, key, sha256.Sum256([]byte(old)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.storage.Put(e.ctx, mk, bytes.NewReader(sealed)); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(sealed)
	if _, err := db.ExecContext(e.ctx, `UPDATE series SET manifest_sha256 = ? WHERE patient_label = ? AND study_label = ? AND label = ?`,
		sum[:], path.Patient, path.Study, path.Series); err != nil {
		t.Fatal(err)
	}
	const forgedSyntax = "1.2.3.4.5.6.7.8.9"
	forged := strings.Replace(old, `"transfer_syntax":"`+ins[0].TransferSyntax+`"`, `"transfer_syntax":"`+forgedSyntax+`"`, 1)
	if forged == old {
		t.Fatalf("no line names the transfer syntax %q", ins[0].TransferSyntax)
	}
	var reads atomic.Int64
	e.wrap = func(s blob.Store) blob.Store {
		return swapOneRead{Store: s, key: sk, n: 2, forged: []byte(forged), reads: &reads}
	}
	unmarked := &unmarkedPasses{}
	e.dbWrap = func(s tenant.Pipeline) tenant.Pipeline {
		unmarked.Pipeline, unmarked.Events = s, s.(tenant.Events)
		return unmarked
	}
	e.start()
	e.waitFor("the pass to read the file for its rewrite", 10*time.Millisecond, func() bool { return reads.Load() >= 3 })
	if err := e.p.Stop(e.ctx); err != nil {
		t.Fatal(err)
	}
	side := readObject(t, e.storage, sk)
	if bytes.Contains(side, []byte(forgedSyntax)) {
		t.Fatal("the pass put the value of a file swapped between its reads")
	}
	if string(side) != old {
		t.Errorf("the pass rewrote a file it read two ways:\n%s", side)
	}
	if got := readObject(t, e.storage, mk); !bytes.Equal(got, sealed) {
		t.Error("the pass sealed the manifest again beside a file it read two ways")
	}
	cs, err := e.store.CatalogSeries(e.ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if cs.ManifestSHA256 != sum {
		t.Error("the catalog's manifest digest moved though nothing was written")
	}
}
