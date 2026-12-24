// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob/dir"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// dirRoots answers the installation's one directory root, "fast".
type dirRoots string

// DirectoryRoots answers the root.
func (r dirRoots) DirectoryRoots(context.Context) (settings.DirectoryRoots, error) {
	return settings.DirectoryRoots{{Name: "fast", Path: string(r)}}, nil
}

// S3Endpoints answers none.
func (dirRoots) S3Endpoints(context.Context) (settings.S3Endpoints, error) { return nil, nil }

// archived is a tenant of one series of one instance, MR_small.dcm of the
// public corpus, held on the directory storage "main" or on its replica
// "copy", which the catalog says is in step: each file is put where a test
// puts it, so a test can leave the primary without it. Its store is the
// fake store with the catalog's reads of that series: a search of series
// finds it with values, its instance is listed held, and a search of its
// instances answers its Image Type when the condition names a value it
// holds.
type archived struct {
	*fakeStore
	root   string
	file   []byte
	series tenant.CatalogSeries
	values tenant.SearchValues
	held   tenant.SeriesInstance
	// imageType is the instance's Image Type in its row of the instance
	// search table; instanceConds the conditions its searches were asked.
	imageType     []string
	instanceConds []string
}

// part10 returns the Media Storage SOP Instance UID (0002,0003) of a Part 10
// file and its data set, the bytes after the file meta information (PS3.10
// 7.1), which is Explicit VR Little Endian and opens with its group's length.
func part10(t *testing.T, file []byte) (string, []byte) {
	t.Helper()
	const start = 132 // the preamble and "DICM"
	if len(file) < start+12 || string(file[128:start]) != "DICM" ||
		binary.LittleEndian.Uint32(file[start:]) != 0x00000002 {
		t.Fatal("not a Part 10 file opening with its meta group's length")
	}
	end := start + 12 + int(binary.LittleEndian.Uint32(file[start+8:]))
	sop := ""
	for at := start + 12; at+8 <= end; {
		group, elem := binary.LittleEndian.Uint16(file[at:]), binary.LittleEndian.Uint16(file[at+2:])
		vr := string(file[at+4 : at+6])
		head, n := 8, int(binary.LittleEndian.Uint16(file[at+6:]))
		if vr == "OB" || vr == "OW" || vr == "UN" || vr == "SQ" || vr == "UT" {
			head, n = 12, int(binary.LittleEndian.Uint32(file[at+8:]))
		}
		if group == 0x0002 && elem == 0x0003 {
			sop = strings.TrimRight(string(file[at+head:at+head+n]), "\x00 ")
		}
		at += head + n
	}
	if sop == "" || end > len(file) {
		t.Fatal("the file meta information holds no Media Storage SOP Instance UID")
	}
	return sop, file[end:]
}

// newArchived makes the tenant's storages, empty, with the series' values
// (its Accession Number among them).
func newArchived(t *testing.T) *archived {
	t.Helper()
	file, err := os.ReadFile(filepath.Join("..", "receive", "testdata", "MR_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	sop, _ := part10(t, file)
	a := &archived{fakeStore: &fakeStore{}, root: t.TempDir(), file: file, imageType: []string{"ORIGINAL", "PRIMARY", "AXIAL"}}
	path := label.Path{Patient: "pat-01", Study: "stu-01", Series: "t1w"}
	key, err := layout.InstanceKey(path, sop)
	if err != nil {
		t.Fatal(err)
	}
	a.series = tenant.CatalogSeries{ID: "s1", PatientLabel: path.Patient, StudyLabel: path.Study, Label: path.Series,
		SeriesUID: "1.2.826.0.1.3680043.2.1125.9.1", Storage: "main", Instances: 1, Bytes: int64(len(file))}
	a.values = tenant.SearchValues{"study.study_uid": {"1.2.826.0.1.3680043.2.1125.8.1"}, "AccessionNumber": {"ACC-7"}, "patient.label": {path.Patient}}
	a.held = tenant.SeriesInstance{SOPInstanceUID: sop, Storage: "main", Key: key, Length: int64(len(file)), Size: int64(len(file)),
		ArchivedSHA256: tenant.SHA256(sha256.Sum256(file))}
	for _, name := range []string{"main", "copy"} {
		if err := os.MkdirAll(filepath.Join(a.root, "lab", name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return a
}

// put puts the instance's file and the series' metadata file, whose line
// names neither the SOP class nor the transfer syntax (so a plan reads them
// from the file), on the storage named name.
func (a *archived) put(t *testing.T, name string) {
	t.Helper()
	st, err := dir.Open(filepath.Join(a.root, "lab", name))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	if _, err := st.Put(ctx, a.held.Key, bytes.NewReader(a.file)); err != nil {
		t.Fatal(err)
	}
	var meta bytes.Buffer
	w := sidecar.NewWriter(&meta)
	sum := sha256.Sum256(a.file)
	if err := w.Add(sidecar.Instance{SOPInstanceUID: a.held.SOPInstanceUID, Key: a.held.Key, Size: int64(len(a.file)), SHA256: hex.EncodeToString(sum[:])}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	key, err := layout.MetadataKey(a.path())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Put(ctx, key, &meta); err != nil {
		t.Fatal(err)
	}
}

// path places the series.
func (a *archived) path() label.Path {
	return label.Path{Patient: a.series.PatientLabel, Study: a.series.StudyLabel, Series: a.series.Label}
}

// Search answers a search of series with the series and its values, and
// one of instances with the instance and its Image Type, unless the
// condition names an Image Type the instance does not hold.
func (a *archived) Search(_ context.Context, q tenant.SearchQuery) (tenant.SearchResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.searches++
	cond := query.Print(q.Condition)
	a.conditions = append(a.conditions, cond)
	if q.Level == query.LevelInstance {
		a.instanceConds = append(a.instanceConds, cond)
		if strings.Contains(cond, "ImageType") && !slices.ContainsFunc(a.imageType, func(v string) bool { return strings.Contains(cond, strconv.Quote(v)) }) {
			return tenant.SearchResult{}, nil
		}
		return tenant.SearchResult{Instances: []tenant.SearchInstance{{SeriesUID: a.series.SeriesUID, SOPInstanceUID: a.held.SOPInstanceUID}},
			Values: []tenant.SearchValues{{"ImageType": a.imageType}}}, nil
	}
	return tenant.SearchResult{Series: []tenant.CatalogSeries{a.series}, Values: []tenant.SearchValues{a.values}}, nil
}

// ListHeldInstances lists the instance.
func (a *archived) ListHeldInstances(context.Context, label.Path, master.Page) ([]tenant.SeriesInstance, string, error) {
	return []tenant.SeriesInstance{a.held}, "", nil
}

// Storage answers each storage as a directory storage of the root.
func (a *archived) Storage(_ context.Context, name string) (tenant.Storage, error) {
	return tenant.Storage{Name: name, Type: tenant.StorageDirectory, Tier: tenant.TierOnline,
		Directory: tenant.DirectoryStorage{Root: "fast", Path: name}}, nil
}

// CatalogSeries answers the series.
func (a *archived) CatalogSeries(context.Context, label.Path) (tenant.CatalogSeries, error) {
	return a.series, nil
}

// InStepReplicas answers "copy" in step for the series.
func (a *archived) InStepReplicas(context.Context, []string) (map[string][]string, error) {
	return map[string][]string{a.series.SeriesUID: {"copy"}}, nil
}

// HeldInstance answers the instance.
func (a *archived) HeldInstance(context.Context, label.Path, string) (tenant.SeriesInstance, error) {
	return a.held, nil
}

// RecordReplicaDamage records nothing.
func (a *archived) RecordReplicaDamage(context.Context, tenant.ReplicaDamageRecord) (bool, error) {
	return false, nil
}

// RecordReadDamage records nothing.
func (a *archived) RecordReadDamage(context.Context, tenant.ReadDamageRecord) (tenant.ScrubFinding, bool, error) {
	return tenant.ScrubFinding{}, false, nil
}

// service returns a Query/Retrieve service over the tenant, its reads
// through checked stores over the root that fail over to "copy".
func (a *archived) service(t *testing.T) *Service {
	t.Helper()
	n := 0
	s, err := New(Config{Tenant: "lab", Store: func() (tenant.Pipeline, error) { return a, nil },
		Stores: func(p tenant.Pipeline) *checkedread.Stores {
			return checkedread.NewStores(place.Opener{Values: dirRoots(a.root)},
				func(context.Context, string) (string, error) { return "T0000000000001", nil }, p, "lab")
		},
		Settings: func(tenant.Pipeline) Settings {
			return fakeSettings{matches: cmp.Or(a.maxMatches, 100), retrieves: 1, headerLimit: a.headerLimit}
		},
		NewID: func() string {
			n++
			return "id" + strconv.Itoa(n)
		}, Now: func() time.Time { return time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	s.seams.closeWait = time.Millisecond
	return s
}

// sendAll runs a planned retrieve, reading each item whole as the library
// sends it, and returns the bytes read of each instance.
func sendAll(t *testing.T, s *Service, rv *Retrieval) map[string][]byte {
	t.Helper()
	got := map[string][]byte{}
	if err := s.Run(t.Context(), rv, func(it Item) error {
		rc, err := it.Open(t.Context(), true)
		if err != nil {
			it.Done(Outcome{NotSent: SendFailed})
			return nil //nolint:nilerr // the item failed alone, as a sub-operation does.
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			it.Done(Outcome{NotSent: SendFailed})
			return nil //nolint:nilerr // the item failed alone, as a sub-operation does.
		}
		got[it.SOPInstanceUID] = b
		it.Done(Outcome{Status: 0x0000, TransferSyntaxUID: it.TransferSyntaxUID})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return got
}
