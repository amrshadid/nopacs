// SPDX-License-Identifier: Apache-2.0

package tenant

import "testing"

// TestScrubFindingKinds guards what each kind of scrub finding does: every
// kind is valid and has its tally; only a missing or damaged object marks
// its instance; a repair mends every kind but an orphan and a correction
// record that does not verify, which no copy is trusted to put back; and a
// kind not in the list is refused.
func TestScrubFindingKinds(t *testing.T) {
	marks := map[ScrubFindingKind]bool{FindingMissing: true, FindingDamaged: true}
	unmendable := map[ScrubFindingKind]bool{FindingOrphan: true, FindingRecordUnauthenticated: true}
	seen := map[ScrubFindingKind]bool{}
	for _, k := range ScrubFindingKinds() {
		seen[k] = true
		if !k.Valid() || ScrubTally(k) != "finding|"+string(k) {
			t.Errorf("%s: valid %v, tally %q", k, k.Valid(), ScrubTally(k))
		}
		if k.Marks() != marks[k] {
			t.Errorf("%s marks its instance: %v, want %v", k, k.Marks(), marks[k])
		}
		if k.Mendable() == unmendable[k] {
			t.Errorf("%s mendable: %v, want %v", k, k.Mendable(), !unmendable[k])
		}
	}
	if !seen[FindingRecordUnauthenticated] || FindingRecordUnauthenticated != "record_unauthenticated" {
		t.Error("record_unauthenticated is not a kind of finding")
	}
	if k := ScrubFindingKind("other"); k.Valid() || k.Mendable() || k.Marks() {
		t.Error("a kind not in the list is taken")
	}
}
