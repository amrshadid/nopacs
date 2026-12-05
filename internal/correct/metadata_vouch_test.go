// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/manifest"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// editedSyntax is the transfer syntax a metadata file changed on the
// storage names for one instance in place of the one it was archived in.
const editedSyntax = "1.2.840.10008.1.2"

// editLineSyntax changes, in the series' metadata file at sk on st, the
// transfer syntax of the line of uid, as anyone who can write to the
// storage could, and answers the bytes put.
func editLineSyntax(t *testing.T, st blob.Store, sk, uid string) []byte {
	t.Helper()
	lines := strings.Split(string(readKey(t, st, sk)), "\n")
	edited := false
	for i, l := range lines {
		j := strings.Index(l, `"transfer_syntax":"`)
		if !strings.Contains(l, uid) || j < 0 {
			continue
		}
		j += len(`"transfer_syntax":"`)
		k := strings.Index(l[j:], `"`)
		lines[i] = l[:j] + editedSyntax + l[j+k:]
		edited = true
	}
	if !edited {
		t.Fatalf("the metadata file names no transfer syntax for %s", uid)
	}
	b := []byte(strings.Join(lines, "\n"))
	if _, err := st.Put(t.Context(), sk, bytes.NewReader(b)); err != nil {
		t.Fatal(err)
	}
	return b
}

// TestAReplaceRefusesAMetadataFileChangedOnTheStorage guards a replace
// against a series' metadata file edited on the storage: the file is
// neither the one the catalog keeps nor the one the manifest is sealed
// beside, so the replace writes neither it nor the manifest again (sealed
// beside the edit, the edit would become the archive's own), and both stay
// as the storage holds them.
func TestAReplaceRefusesAMetadataFileChangedOnTheStorage(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:7]...)
	e := r.engine()
	s := r.seriesWith(2)
	path := pathOf(s)
	held := r.held(path)
	in, other := held[0], held[1]
	mk, _ := layout.ManifestKey(path)
	sk, _ := layout.MetadataKey(path)
	forged := editLineSyntax(t, r.storage, sk, other.SOPInstanceUID)
	before := readKey(t, r.storage, mk)

	old := readKey(t, r.storage, in.Key)
	corrected := append(append([]byte(nil), old...), 0)
	q := r.holdDifferent(s, in, corrected)
	_, err := e.Replace(r.ctx, ReplaceRequest{Quarantine: q, Storage: "main", Path: path, UID: in.SOPInstanceUID,
		Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(corrected)), nil }, Line: r.lineFor(path, in.SOPInstanceUID),
		Reason: "corrected re-send", Audit: r.audit()})
	if fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "metadata file on the storage is not the one the archive wrote") {
		t.Fatalf("the replace over an edited metadata file answered %v; want it refused", err)
	}
	if got := readKey(t, r.storage, sk); !bytes.Equal(got, forged) {
		t.Error("the replace wrote the series' metadata file again over the edit")
	}
	if got := readKey(t, r.storage, mk); !bytes.Equal(got, before) {
		t.Error("the replace sealed the series' manifest again beside the edited metadata file")
	}
}

// TestARelabelRefusesASeriesChangedOnTheStorage guards a relabel against a
// series changed on its primary: a manifest with an instance dropped (and
// no seal), or a metadata file with a value edited, is not copied under the
// new labels and sealed there as the archive's; the relabel is abandoned
// and nothing is written under the new labels.
func TestARelabelRefusesASeriesChangedOnTheStorage(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, r *rig, from label.Path, held []tenant.SeriesInstance){
		"an instance dropped from the manifest": func(t *testing.T, r *rig, from label.Path, held []tenant.SeriesInstance) {
			mk, _ := layout.ManifestKey(from)
			m, err := manifest.Decode(bytes.NewReader(readKey(t, r.storage, mk)))
			if err != nil {
				t.Fatal(err)
			}
			var kept []manifest.File
			for _, f := range m.Files {
				if f.SOPInstanceUID != held[0].SOPInstanceUID {
					kept = append(kept, f)
				}
			}
			plain, err := manifest.Encode(manifest.Manifest{Files: kept})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.storage.Put(r.ctx, mk, bytes.NewReader(plain)); err != nil {
				t.Fatal(err)
			}
		},
		"a value of the metadata file edited": func(t *testing.T, r *rig, from label.Path, held []tenant.SeriesInstance) {
			sk, _ := layout.MetadataKey(from)
			editLineSyntax(t, r.storage, sk, held[1].SOPInstanceUID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, false)
			r.archive(studyFiles[:7]...)
			e := r.engine()
			s := r.seriesWith(3)
			from := pathOf(s)
			spoil(t, r, from, r.held(from))
			c, err := e.Relabel(r.ctx, RelabelRequest{Target: tenant.CorrectionTarget{Patient: from.Patient, Study: from.Study, Series: from.Series},
				ToLabel: "renamed", Reason: "wrong series name", Audit: r.audit()})
			if err != nil {
				t.Fatal(err)
			}
			got, _ := e.ContinueRelabel(r.ctx, c.ID)
			if got.State != record.StateAbandoned {
				t.Errorf("the relabel of a series changed on the storage ended %s; want abandoned", got.State)
			}
			to := label.Path{Patient: from.Patient, Study: from.Study, Series: "renamed"}
			for _, k := range []func(label.Path) (string, error){layout.ManifestKey, layout.MetadataKey} {
				key, _ := k(to)
				if _, err := r.storage.Stat(r.ctx, key); fault.KindOf(err) != fault.NotFound {
					t.Errorf("the relabel left %s under the new labels (%v)", key, err)
				}
			}
		})
	}
}

// TestAReceptionHoldsItsFilesBesideAChangedMetadataFile guards a reception
// into a series whose metadata file was edited on the storage: the step
// does not merge the edited file and seal the manifest beside it; it holds
// the reception's files (the storage gave a wrong answer) and leaves the
// series' metadata file and manifest as the storage holds them.
func TestAReceptionHoldsItsFilesBesideAChangedMetadataFile(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:6]...)
	s := r.seriesWith(4)
	path := pathOf(s)
	held := r.held(path)
	mk, _ := layout.ManifestKey(path)
	sk, _ := layout.MetadataKey(path)
	forged := editLineSyntax(t, r.storage, sk, held[1].SOPInstanceUID)
	before := readKey(t, r.storage, mk)
	r.archive(studyFiles[6])
	if n := len(r.held(path)); n != 4 {
		t.Errorf("the series holds %d instances after a reception beside its edited metadata file; want the 4 it held", n)
	}
	if got := readKey(t, r.storage, sk); !bytes.Equal(got, forged) {
		t.Error("the reception wrote the series' metadata file again over the edit")
	}
	if got := readKey(t, r.storage, mk); !bytes.Equal(got, before) {
		t.Error("the reception sealed the series' manifest again beside the edited metadata file")
	}
	qs, _, err := r.p.ListQuarantined(r.ctx, tenant.QuarantineFilter{}, master.Page{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, q := range qs {
		if q.Reason == tenant.QuarantineStorageRefused && q.Details["fault"] == tenant.FaultWrongAnswer {
			found = true
		}
	}
	if !found {
		t.Errorf("the reception's file is not held as a wrong answer of the storage: %+v", qs)
	}
}
