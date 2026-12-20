// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"hash/crc32"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/manifest"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestArchivedInstanceKeepsTheCRC32OfItsStoredBytes guards the CRC-32 the
// archive step records in the pass that reads each object back: the
// catalog's value for every instance of a corpus study equals the CRC-32
// (ISO 3309, as ZIP records it) of the bytes read from the storage, which
// are the bytes sent.
func TestArchivedInstanceKeepsTheCRC32OfItsStoredBytes(t *testing.T) {
	e := newEnv(t, envOptions{})
	e.send(studyFiles...)
	rs := e.settle(1)
	if len(rs) != 1 || !done(rs[0]) {
		t.Fatalf("receptions %+v", rs)
	}
	r := rs[0]
	seriesList, _, err := e.store.ReceptionSeries(e.ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, sc := range seriesList {
		path := label.Path{Patient: r.PatientLabel, Study: r.StudyLabel, Series: sc.Label}
		mk, _ := layout.ManifestKey(path)
		m, err := manifest.Decode(bytes.NewReader(readObject(t, e.storage, mk)))
		if err != nil {
			t.Fatal(err)
		}
		uids := make([]string, len(m.Files))
		for i, f := range m.Files {
			uids[i] = f.SOPInstanceUID
		}
		got, err := e.store.InstanceChecksums(e.ctx, uids)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range m.Files {
			want := crc32.ChecksumIEEE(readObject(t, e.storage, f.Key))
			c := got[f.SOPInstanceUID]
			if c.CRC32 != tenant.KnownCRC32(want) {
				t.Errorf("instance %s: the catalog holds CRC-32 %+v, its stored bytes have %d", f.SOPInstanceUID, c.CRC32, want)
			}
			t.Logf("%s crc32=%d", f.SOPInstanceUID, want)
			checked++
		}
	}
	if checked != len(studyFiles) {
		t.Fatalf("%d instances checked, want %d", checked, len(studyFiles))
	}
}
