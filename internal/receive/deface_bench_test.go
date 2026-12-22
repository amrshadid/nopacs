// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// BenchmarkQuietGather measures what defacing adds to each quiet step of a
// reception (gatherDefaceParts): the read of the files its receiver holds
// deface_failed for its study, and, when there are some, the read of its
// own 200 files' series. With none held anywhere; with 1,000 held for other
// studies, which the filter by study leaves out; and with 50 held for other
// series of its own study, which are read and none taken. On SQLite always,
// on Postgres when its service is named.
func BenchmarkQuietGather(b *testing.B) {
	for _, be := range backends[:2] {
		for _, c := range []struct {
			name        string
			other, same int
		}{
			{"none-held", 0, 0},
			{"1000-held-other-studies", 1000, 0},
			{"50-held-same-study", 0, 50},
		} {
			b.Run(be.name+"/"+c.name, func(b *testing.B) {
				opts := be.opts(b)
				opts.manual, opts.deface = true, tenant.DefaceRequired
				e := newEnv(b, opts)
				b.Cleanup(func() { _ = e.p.area.Close() })
				r := gatherRig(b, e, c.other, c.same)
				b.ResetTimer()
				for range b.N {
					n, err := e.p.gatherDefaceParts(e.ctx, r)
					if err != nil || n != 0 {
						b.Fatalf("gathered %d: %v", n, err)
					}
				}
			})
		}
	}
}

// gatherRig opens a reception of 200 received files at the env's receiver
// and holds deface_failed other files for other studies and same for other
// series of its study, and returns the reception.
func gatherRig(b *testing.B, e *env, other, same int) tenant.Reception {
	b.Helper()
	base := *e.landChecked(studyFiles[0]).d.received
	rows := make([]tenant.ReceivedFile, 200)
	for i := range rows {
		f := base
		f.SOPInstanceUID = fmt.Sprintf("2.25.4%d", i)
		f.SHA256 = tenant.SHA256(sha256.Sum256([]byte(f.SOPInstanceUID)))
		rows[i] = f
	}
	if _, err := e.store.AddReceivedFiles(e.ctx, rows, e.p.now(), nil); err != nil {
		b.Fatal(err)
	}
	held := func(n int, study, series string) tenant.QuarantinedFile {
		uid := fmt.Sprintf("2.25.5%d", n)
		return tenant.QuarantinedFile{ID: fmt.Sprintf("q%039d", n), Reason: tenant.QuarantineDefaceFailed,
			Details: map[string]string{"cause": tenant.DefaceCauseAwaiting}, Receiver: "dimse",
			Size: 1000, SHA256: tenant.SHA256(sha256.Sum256([]byte(uid))), SOPClassUID: base.SOPClassUID,
			SOPInstanceUID: uid, StudyUID: study, SeriesUID: series, TransferSyntaxUID: base.TransferSyntaxUID,
			Incoming: "q/" + uid, ContentKept: true, Quarantined: e.p.now()}
	}
	var qs []tenant.QuarantinedFile
	for i := range other {
		qs = append(qs, held(i, fmt.Sprintf("2.25.6%d", i), fmt.Sprintf("2.25.7%d", i)))
	}
	for i := range same {
		qs = append(qs, held(other+i, base.StudyUID, fmt.Sprintf("2.25.8%d", i)))
	}
	for start := 0; start < len(qs); start += 500 {
		if _, err := e.store.HoldFiles(e.ctx, qs[start:min(start+500, len(qs))], nil); err != nil {
			b.Fatal(err)
		}
	}
	r, _, err := e.store.Reception(e.ctx, base.ReceptionID)
	if err != nil {
		b.Fatal(err)
	}
	return r
}
