// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/blob/dir"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// corpusFile reads a public test file of the reception tests' corpus.
func corpusFile(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "receive", "testdata", name)) // #nosec G304 -- a test's own file names.
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// reUID returns the file with the SOP Instance UID uid replaced, in the
// file meta information and in the data set alike, by a UID of the same
// length that ends in the digit last, so a copy of a corpus file is another
// instance of the same series.
func reUID(t testing.TB, file []byte, last byte) []byte {
	t.Helper()
	return reUIDOf(t, file, header.SOPInstanceUID, last)
}

// reUIDOf is reUID for any UID of the file's header (its SOP Instance UID,
// Series Instance UID or Study Instance UID): the file with that UID
// replaced everywhere by one of the same length ending in the digit last, so
// a copy of an archived file is another instance, another series or another
// study.
func reUIDOf(t testing.TB, file []byte, which header.Attribute, last byte) []byte {
	t.Helper()
	h, err := header.Read(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	old, _ := h.UID(which)
	if old == "" {
		t.Fatalf("the file has no UID %v", which)
	}
	changed := old[:len(old)-1] + string(last)
	if changed == old {
		t.Fatalf("the UID already ends in %c", last)
	}
	return bytes.ReplaceAll(file, []byte(old), []byte(changed))
}

// otherUID returns the file with the UID which of its header replaced, as
// reUIDOf does, by one that differs from it in its last digit, whatever
// that digit is.
func otherUID(t testing.TB, file []byte, which header.Attribute) []byte {
	t.Helper()
	h, err := header.Read(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	old, _ := h.UID(which)
	if old == "" {
		t.Fatalf("the file has no UID %v", which)
	}
	if old[len(old)-1] == '9' {
		return reUIDOf(t, file, which, '8')
	}
	return reUIDOf(t, file, which, '9')
}

// explicitLong is an element in Explicit VR Little Endian with a 32-bit
// length (PS3.5 7.1.2), as OB, OW, SQ and UT are written.
func explicitLong(group, element uint16, vr string, value []byte) []byte {
	b := binary.LittleEndian.AppendUint16(nil, group)
	b = binary.LittleEndian.AppendUint16(b, element)
	b = append(b, vr...)
	b = append(b, 0, 0)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(value))) // #nosec G115 -- a test's small value.
	return append(b, value...)
}

// explicitShort is an element in Explicit VR Little Endian with a 16-bit
// length, as LO is written.
func explicitShort(group, element uint16, vr string, value []byte) []byte {
	b := binary.LittleEndian.AppendUint16(nil, group)
	b = binary.LittleEndian.AppendUint16(b, element)
	b = append(b, vr...)
	b = binary.LittleEndian.AppendUint16(b, uint16(len(value))) // #nosec G115 -- a test's small value.
	return append(b, value...)
}

// pixelTagBytes is the start of a Pixel Data element in Explicit VR Little
// Endian with the VR OW.
var pixelTagBytes = []byte{0xE0, 0x7F, 0x10, 0x00, 'O', 'W', 0, 0}

// insertBeforePixelData returns the explicit-VR file with extra, elements of
// a private group that sorts before Pixel Data, written just before it.
func insertBeforePixelData(t testing.TB, file, extra []byte) []byte {
	t.Helper()
	i := bytes.LastIndex(file, pixelTagBytes)
	if i < 0 {
		t.Fatal("the file has no Pixel Data element of the VR OW in explicit VR")
	}
	out := append([]byte{}, file[:i]...)
	out = append(out, extra...)
	return append(out, file[i:]...)
}

// privateBulk returns the elements of a private group (7FDF) a test adds
// before pixel data: a binary value of 3000 bytes, which is bulk data over
// 1 KiB, and a text value of 70000 bytes, which is bulk data over 64 KiB.
// It returns the elements and the two values.
func privateBulk() (elements, binary3000, text70000 []byte) {
	binary3000 = bytes.Repeat([]byte{0xAB, 0xCD, 0xEF, 0x01}, 750)
	text70000 = bytes.Repeat([]byte("0123456789abcdef"), 4375)
	var b []byte
	b = append(b, explicitShort(0x7FDF, 0x0010, "LO", []byte("NOPACS TEST "))...)
	b = append(b, explicitLong(0x7FDF, 0x1001, "OB", binary3000)...)
	b = append(b, explicitLong(0x7FDF, 0x1002, "UT", text70000)...)
	return b, binary3000, text70000
}

// deflatedFile returns the file as Deflated Explicit VR Little Endian
// (PS3.5 A.5): its file meta information is rewritten to state that syntax,
// and its data set, which must be explicit VR little endian, follows
// compressed with raw DEFLATE.
func deflatedFile(t testing.TB, file []byte, last byte) []byte {
	t.Helper()
	file = reUID(t, file, last)
	h, err := header.Read(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	class, _ := h.UID(header.SOPClassUID)
	sop, _ := h.UID(header.SOPInstanceUID)
	// The data set starts after the meta group: the first element past
	// group 0002 (the (0008,0005) or (0008,0008) that opens a data set).
	i := 132
	for binary.LittleEndian.Uint16(file[i:]) == 2 {
		n := int(binary.LittleEndian.Uint16(file[i+6:]))
		if string(file[i+4:i+6]) == "OB" || string(file[i+4:i+6]) == "UN" {
			n = int(binary.LittleEndian.Uint32(file[i+8:])) + 4
		}
		i += 8 + n
	}
	pad := func(u string) []byte {
		if len(u)%2 == 1 {
			return append([]byte(u), 0)
		}
		return []byte(u)
	}
	var meta []byte
	meta = append(meta, explicitLong(2, 1, "OB", []byte{0, 1})...)
	meta = append(meta, explicitShort(2, 2, "UI", pad(class))...)
	meta = append(meta, explicitShort(2, 3, "UI", pad(sop))...)
	meta = append(meta, explicitShort(2, 0x10, "UI", pad("1.2.840.10008.1.2.1.99"))...)
	meta = append(meta, explicitShort(2, 0x12, "UI", pad("1.2.3.4"))...)
	out := append(make([]byte, 128), "DICM"...)
	out = append(out, explicitShort(2, 0, "UL", binary.LittleEndian.AppendUint32(nil, uint32(len(meta))))...) // #nosec G115 -- a test's small value.
	out = append(out, meta...)
	var z bytes.Buffer
	w, err := flate.NewWriter(&z, flate.DefaultCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(file[i:]); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return append(out, z.Bytes()...)
}

// fakeClock is a clock a test moves by hand: its waits are real and short.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

// Now returns the clock's time.
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// After waits a thousandth of d.
func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	return time.After(max(d/1000, time.Millisecond))
}

// advance moves the clock forward.
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// archive is lab1 after a real reception of files.
type archive struct {
	f *placeFixture
	// store is lab1's storage, opened as the reception wrote to it.
	store blob.Store
	// p is lab1's store.
	p tenant.Pipeline
	// sent maps a SOP Instance UID to the bytes that were received.
	sent map[string][]byte
	// pipe is the reception pipeline that archived them, still running,
	// and wait the clock it runs by.
	pipe *receive.Pipeline
	wait *settle
}

// receiveArchive makes lab1 receive and archive files, each a whole DICOM
// file, through the reception pipeline over lab1's real database and its
// directory storage, and waits until every one is held. The receiver is
// "scanner1", which archives as received, and the labels are made with a
// fixed naming key.
func receiveArchive(t *testing.T, f *placeFixture, files [][]byte) *archive {
	t.Helper()
	return receiveArchiveVia(t, f, files, nil)
}

// receiveArchiveVia is receiveArchive with the store the pipeline is given
// made by wrap from lab1's, or lab1's own when wrap is nil; the archive
// returned holds lab1's own.
func receiveArchiveVia(t *testing.T, f *placeFixture, files [][]byte, wrap func(tenant.Pipeline) tenant.Pipeline) *archive {
	t.Helper()
	f.ensureReceiving(t)
	a := startArchive(t, f, wrap, false)
	a.send(t, "scanner1", files...)
	return a
}

// receiveArchiveAt makes lab1 receive and archive files through receiver,
// as a server's reception does: the labels are made with the tenant's own
// naming key and a receiver that names a profile de-identifies with the
// tenant's own keys and checks the result. The receiver is one of lab1's
// (scanner1, which archives as received, or one made by deidReceiver); the
// archive returned keeps its pipeline running, so a test can receive more
// through the same or another receiver with its send. Every file reaches
// the catalog or the test fails.
func receiveArchiveAt(t *testing.T, f *placeFixture, receiver string, files [][]byte) *archive {
	t.Helper()
	a := startArchive(t, f, nil, true)
	a.send(t, receiver, files...)
	return a
}

// startArchive runs a reception pipeline over lab1's database and its
// directory storage, with nothing yet received. With tenantKeys the
// pipeline names with the tenant's naming key and de-identifies with the
// tenant's keys as a server does; without, it names with a fixed key and
// de-identifies nothing.
func startArchive(t *testing.T, f *placeFixture, wrap func(tenant.Pipeline) tenant.Pipeline, tenantKeys bool) *archive {
	t.Helper()
	store, err := dir.Open(filepath.Join(f.root, "lab1", "mri"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	p := f.pipelineOf("lab1")
	var hasher naming.Hasher
	if tenantKeys {
		hasher, err = f.registry.NamingHasher(ctx, "lab1")
	} else {
		hasher, err = naming.NewHasher(bytes.Repeat([]byte{9}, naming.MinKeyLength))
	}
	if err != nil {
		t.Fatal(err)
	}
	wait := newSettle()
	given := p
	if wrap != nil {
		given = wrap(p)
	}
	cfg := receive.Config{
		Tenant: "lab1", Store: given, Hasher: hasher, Clock: wait.clock, Wake: wait.Wake, IncomingRoot: filepath.Join(f.dir, "incoming"),
		OpenStorage: func(context.Context, string) (blob.Store, error) { return store, nil },
		Lease:       10 * time.Minute,
	}
	if tenantKeys {
		cfg.DeidKeys = func(ctx context.Context) (engine.Keys, error) { return f.registry.DeidKeys(ctx, "lab1") }
		cfg.Check = newCheck
	}
	pipe, err := receive.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pipe.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pipe.Stop(context.Background()) })
	f.pipe.Store(pipe)
	return &archive{f: f, store: store, p: p, sent: map[string][]byte{}, pipe: pipe, wait: wait}
}

// send makes the archive's pipeline receive files through receiver, as a
// caller of AE title PRISMA1 sends them, and waits until the catalog holds
// every one, those received before counted.
func (a *archive) send(t *testing.T, receiver string, files ...[]byte) {
	t.Helper()
	totals, err := a.p.CatalogTotals(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range files {
		h, err := header.Read(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		uid, _ := h.UID(header.SOPInstanceUID)
		a.sent[uid] = b
		out := a.pipe.Accept(context.Background(), receive.Arrival{Receiver: receiver, Body: bytes.NewReader(b),
			Caller: tenant.Caller{CallingAETitle: "PRISMA1", Address: "10.20.0.31:50288"}})
		if out.Status != receive.Received {
			t.Fatalf("a file was %v (%s), want received", out.Status, out.Reason)
		}
	}
	a.wait.await(t, a.pipe, a.p, int(totals.Instances)+len(files))
}

// ensureReceiving sets lab1 up to receive (storage "main", receiver
// "scanner1") unless a test already did, with a rule set or otherwise.
func (f *placeFixture) ensureReceiving(t *testing.T) {
	t.Helper()
	if _, err := f.pipelineOf("lab1").Receiver(context.Background(), "scanner1"); fault.KindOf(err) == fault.NotFound {
		f.receiving(t)
	}
}

// deidReceiver adds to lab1 a receiver called name, on port, archiving to
// the storage "main" and de-identifying with a profile of that name made
// from doc (version 1), and returns the receiver's name for receiveArchiveAt.
// lab1 is set up to receive first if a test has not. Each tweak changes the
// receiver (its defacing, for one) before it is added.
func (f *placeFixture) deidReceiver(t *testing.T, name string, port int32, doc *v1.ProfileDocument, tweak ...func(*v1.Receiver)) string {
	t.Helper()
	f.ensureReceiving(t)
	storeVersion(t, f.env, name, doc)
	r := dimseReceiver(name, "main", port)
	r.Deidentification = &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: name, Version: 1}}
	for _, change := range tweak {
		change(r)
	}
	mustCall[*v1.CreateReceiverResponse](t, "add "+name, createReceiver("lab1", r)(f.as(local)))
	return name
}

// archivedUIDs returns the UIDs an instance of lab1 is archived under after
// a receiver de-identified the file: the tenant's UID key replaces each of
// its three, the same way every time, so the answer is the one a catalog
// read gives.
func (f *placeFixture) archivedUIDs(t testing.TB, file []byte) uids {
	t.Helper()
	keys, err := f.registry.DeidKeys(ctx, "lab1")
	if err != nil {
		t.Fatal(err)
	}
	u := uidsOfFile(t, file)
	return uids{studyUID: engine.RemapUID(keys.UID, u.studyUID), seriesUID: engine.RemapUID(keys.UID, u.seriesUID), sop: engine.RemapUID(keys.UID, u.sop)}
}

// bytesOf reads the archived file of an instance the catalog holds, as it is
// stored.
func (a *archive) bytesOf(t testing.TB, in tenant.SeriesInstance) []byte {
	t.Helper()
	rc, err := a.store.Read(context.Background(), in.Key, in.Offset, in.Length)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	var b bytes.Buffer
	if _, err := b.ReadFrom(rc); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// heldBySOP returns the instance of lab1's catalog that has the SOP
// Instance UID sop, wherever it is held.
func (a *archive) heldBySOP(t *testing.T, sop string) (label.Path, tenant.SeriesInstance) {
	t.Helper()
	for _, p := range a.seriesList(t) {
		for _, in := range a.held(t, p) {
			if in.SOPInstanceUID == sop {
				return p, in
			}
		}
	}
	t.Fatalf("lab1 holds no instance %s", sop)
	return label.Path{}, tenant.SeriesInstance{}
}

// series returns the paths of lab1's series, by label.
func (a *archive) seriesList(t *testing.T) []label.Path {
	t.Helper()
	var out []label.Path
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		got, err := a.p.ListSeries(context.Background(), tenant.SeriesFilter{Order: tenant.OrderLabel}, page)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range got.Items {
			out = append(out, label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label})
		}
		if got.Next == "" {
			return out
		}
		page.Cursor = got.Next
	}
}

// held returns the instances a series holds, in order.
func (a *archive) held(t *testing.T, path label.Path) []tenant.SeriesInstance {
	t.Helper()
	var out []tenant.SeriesInstance
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		got, next, err := a.p.ListHeldInstances(context.Background(), path, page)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, got...)
		if next == "" {
			return out
		}
		page.Cursor = next
	}
}

// object reads a whole object of the storage.
func (a *archive) object(t testing.TB, key string) []byte {
	t.Helper()
	rc, err := a.store.Read(context.Background(), key, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	var b bytes.Buffer
	if _, err := b.ReadFrom(rc); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// sidecarKey returns the key of a series' metadata file.
func sidecarKey(t testing.TB, path label.Path) string {
	t.Helper()
	k, err := layout.MetadataKey(path)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// seriesRequest names a series of lab1.
func seriesRequest(p label.Path) *v1.GetSeriesMetadataRequest {
	return &v1.GetSeriesMetadataRequest{Tenant: "lab1", PatientLabel: p.Patient, StudyLabel: p.Study, SeriesLabel: p.Series}
}

// instanceRequest names an instance of a series of lab1.
func instanceRequest(p label.Path, id string) *v1.GetInstanceMetadataRequest {
	return &v1.GetInstanceMetadataRequest{Tenant: "lab1", PatientLabel: p.Patient, StudyLabel: p.Study, SeriesLabel: p.Series, InstanceId: id}
}

// bulkURI is what a BulkDataURI of the contract names.
type bulkURI struct {
	path           string
	offset, length int64
}

// parseURI reads a BulkDataURI of the contract: a relative reference of the
// form /tenants/<tenant>/instances/<patient>/<study>/<series>/<id>?offset=
// &length=.
func parseURI(t testing.TB, s string, p label.Path, id string) bulkURI {
	t.Helper()
	want := "/tenants/lab1/instances/" + p.Patient + "/" + p.Study + "/" + p.Series + "/" + id + "?offset="
	if !strings.HasPrefix(s, want) {
		t.Fatalf("BulkDataURI %q does not start with %q", s, want)
	}
	var u bulkURI
	rest := strings.TrimPrefix(s, want)
	off, length, ok := strings.Cut(rest, "&length=")
	if !ok {
		t.Fatalf("BulkDataURI %q has no length", s)
	}
	u.path = want
	for _, n := range []struct {
		text string
		dst  *int64
	}{{off, &u.offset}, {length, &u.length}} {
		var v int64
		for _, c := range n.text {
			if c < '0' || c > '9' {
				t.Fatalf("BulkDataURI %q holds a number that is not one", s)
			}
			v = v*10 + int64(c-'0')
		}
		*n.dst = v
	}
	return u
}
