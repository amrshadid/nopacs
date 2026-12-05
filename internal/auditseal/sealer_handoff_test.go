// SPDX-License-Identifier: Apache-2.0

package auditseal

import (
	"context"
	"encoding/base64"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestHandOffSealsTheLogAndHoldsThePasses guards the seal before an export:
// HandOff seals the tenant's whole log at once and moves the master's
// anchor to its last checkpoint; until resumed, a pass seals every other
// log but leaves that one alone, so no checkpoint is made between the
// export's check and its snapshot; once resumed (twice, which is
// harmless), the next pass seals it again.
func TestHandOffSealsTheLogAndHoldsThePasses(t *testing.T) {
	b := sqliteBackend(t)
	keys := keyFile(t, 1)
	s := b.sealer(t, signerOf(t, keys, 1), &clock{t: t0.Add(time.Hour)}, 0)
	lab := b.tenants["lab"]
	write(t, lab, 7, time.Minute)
	resume, err := s.HandOff(context.Background(), TenantLog{ID: b.ids["lab"], Name: "lab"}, lab)
	if err != nil {
		t.Fatal(err)
	}
	if got := seqsOf(t, lab); len(got) != 7 {
		t.Fatalf("the hand-off sealed %d entries, want 7", len(got))
	}
	last := latestOf(t, lab)
	anchors, err := b.master.AuditAnchors(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	anchored := false
	for _, a := range anchors {
		anchored = anchored || (a.Log == b.ids["lab"] && a.To == last.To && a.Digest == last.Digest)
	}
	if !anchored {
		t.Fatalf("the master's anchors %+v do not hold the log's last checkpoint %d", anchors, last.To)
	}

	write(t, lab, 2, 2*time.Minute)
	write(t, b.tenants["clinic"], 3, 2*time.Minute)
	s.Pass(context.Background())
	if got := seqsOf(t, lab); len(got) != 7 {
		t.Fatalf("a pass during the hand-off sealed the handed-off log to %d entries, want 7", len(got))
	}
	if got := seqsOf(t, b.tenants["clinic"]); len(got) != 3 {
		t.Fatalf("a pass during the hand-off sealed %d of another log's entries, want 3", len(got))
	}
	resume()
	resume()
	s.Pass(context.Background())
	if got := seqsOf(t, lab); len(got) != 9 {
		t.Fatalf("the pass after the hand-off sealed the log to %d entries, want 9", len(got))
	}
}

// TestAnEntryDatedAfterItsCheckpointIsFlagged guards the order of time in a
// sealed log: an entry is written before the pass that seals it, so one
// dated after its checkpoint (past a few minutes of clock skew) was put
// there by hand, as by someone who rewrote the log and sealed it again; it
// is OutOfLine at its seq. An entry within the skew is not.
func TestAnEntryDatedAfterItsCheckpointIsFlagged(t *testing.T) {
	b := sqliteBackend(t)
	keys := keyFile(t, 1)
	pub, err := PublicKeys(keys, testInstallation)
	if err != nil {
		t.Fatal(err)
	}
	s := b.sealer(t, signerOf(t, keys, 1), &clock{t: t0.Add(time.Hour)}, 0)
	lab := b.tenants["lab"]
	write(t, lab, 3, 0)
	write(t, lab, 1, time.Hour+EntryClockSkew/2) // within the skew
	write(t, lab, 1, time.Hour+2*EntryClockSkew) // after the checkpoint
	s.Pass(context.Background())
	r, err := b.verifyAll(t, b.ids["lab"], pub, t0.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if r.Intact || len(r.Problems) != 1 || r.Problems[0].Kind != OutOfLine || r.Problems[0].Seq != 5 {
		t.Fatalf("a log with an entry dated after its checkpoint: intact %v, problems %+v; want one OutOfLine at seq 5", r.Intact, r.Problems)
	}
}

// TestHandOffFingerprintIsTheNewestKey guards the key an import holds an
// export to: the newest key the header lists, which signs the export's
// statement over that list, and the one `nopacs audit public-key` writes on
// the exporting installation, so the fingerprint an operator learns there
// is the one checked; an older key that signed the last checkpoint is
// vouched for by the signed list. A header whose last checkpoint names a
// version newer than every key it lists is refused.
func TestHandOffFingerprintIsTheNewestKey(t *testing.T) {
	older := signerOf(t, keyFile(t, 1), 1)
	newest := signerOf(t, keyFile(t, 1), 1)
	h := HandOff{Keys: []HandOffKey{
		{Version: 1, Key: base64.StdEncoding.EncodeToString(older.Public())},
		{Version: 2, Key: base64.StdEncoding.EncodeToString(newest.Public())},
	}, Last: &HandOffCheckpoint{KeyVersion: 1}}
	got, err := h.Fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := KeyFingerprint(newest.Public()); got != want {
		t.Fatalf("the fingerprint names key %s, not the newest %s", got, want)
	}
	h.Last = &HandOffCheckpoint{KeyVersion: 3}
	if _, err := h.Fingerprint(); fault.KindOf(err) != fault.Invalid {
		t.Fatalf("a last checkpoint of a version the header lists no key for: %v", err)
	}
}
