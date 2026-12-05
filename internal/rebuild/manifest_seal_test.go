// SPDX-License-Identifier: Apache-2.0

package rebuild

import (
	"bytes"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/manifest"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRebuildLeavesOutAManifestNotSealed guards the seal of a series'
// manifest: the series a reception wrote, whose manifest is sealed for the
// tenant, are cataloged; one whose manifest carries no seal, or whose line
// was changed after it was sealed (another checksum of an instance, as a
// storage's damage or an edit would leave it, the seal kept), is left out
// and counted as unreadable, its instances removed from the catalog it is
// compared with, rather than cataloged as the storage now says it is.
func TestRebuildLeavesOutAManifestNotSealed(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, m manifest.Manifest) []byte{
		"no seal": func(t *testing.T, m manifest.Manifest) []byte {
			b, err := manifest.Encode(manifest.Manifest{Files: m.Files})
			if err != nil {
				t.Fatal(err)
			}
			return b
		},
		"a line changed": func(t *testing.T, m manifest.Manifest) []byte {
			m.Files[0].SHA256 = strings.Repeat("ab", 32)
			b, err := manifest.EncodeSealed(m)
			if err != nil {
				t.Fatal(err)
			}
			return b
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, false)
			r.archive(studyFiles...)
			p := r.seriesPaths()[0]
			mk, err := layout.ManifestKey(p)
			if err != nil {
				t.Fatal(err)
			}
			rc, err := r.storage.Read(r.ctx, mk, 0, -1)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := io.ReadAll(rc)
			_ = rc.Close()
			if err != nil {
				t.Fatal(err)
			}
			m, err := manifest.Decode(bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			if m.MAC == "" {
				t.Fatalf("the reception wrote the manifest unsealed: %s", raw)
			}
			if _, err := r.storage.Put(r.ctx, mk, bytes.NewReader(spoil(t, m))); err != nil {
				t.Fatal(err)
			}
			sc, err := r.p.CatalogSeries(r.ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			var writes atomic.Int64
			j, tallies := r.run(r.config(&writes), tenant.RebuildCompare)
			if tallies[tenant.TallyLeftOutUnreadable] != sc.Instances || tallies[tenant.DifferTally("series", "removed")] != 1 ||
				tallies[tenant.DifferTally("instances", "removed")] != sc.Instances {
				t.Errorf("the tallies are %v, want the series of the manifest not sealed left out", tallies)
			}
			if j.State != tenant.JobPartial || j.Counts.InstancesRefused != sc.Instances {
				t.Errorf("the rebuild ended %+v, want partial with the %d instances of the series left out", j, sc.Instances)
			}
		})
	}
}

// TestRebuildLeavesOutASeriesWhoseMetadataFileWasChanged guards the seal's
// cover of a series' metadata file: the manifest is sealed with the digest
// of the metadata file beside it, so a metadata file changed on the storage
// after it was written (here one byte of white space, which changes no value
// a parse sees, as an edit by hand or a storage's damage could leave it) is
// refused with its manifest: the series is left out and counted as
// unreadable, its reason naming the metadata file, rather than cataloged from
// values nothing vouches for.
func TestRebuildLeavesOutASeriesWhoseMetadataFileWasChanged(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles...)
	p := r.seriesPaths()[0]
	sk, err := layout.MetadataKey(p)
	if err != nil {
		t.Fatal(err)
	}
	rc, err := r.storage.Read(r.ctx, sk, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.IndexByte(raw, '\n')
	if i < 0 || i+1 >= len(raw) || raw[i+1] != '{' {
		t.Fatalf("the metadata file has no line after its header: %.200s", raw)
	}
	edited := append(append(append([]byte{}, raw[:i+1]...), ' '), raw[i+1:]...)
	if _, err := r.storage.Put(r.ctx, sk, bytes.NewReader(edited)); err != nil {
		t.Fatal(err)
	}
	sc, err := r.p.CatalogSeries(r.ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	var writes atomic.Int64
	cfg := r.config(&writes)
	lines := &lockedBuffer{}
	cfg.Logger = slog.New(slog.NewTextHandler(lines, nil))
	j, tallies := r.run(cfg, tenant.RebuildCompare)
	if tallies[tenant.TallyLeftOutUnreadable] != sc.Instances || tallies[tenant.DifferTally("series", "removed")] != 1 ||
		tallies[tenant.DifferTally("instances", "removed")] != sc.Instances {
		t.Errorf("the tallies are %v, want the series of the changed metadata file left out", tallies)
	}
	if j.State != tenant.JobPartial || j.Counts.InstancesRefused != sc.Instances {
		t.Errorf("the rebuild ended %+v, want partial with the %d instances of the series left out", j, sc.Instances)
	}
	if got := lines.String(); !strings.Contains(got, "beside its metadata file "+sk) {
		t.Errorf("the series was not left out naming its metadata file %s; the log says:\n%s", sk, got)
	}
}

// lockedBuffer is a log's lines, written from the supervisor's goroutines.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
