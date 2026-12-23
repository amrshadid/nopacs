// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestJoinRefusesAStudyWhoseMetadataWasChanged guards the values a joined
// result takes from its study: they are read from the series' metadata
// file only when the archive vouches for it (the catalog's digest of it,
// else the manifest sealed beside it, which must list that series' own
// files), only when its first line names the study and series the catalog
// holds, and only when they name the patient the file is filed under. So a
// well-formed line changed on the storage after the seal, with keys and
// without, and another patient's sealed metadata file and manifest copied
// over the study's series, are never written into a result as the
// archive's own: the result is held (join_refused, no_identity) and not
// archived.
func TestJoinRefusesAStudyWhoseMetadataWasChanged(t *testing.T) {
	for _, c := range []struct {
		name  string
		keyed bool
		// change changes the storage under the archived source.
		change func(t *testing.T, e *env, src archivedSource)
	}{
		{"sealed", true, changeAccession},
		{"without keys", false, changeAccession},
		{"another patient's sealed pair", true, swapInAnotherPatient},
	} {
		t.Run(c.name, func(t *testing.T) {
			opts := joinOptions()
			if c.keyed {
				opts.keys = testkit.InstallationKeys(t)
			}
			e := newEnv(t, opts)
			src := archiveSource(t, e)
			c.change(t, e, src)
			e.setJoin(true, tenant.JoinUnknownRefuse)
			n := len(e.receptions())
			e.sendBytes(resultOf(t, src, nil), Received)
			e.settle(n + 1)
			var causes []string
			for _, q := range e.held() {
				if q.Reason == tenant.QuarantineJoinRefused {
					causes = append(causes, q.Details["cause"])
				}
			}
			if len(causes) != 1 || causes[0] != tenant.JoinRefusedNoIdentity {
				t.Errorf("join_refused holds with causes %v, want one %q", causes, tenant.JoinRefusedNoIdentity)
			}
			if got, ok := e.archivedFiles()[remapped(resultInstance)]; ok {
				t.Errorf("a result was joined from a metadata file changed on the storage, with Patient ID %q",
					textOf(got.ds, tagPatientID))
			}
		})
	}
}

// TestArchiveRefusesAnotherSeriesSealedPair guards the check the archive
// step makes of a series' metadata file before it merges it
// (metadataVouch): another series' sealed metadata file and manifest,
// copied over a series', verify under the tenant's key, since the seal
// binds a manifest to the tenant and not to the series' place, but the
// manifest lists another series' files, so the check refuses it. The
// series' own sealed pair, checked the same way with no catalog digest to
// fall back on, is still taken: a manifest stored before keeps verifying.
func TestArchiveRefusesAnotherSeriesSealedPair(t *testing.T) {
	opts := joinOptions()
	opts.keys = testkit.InstallationKeys(t)
	e := newEnv(t, opts)
	src := archiveSource(t, e)
	cat, err := e.store.CatalogLabels(e.ctx, src.study, nil)
	if err != nil || cat.Study == nil {
		t.Fatalf("the source study is not in the catalog: %v", err)
	}
	page, err := e.store.ListSeries(e.ctx, tenant.SeriesFilter{PatientLabel: cat.Study.PatientLabel, StudyLabel: cat.Study.StudyLabel},
		master.Page{Limit: 2})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("the source study's series %+v, err %v, want one", page.Items, err)
	}
	s := page.Items[0]
	path := label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}
	row, err := e.store.CatalogSeries(e.ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	manifestKey, err := layout.ManifestKey(path)
	if err != nil {
		t.Fatal(err)
	}
	metadataKey, err := layout.MetadataKey(path)
	if err != nil {
		t.Fatal(err)
	}
	vouch := func() error {
		var none tenant.SHA256
		got := tenant.SHA256(sha256.Sum256(readStored(t, filepath.Join(e.storeDir, filepath.FromSlash(metadataKey)))))
		// No catalog digest: the manifest alone decides.
		cat := seriesCatalog{series: row, hasSeries: true}
		cat.series.SidecarSHA256 = tenant.SHA256{}
		return e.p.metadataVouch(e.ctx, e.storage, manifestKey, cat, &none)(got)
	}
	if err := vouch(); err != nil {
		t.Fatalf("the series' own sealed pair is refused: %v", err)
	}
	swapInAnotherPatient(t, e, src)
	if err := vouch(); !errors.Is(err, record.ErrMetadataUnvouched) {
		t.Errorf("another series' sealed pair at the series' place gives %v, want %v", err, record.ErrMetadataUnvouched)
	}
}

// TestJoinRefusesAnOlderSealedPairOfTheSeries guards a join against the
// series' own earlier state: a metadata file and the manifest sealed
// beside it, saved before the series took another instance and written
// back after, verify under the tenant's key and list the series' own
// files, but the manifest is not the one the catalog records, so the
// result is held (join_refused, no_identity) rather than given the
// study's values as they were. The second instance sorts first in the
// metadata file and carries another accession number, so the older first
// line names a value the series no longer holds.
func TestJoinRefusesAnOlderSealedPairOfTheSeries(t *testing.T) {
	opts := joinOptions()
	opts.keys = testkit.InstallationKeys(t)
	e := newEnv(t, opts)
	src := archiveSource(t, e)
	meta := metadataPath(t, e, src.study)
	older := map[string][]byte{}
	for _, name := range []string{layout.MetadataName, layout.ManifestName} {
		older[name] = readStored(t, filepath.Join(filepath.Dir(meta), name))
	}
	var second string
	for i := 1; second == ""; i++ {
		if u := "2.25.7700" + strconv.Itoa(i); remapped(u) < src.instance {
			second = u
		}
	}
	e.sendBytes(rewrite(t, corpus(t, studyFiles[0]), "", func(ds *dataset.Dataset) {
		setText(t, ds, tagSOPInstanceUID, dataelem.UI, second)
		setText(t, ds, tagAccession, dataelem.SH, "NEWER-ACC")
	}), Received)
	e.settle(2)
	if b := readStored(t, meta); !bytes.Contains(b, []byte(remapped(second))) || bytes.Equal(b, older[layout.MetadataName]) {
		t.Fatal("the second instance did not reach the series' metadata file")
	}
	for name, b := range older {
		writeStored(t, filepath.Join(filepath.Dir(meta), name), b)
	}
	e.setJoin(true, tenant.JoinUnknownRefuse)
	e.sendBytes(resultOf(t, src, nil), Received)
	e.settle(3)
	var causes []string
	for _, q := range e.held() {
		if q.Reason == tenant.QuarantineJoinRefused {
			causes = append(causes, q.Details["cause"])
		}
	}
	if len(causes) != 1 || causes[0] != tenant.JoinRefusedNoIdentity {
		t.Errorf("join_refused holds with causes %v, want one %q", causes, tenant.JoinRefusedNoIdentity)
	}
	if got, ok := e.archivedFiles()[remapped(resultInstance)]; ok {
		t.Errorf("a result was joined from the series' older sealed pair, with Accession Number %q", textOf(got.ds, tagAccession))
	}
}

// TestJoinTakesAStudyWhosePatientIDIsHashed guards a join at a receiver
// whose profile hashes the Patient ID, under the tenant's keys: the
// archived Patient ID is then a keyed hash rather than the patient's
// label, and the result still joins, given the archive's own value.
func TestJoinTakesAStudyWhosePatientIDIsHashed(t *testing.T) {
	opts := joinOptions()
	opts.deid.doc.Rules = append(opts.deid.doc.Rules, &v1.ProfileRule{Name: "hash-patient-id",
		Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "PatientID"}}, Action: hashAction})
	opts.keys = testkit.InstallationKeys(t)
	e := newEnv(t, opts)
	src := archiveSource(t, e)
	e.setJoin(true, tenant.JoinUnknownRefuse)
	e.sendBytes(resultOf(t, src, nil), Received)
	e.settle(2)
	got, ok := e.archivedFiles()[remapped(resultInstance)]
	if !ok {
		t.Fatalf("the result is not archived; held %v", e.held())
	}
	if want := textOf(src.ds, tagPatientID); want == "" || textOf(got.ds, tagPatientID) != want {
		t.Errorf("the result's Patient ID is %q, want the archive's %q", textOf(got.ds, tagPatientID), want)
	}
}

// changeAccession replaces the source's accession number in its series'
// metadata file, keeping the line well formed, as an edit made on the
// storage would.
func changeAccession(t *testing.T, e *env, src archivedSource) {
	t.Helper()
	was := textOf(src.ds, tagAccession)
	if was == "" {
		t.Fatal("the source keeps no accession number to change")
	}
	p := metadataPath(t, e, src.study)
	b := readStored(t, p)
	old, changed := []byte(`"`+was+`"`), []byte(`"`+strings.Repeat("X", len(was))+`"`)
	if !bytes.Contains(b, old) {
		t.Fatalf("the metadata file holds no %s", old)
	}
	writeStored(t, p, bytes.Replace(b, old, changed, 1))
}

// swapInAnotherPatient archives a study of another patient, then copies
// its series' sealed metadata file and manifest over those of the
// source's series, as one with write access to the storage could: the pair
// is sealed for the tenant, so its seal verifies.
func swapInAnotherPatient(t *testing.T, e *env, src archivedSource) {
	t.Helper()
	other := "2.25.4242424242424242"
	e.sendBytes(rewrite(t, corpus(t, studyFiles[0]), "", func(ds *dataset.Dataset) {
		setText(t, ds, tagPatientName, dataelem.PN, "Other^Patient")
		setText(t, ds, tagPatientID, dataelem.LO, "OTHER-0002")
		setText(t, ds, tagStudyUID, dataelem.UI, other+".1")
		setText(t, ds, tagSeriesUID, dataelem.UI, other+".2")
		setText(t, ds, tagSOPInstanceUID, dataelem.UI, other+".3")
	}), Received)
	e.settle(2)
	var from string
	for _, p := range metadataPaths(t, e) {
		if !bytes.Contains(readStored(t, p), []byte(src.study)) {
			from = p
		}
	}
	to := metadataPath(t, e, src.study)
	if from == "" || from == to {
		t.Fatal("the other patient's series has no metadata file of its own")
	}
	for _, name := range []string{layout.MetadataName, layout.ManifestName} {
		writeStored(t, filepath.Join(filepath.Dir(to), name), readStored(t, filepath.Join(filepath.Dir(from), name)))
	}
}

// setText sets the top-level element of tag tg of ds to v.
func setText(t *testing.T, ds *dataset.Dataset, tg tag.Tag, vr dataelem.VR, v string) {
	t.Helper()
	ds.Remove(tg)
	if err := ds.Add(dataelem.NewDataElement(tg, vr, []byte(v))); err != nil {
		t.Fatal(err)
	}
}

// metadataPaths returns every series metadata file on the env's storage.
func metadataPaths(t *testing.T, e *env) []string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(e.storeDir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == layout.MetadataName {
			paths = append(paths, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

// metadataPath returns the one metadata file on the env's storage whose
// lines name the study of studyUID.
func metadataPath(t *testing.T, e *env, studyUID string) string {
	t.Helper()
	var found []string
	for _, p := range metadataPaths(t, e) {
		if bytes.Contains(readStored(t, p), []byte(studyUID)) {
			found = append(found, p)
		}
	}
	if len(found) != 1 {
		t.Fatalf("metadata files of study %s: %v, want one", studyUID, found)
	}
	return found[0]
}

// readStored returns the bytes of a file under the test's storage.
func readStored(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p) // #nosec G304 -- a path under the test's own temporary storage, which only the test writes.
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// writeStored replaces a file under the test's storage with b.
func writeStored(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.WriteFile(p, b, 0o600); err != nil { // #nosec G703 -- a path under the test's own temporary storage, which only the test writes.
		t.Fatal(err)
	}
}
