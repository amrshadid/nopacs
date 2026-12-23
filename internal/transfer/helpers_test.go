// SPDX-License-Identifier: Apache-2.0

package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/blob/dir"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// corpusDir holds the public test file the instances are made from.
const corpusDir = "../receive/testdata"

// generated returns n distinct instances made from MR_small.dcm.
func generated(t testing.TB, n int) [][]byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(corpusDir, "MR_small.dcm")) // #nosec G304 -- a test's own file name.
	if err != nil {
		t.Fatal(err)
	}
	g := testkit.NewGenerator(t, b)
	out := make([][]byte, n)
	for i := range n {
		r, _ := g.File(i, 256)
		if out[i], err = io.ReadAll(r); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// uidOf returns the SOP Instance UID a file holds.
func uidOf(t testing.TB, b []byte) string {
	t.Helper()
	h, err := header.Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	u, ok := h.UID(header.SOPInstanceUID)
	if !ok {
		t.Fatal("a test file holds no SOP Instance UID")
	}
	return u
}

// fixture is the source tenant: a SQLite database with a directory storage
// and archived instances on it, as a transfer reads them.
type fixture struct {
	t     testing.TB
	ctx   context.Context
	dir   string
	p     tenant.Pipeline
	store blob.Store
	seq   atomic.Int64
	// files are the archived files by SOP Instance UID, keys their storage keys.
	files map[string][]byte
	keys  map[string]string
	// now is the fixture's clock, which a test moves.
	now atomic.Int64
}

// profile is the profile version the fixture records its instances with.
var fixtureProfile = tenant.ProfileRef{Name: "research", Version: 1}

// newFixture makes the tenant "lab" with a storage "main" and a receiver.
func newFixture(t testing.TB) *fixture {
	t.Helper()
	f := &fixture{t: t, ctx: context.Background(), dir: t.TempDir(), files: map[string][]byte{}, keys: map[string]string{}}
	f.now.Store(time.Now().UTC().Truncate(time.Microsecond).UnixMicro())
	s, err := (driver.SQLiteTenants{DataDir: f.dir}).Open(f.ctx, "T0000000000001", "lab", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.p = s.(tenant.Pipeline)
	root := filepath.Join(f.dir, "storage")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	ds, err := dir.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	f.store = ds
	at := f.clock().Add(-48 * time.Hour)
	if _, err := f.p.CreateStorage(f.ctx, tenant.Storage{Name: "main", Type: tenant.StorageDirectory, Directory: tenant.DirectoryStorage{Root: "archive"}},
		at, f.audit(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.p.CreateReceiver(f.ctx, tenant.Receiver{Name: "recv", Type: tenant.ReceiverDIMSE, Enabled: true, Storage: "main",
		QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 34,
		DIMSE: tenant.DIMSEReceiver{Port: 11112, AETitle: "ARCHIVE", AnyCaller: true}}, at, f.audit(), nil); err != nil {
		t.Fatal(err)
	}
	// The store keeps a version's texts as given and checks only the checksum:
	// a transfer reads no profile, only that one is recorded.
	expanded := []byte("expanded form of research")
	sum := sha256.Sum256(expanded)
	if _, _, err := f.p.(tenant.Profiles).CreateProfileVersion(f.ctx, tenant.NewProfileVersion{Name: fixtureProfile.Name,
		Source: []byte("source of research"), Expanded: expanded, Checksum: hex.EncodeToString(sum[:])}, at, f.audit(), nil); err != nil {
		t.Fatal(err)
	}
	return f
}

// clock is the fixture's time.
func (f *fixture) clock() time.Time { return time.UnixMicro(f.now.Load()).UTC() }

// audit returns a new audit entry for a change the test makes.
func (f *fixture) audit() master.AuditEntry {
	return master.AuditEntry{ID: "a" + strconv.FormatInt(f.seq.Add(1), 10) + "x", Time: f.clock(), KeyID: "K1234567890a",
		RemoteAddress: "192.0.2.10:50000", Method: "Test", TenantName: "lab", Outcome: master.OutcomeDone, RequestID: "r1"}
}

// id returns a new id with prefix.
func (f *fixture) id(prefix string) string { return fmt.Sprintf("%s%08d", prefix, f.seq.Add(1)) }

// seriesFiles are the files of one series to archive, under its label.
type seriesFiles struct {
	label string
	files [][]byte
}

// archive archives the series into a study of patient pat-01 through the
// tenant port, as a reception would, and puts each file on the storage under
// its key. asReceived archives them with no profile version.
func (f *fixture) archive(study string, asReceived bool, seriesList ...seriesFiles) {
	f.t.Helper()
	t := f.t
	at := f.clock().Add(-time.Hour)
	studyUID := "1.2.826.0.1.3680043.10.543." + strconv.FormatInt(f.seq.Add(1), 10)
	r, _, err := f.p.OpenReception(f.ctx, "recv", studyUID, f.id("rc"), at)
	if err != nil {
		t.Fatal(err)
	}
	type held struct {
		series int
		uid    string
		b      []byte
		sum    tenant.SHA256
	}
	var all []held
	var files []tenant.ReceivedFile
	for si, sc := range seriesList {
		for _, b := range sc.files {
			u := uidOf(t, b)
			sum := tenant.SHA256(sha256.Sum256(b))
			all = append(all, held{series: si, uid: u, b: b, sum: sum})
			files = append(files, tenant.ReceivedFile{ReceptionID: r.ID, SOPInstanceUID: u, SeriesUID: studyUID + "." + strconv.Itoa(si+1),
				StudyUID: studyUID, SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1",
				Size: int64(len(b)), SHA256: sum, Incoming: r.ID + "/" + u + ".dcm",
				Caller: tenant.Caller{CallingAETitle: "SCANNER1", CalledAETitle: "ARCHIVE", Address: "192.0.2.7:51234"}, Association: "assoc1"})
		}
	}
	if _, err := f.p.AddReceivedFiles(f.ctx, files, at, nil); err != nil {
		t.Fatal(err)
	}
	step := func(from reception.State, ev reception.Event) {
		t.Helper()
		st := tenant.ReceptionStep{ID: r.ID, From: from, Event: ev, At: r.StepTime.Add(time.Second)}
		if ev == reception.Identify {
			st.PatientLabel, st.StudyLabel, st.Storage = "pat-01", study, "main"
		}
		if r, err = f.p.StepReception(f.ctx, st, nil); err != nil {
			t.Fatalf("step %s: %v", ev, err)
		}
	}
	step(reception.Receiving, reception.Quiet)
	step(reception.Complete, reception.Identify)
	claims := make([]tenant.InstanceClaim, len(files))
	for i, fl := range files {
		claims[i] = tenant.InstanceClaim{SOPInstanceUID: fl.SOPInstanceUID, StudyUID: fl.StudyUID, SeriesUID: fl.SeriesUID, SHA256: fl.SHA256}
	}
	if _, err := f.p.ClaimInstances(f.ctx, r.ID, claims, r.StepTime, nil); err != nil {
		t.Fatal(err)
	}
	for si, sc := range seriesList {
		p := label.Path{Patient: "pat-01", Study: study, Series: sc.label}
		var confirmed []tenant.ConfirmedInstance
		for _, h := range all {
			if h.series != si {
				continue
			}
			key, err := layout.InstanceKey(p, h.uid)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.store.Put(f.ctx, key, bytes.NewReader(h.b)); err != nil {
				t.Fatal(err)
			}
			f.files[h.uid], f.keys[h.uid] = h.b, key
			ci := tenant.ConfirmedInstance{SOPInstanceUID: h.uid, Key: key, Length: int64(len(h.b)), Size: int64(len(h.b)), ArchivedSHA256: h.sum}
			if !asReceived {
				ci.Profile = fixtureProfile
			}
			confirmed = append(confirmed, ci)
		}
		c := tenant.SeriesCommit{ReceptionID: r.ID, StudyUID: studyUID, SeriesUID: studyUID + "." + strconv.Itoa(si+1), PatientLabel: p.Patient,
			StudyLabel: p.Study, SeriesLabel: p.Series, Storage: "main", ManifestSHA256: tenant.SHA256(sha256.Sum256([]byte(p.Series))), At: r.StepTime,
			Instances: confirmed}
		if _, err := f.p.CommitSeries(f.ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	step(reception.Identified, reception.Archive)
	step(reception.Archived, reception.Verify)
	step(reception.Verified, reception.Finish)
}

// source is the fixture as the runner reads it: the real store, with the
// corrections a move's fake deleter made answered from its own record.
type source struct {
	tenant.Pipeline
	*fixture
	mu          sync.Mutex
	corrections map[string]record.State
	// made are the corrections the fake deleter made, as ListCorrections
	// answers them; gone says the source's patient is deleted, as the
	// catalog then answers it (not found), which the fake deleter sets.
	made []tenant.Correction
	gone atomic.Bool
	// failRecord makes the next RecordTransferDelete fail, as a stop between
	// a delete and its record does.
	failRecord atomic.Bool
}

// ListCorrections answers the corrections the fake deleter made.
func (s *source) ListCorrections(_ context.Context, _ tenant.CorrectionFilter, _ master.Page) ([]tenant.Correction, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]tenant.Correction(nil), s.made...), "", nil
}

// RecordTransferDelete fails once when a test asks, then records.
func (s *source) RecordTransferDelete(ctx context.Context, id, correction string) error {
	if s.failRecord.CompareAndSwap(true, false) {
		return fault.New(fault.Unavailable, "the database does not answer")
	}
	return s.Pipeline.RecordTransferDelete(ctx, id, correction)
}

// ListStudies is the catalog's, or not found once the patient is deleted.
func (s *source) ListStudies(ctx context.Context, f tenant.StudyFilter, p master.Page) (tenant.CatalogPage[tenant.CatalogStudy], error) {
	if s.gone.Load() {
		return tenant.CatalogPage[tenant.CatalogStudy]{}, fault.New(fault.NotFound, "the tenant holds no such patient")
	}
	return s.Pipeline.ListStudies(ctx, f, p)
}

// ListSeries is the catalog's, or not found once the patient is deleted.
func (s *source) ListSeries(ctx context.Context, f tenant.SeriesFilter, p master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error) {
	if s.gone.Load() {
		return tenant.CatalogPage[tenant.CatalogSeries]{}, fault.New(fault.NotFound, "the tenant holds no such study")
	}
	return s.Pipeline.ListSeries(ctx, f, p)
}

// Correction answers the correction the fake deleter made, or the store's.
func (s *source) Correction(ctx context.Context, id string) (tenant.Correction, error) {
	s.mu.Lock()
	st, ok := s.corrections[id]
	s.mu.Unlock()
	if ok {
		return tenant.Correction{ID: id, State: st}, nil
	}
	return s.Pipeline.Correction(ctx, id)
}

// storages reads the fixture's storage and counts the objects it opened.
type storages struct {
	s      blob.Store
	opened atomic.Int64
}

// Open reads the object from the storage.
func (s *storages) Open(ctx context.Context, obj checkedread.Object, offset, length int64) (checkedread.Opened, error) {
	if obj.Damaged {
		return checkedread.Opened{}, checkedread.ErrMarked
	}
	s.opened.Add(1)
	rc, err := s.s.Read(ctx, obj.Key, offset, length)
	return checkedread.Opened{Body: rc, Storage: obj.Storage}, err
}

// Mismatch records nothing: there is no replica.
func (*storages) Mismatch(context.Context, checkedread.Opened, error) error { return nil }
