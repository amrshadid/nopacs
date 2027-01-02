// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenantkey"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// workCorpus holds the public test files the background work's tests
// archive (pydicom's test files, copied unchanged).
const workCorpus = "../receive/testdata"

// quickClock runs twenty times faster than the machine's, so a receiver's
// quiet period passes at once.
type quickClock struct{ start time.Time }

// Now answers the clock's time.
func (c quickClock) Now() time.Time { return c.start.Add(time.Since(c.start) * 20) }

// After answers a channel after d of the clock's time.
func (c quickClock) After(d time.Duration) <-chan time.Time { return time.After(d / 20) }

// stillClock stands still but for what a test moves it on, so what a pipeline
// does by the time that passed does not depend on how fast the machine is.
type stillClock struct {
	start time.Time
	by    atomic.Int64
}

// Now answers the clock's time.
func (c *stillClock) Now() time.Time { return c.start.Add(time.Duration(c.by.Load())) }

// After answers a channel after a twentieth of d of the machine's time: what
// waits looks again, and finds it due once the clock was moved.
func (c *stillClock) After(d time.Duration) <-chan time.Time { return time.After(d / 20) }

// skip moves the clock on by d.
func (c *stillClock) skip(d time.Duration) { c.by.Add(int64(d)) }

// workRig is one tenant "lab" on SQLite with the directory storages "main"
// (a primary, under <root>/lab/main) and "copy" (its replica, under
// <root>/lab/copy), a DIMSE receiver into main, and the server's background
// work for it as serve builds it, over the real storage port.
type workRig struct {
	t    *testing.T
	ctx  context.Context
	root string
	data string
	keys *secret.Keys
	db   tenantDB
	w    *tenantWork
	seq  atomic.Int64
	// requests, when not nil, counts what the pipeline asks of its storages.
	requests *testkit.StorageRequests
	// lease, when not zero, is the lease of the pipeline's work in place of
	// the short one a crash test waits out.
	lease time.Duration
	// clock, when not nil, is the pipeline's in place of a quickClock.
	clock receive.Clock
}

// newWorkRig makes the rig; its work is stopped at the test's end.
func newWorkRig(t *testing.T) *workRig {
	base := t.TempDir()
	// Registered before the rig's own stops and closes, so it runs after
	// them (cleanups run last first) and before the directory's removal.
	t.Cleanup(func() { releaseFiles(t, filepath.Join(base, "data", "tenants")) })
	return newWorkRigIn(t, base, true)
}

// releaseFiles removes dir, the tenant's database files, once the rig has
// closed them. On Windows an open file cannot be removed, and the removal
// of a test's directory tries for two seconds only: this one tries for half
// a minute, and a file still held after that is a handle the rig left
// open, every goroutine's stack then saying which.
func releaseFiles(t *testing.T, dir string) {
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := os.RemoveAll(dir)
		if err == nil {
			return
		}
		if runtime.GOOS != "windows" || time.Now().After(deadline) {
			buf := make([]byte, 4<<20)
			t.Errorf("the tenant's database files are still held: %v\nthe goroutines:\n%s", err, buf[:runtime.Stack(buf, true)])
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// newWorkRigIn makes the rig in the directory base. With fresh it creates
// the tenant's rows and the installation key file; without it it opens what
// a process before it made there (a crash test's child, or the parent
// reopening after the child stopped), changing none of it.
func newWorkRigIn(t *testing.T, base string, fresh bool) *workRig {
	t.Helper()
	return newWorkRigOn(t, base, fresh, driver.SQLiteTenants{DataDir: filepath.Join(base, "data")}, "")
}

// tenantOpener opens a tenant's database at an address: one of the two
// drivers (driver.SQLiteTenants, driver.PostgresTenants).
type tenantOpener interface {
	Open(ctx context.Context, id, name, address string) (tenant.Store, error)
}

// newWorkRigOn is newWorkRigIn with the tenant's database opened by tenants
// at address.
func newWorkRigOn(t *testing.T, base string, fresh bool, tenants tenantOpener, address string) *workRig {
	t.Helper()
	keyDir := filepath.Join(base, "keys")
	for _, d := range []string{keyDir, filepath.Join(base, "data")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	root, err := filepath.EvalSymlinks(filepath.Join(base, "root"))
	if err != nil {
		if err := os.MkdirAll(filepath.Join(base, "root"), 0o700); err != nil {
			t.Fatal(err)
		}
		if root, err = filepath.EvalSymlinks(filepath.Join(base, "root")); err != nil {
			t.Fatal(err)
		}
	}
	r := &workRig{t: t, ctx: context.Background(), root: root, data: filepath.Join(base, "data"), keys: testkit.InstallationKeysAt(t, keyDir, fresh)}
	for _, p := range []string{"main", "copy"} {
		if err := os.MkdirAll(filepath.Join(root, "lab", p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	st, err := tenants.Open(r.ctx, workTenantID, "lab", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Logf("closing the tenant's database: %v", err)
		}
	})
	if err := st.Migrate(r.ctx); err != nil {
		t.Fatal(err)
	}
	if r.db, err = dbOf(st); err != nil {
		t.Fatal(err)
	}
	if fresh {
		r.seedTenant()
	} else {
		r.seq.Store(1 << 20) // Audit ids the first process's rig never made.
	}
	key, err := r.keys.Derive(secret.ConfirmToken)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	if testing.Verbose() {
		log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.w = &tenantWork{d: Deps{Keys: r.keys, Master: oneTenant{}, Log: log}, values: settingvalue.Reader{Master: testkit.Installation{}},
		opener:       place.Opener{Values: roots{{Name: "fast", Path: root}}, Keys: r.keys, Cleanups: &place.Cleanups{}},
		installation: randid.ID(), confirmKey: key, owners: &ownerLocks{}, owner: workerName("test.host", 1), log: log, interval: time.Hour,
		// A failed copy on a loaded machine is tried again within a second,
		// not after the server's thirty.
		replicaIdle: 100 * time.Millisecond, replicaRetryMin: time.Second,
		now: time.Now, switchers: map[string]*tenantSwitcher{}, sets: map[string]*tenantSet{}, ctx: ctx, cancel: cancel}
	t.Cleanup(func() {
		sctx, scancel := context.WithTimeout(context.Background(), time.Minute)
		defer scancel()
		if err := r.w.Stop(sctx); err != nil {
			t.Logf("stopping the tenant's work: %v", err)
		}
	})
	return r
}

// workTenantID is the id of the rig's tenant.
const workTenantID = "T0000000000001"

// seedTenant writes the rows of the rig's tenant: its UID key, sealed
// under the installation's key as the server's opening of a tenant keeps
// it (so its manifests are sealed and a rebuild verifies them), the
// storages main and copy (its replica) and the DIMSE receiver into main.
func (r *workRig) seedTenant() {
	t := r.t
	at := time.Now().Add(-time.Hour)
	sealed, err := r.keys.Seal(tenantkey.SecretContext(workTenantID, tenant.SecretUID), bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.KeepTenantSecret(r.ctx, tenant.SecretUID, sealed, at); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"main", "copy"} {
		if _, err := r.db.CreateStorage(r.ctx, tenant.Storage{Name: name, Type: tenant.StorageDirectory, Tier: tenant.TierOnline,
			Directory: tenant.DirectoryStorage{Root: "fast", Path: name}}, at, r.audit(), nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, _, err := r.db.AttachReplica(r.ctx, "copy", "main", at, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	// On the quick clock these are 1 s and 3 minutes: a loaded runner once
	// took past the 250 ms and 3 s of a 5 s quiet period and a minute's
	// open time between the files of one study, which then became two
	// receptions, and a test waiting for one never saw it.
	if _, err := r.db.CreateReceiver(r.ctx, tenant.Receiver{Name: "dimse", Type: tenant.ReceiverDIMSE, Enabled: true, Storage: "main",
		QuietPeriod: 20 * time.Second, MaxOpenTime: time.Hour, MaxFileBytes: 1 << 30,
		DIMSE: tenant.DIMSEReceiver{Port: 11112, AETitle: "ARCHIVE", AnyCaller: true}}, at, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
}

// audit returns a new audit entry for a change the test makes.
func (r *workRig) audit() master.AuditEntry {
	return master.AuditEntry{ID: fmt.Sprintf("a%08d", r.seq.Add(1)), Time: time.Now(), KeyID: "K1234567890a",
		RemoteAddress: "192.0.2.10:50000", Method: "Test", TenantName: "lab", Outcome: master.OutcomeDone, RequestID: "r1"}
}

// start starts the tenant's background work as the server's reading of the
// tenants does.
func (r *workRig) start() {
	r.t.Helper()
	if err := r.w.startSet(r.ctx, "lab", r.db, r.w.epochOf("lab")); err != nil {
		r.t.Fatal(err)
	}
}

// pipeline starts the real reception pipeline over the rig as serve wires
// it: what it is given of the tenant's background work is serve's
// (receptionWrites), its storages are opened by the rows as they stand. It
// is stopped at the test's end.
func (r *workRig) pipeline() *receive.Pipeline {
	r.t.Helper()
	pause, committed, err := r.w.receptionWrites(r.ctx, "lab", r.db, func(string) {})
	if err != nil {
		r.t.Fatal(err)
	}
	hasher, err := naming.NewHasher(bytes.Repeat([]byte{9}, naming.MinKeyLength))
	if err != nil {
		r.t.Fatal(err)
	}
	storages := newTenantStorages(r.w.opener, oneTenant{}, "lab", r.db)
	open := storages.Open
	if r.requests != nil {
		open = func(ctx context.Context, name string) (blob.Store, error) {
			st, err := storages.Open(ctx, name)
			if err != nil {
				return nil, err
			}
			return testkit.CountingStore{Store: st, Requests: r.requests}, nil
		}
	}
	lease := 30 * time.Second
	if r.lease != 0 {
		lease = r.lease
	}
	var clock receive.Clock = quickClock{start: time.Now()}
	if r.clock != nil {
		clock = r.clock
	}
	p, err := receive.New(receive.Config{Tenant: "lab", Store: r.db, Hasher: hasher, Clock: clock,
		OpenStorage: open, IncomingRoot: filepath.Join(r.data, "incoming"), Workers: 2, Lease: lease,
		PollInterval: time.Second, BatchInterval: time.Second, RetryInterval: 5 * time.Second,
		Pause: pause, Wake: committed, TenantID: workTenantID, Keys: r.keys})
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := p.Start(r.ctx); err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() {
		_ = p.Stop(context.Background())
		_ = storages.Close()
	})
	return p
}

// accept hands the corpus files named to a running pipeline.
func (r *workRig) accept(p *receive.Pipeline, names ...string) {
	r.t.Helper()
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(workCorpus, n)) // #nosec G304 -- a test's own file names.
		if err != nil {
			r.t.Fatal(err)
		}
		out := p.Accept(r.ctx, receive.Arrival{Receiver: "dimse", Body: bytes.NewReader(b),
			Caller: tenant.Caller{CallingAETitle: "SCANNER", Address: "192.0.2.7:40000"}})
		if out.Status != receive.Received {
			r.t.Fatalf("%s: outcome %v (%s)", n, out.Status, out.Reason)
		}
	}
}

// waitFor polls cond until it holds, failing the test with what it waited
// for after d, or after minWait when d is shorter: the bound only decides
// how long a test that is failing takes to say so, and a loaded runner
// once took past a minute to archive two receptions.
func (r *workRig) waitFor(what string, d time.Duration, cond func() bool) {
	r.t.Helper()
	deadline := time.Now().Add(max(d, minWait))
	for !cond() {
		if time.Now().After(deadline) {
			r.t.Fatalf("timed out waiting for %s; the receptions: %s", what, r.receptions())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// minWait is the least a workRig waits for what it waits for: a ceiling on a
// hang, which a reception beside other packages' tests on a small machine
// has passed at three minutes.
const minWait = 10 * time.Minute

// receptions describes each reception of the rig's tenant, so a wait that
// times out says whether a study was split in two or one never ended.
func (r *workRig) receptions() string {
	rs, _, err := r.db.ListReceptions(r.ctx, tenant.ReceptionFilter{}, master.Page{Limit: 1000})
	if err != nil {
		return "not read: " + err.Error()
	}
	out := make([]string, 0, len(rs))
	for _, rc := range rs {
		out = append(out, fmt.Sprintf("%s arrival %d state %v ended %v counts %+v failure %q", rc.ID, rc.Arrival, rc.State, rc.State.Ended(), rc.Counts, rc.Failure))
	}
	return fmt.Sprintf("%d %v", len(out), out)
}

// archived reports whether want receptions have all reached done. One
// that ended otherwise, failed or quarantined, never will, and was once
// counted as archived, the test then finding its instances missing with
// no word of why: it ends the test at once, with every reception's state
// and failure.
func (r *workRig) archived(want int) bool {
	r.t.Helper()
	rs, _, err := r.db.ListReceptions(r.ctx, tenant.ReceptionFilter{}, master.Page{Limit: 1000})
	if err != nil {
		r.t.Fatal(err)
	}
	done := 0
	for _, rc := range rs {
		switch {
		case rc.State == reception.Done:
			done++
		case rc.State.Ended():
			r.t.Fatalf("a reception ended %v, not done: %s", rc.State, r.receptions())
		}
	}
	return done == want && len(rs) == want
}

// inStep reports whether every series of main is in step on copy.
func (r *workRig) inStep() bool {
	r.t.Helper()
	f, err := r.db.SwitchFacts(r.ctx, "main", "copy")
	if err != nil {
		r.t.Fatal(err)
	}
	return f.SeriesNotInStep == 0
}

// waitInStep waits until every series of main is in step on copy. The
// replicator's wait after a claim that found nothing grows to ninety
// seconds, and the wait after a failed copy to minutes, sized for a server
// and not for a rig on a loaded machine; so each poll wakes the replicator,
// which then claims what is due at once, and a timeout says what the
// replica's rows held, which a bare "timed out" does not.
func (r *workRig) waitInStep() {
	r.t.Helper()
	deadline := time.Now().Add(minWait)
	for !r.inStep() {
		if time.Now().After(deadline) {
			f, _ := r.db.SwitchFacts(r.ctx, "main", "copy")
			reps, _, _ := r.db.ListReplicas(r.ctx, "main", master.Page{Limit: 10})
			r.t.Fatalf("timed out waiting for every series to be in step on the replica: %d not in step; replicas %+v", f.SeriesNotInStep, reps)
		}
		r.w.WakeReplicas("lab")
		time.Sleep(50 * time.Millisecond)
	}
}

// files returns every file under the place at path below the tenant's
// directory, by key, and its SHA-256, read straight from the disk.
func (r *workRig) files(path, prefix string) map[string]string {
	r.t.Helper()
	base := filepath.Join(r.root, "lab", path)
	out := map[string]string{}
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		key := filepath.ToSlash(strings.TrimPrefix(p, base+string(filepath.Separator)))
		if !strings.HasPrefix(key, prefix) {
			return nil
		}
		b, err := os.ReadFile(p) // #nosec G304 G122 -- the test's own storage, which nothing else changes.
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		out[key] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

// catalogKeys returns the key, size and SHA-256 of every instance the
// catalog holds, by key.
func (r *workRig) catalogKeys() map[string]tenant.SeriesInstance {
	r.t.Helper()
	seriesList, err := r.db.ListSeries(r.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 1000})
	if err != nil {
		r.t.Fatal(err)
	}
	out := map[string]tenant.SeriesInstance{}
	for _, s := range seriesList.Items {
		ins, _, err := r.db.ListHeldInstances(r.ctx, label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label},
			master.Page{Limit: 1000})
		if err != nil {
			r.t.Fatal(err)
		}
		for _, in := range ins {
			out[in.Key] = in
		}
	}
	return out
}

// readWhole reads the object at key from the store named, opened as the
// server opens it by the row as it stands, and returns its SHA-256.
func (r *workRig) readWhole(storage, key string) string {
	r.t.Helper()
	row, err := r.db.Storage(r.ctx, storage)
	if err != nil {
		r.t.Fatal(err)
	}
	st, err := r.w.opener.OpenForReading(r.ctx, place.TenantOf("T0000000000001", "lab", r.db), row)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	rc, err := st.Read(r.ctx, key, 0, -1)
	if err != nil {
		r.t.Fatalf("%s on %s: %v", key, storage, err)
	}
	defer func() { _ = rc.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, rc); err != nil {
		r.t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// place0 returns the rig's tenant as the storage port opens its storages.
func place0(r *workRig) place.Tenant { return place.TenantOf("T0000000000001", "lab", r.db) }

// sortedKeys returns m's keys in order, for a failure's message.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
