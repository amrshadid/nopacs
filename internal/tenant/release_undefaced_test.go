// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestReleaseUndefacedOnlyOfAFileDefacingHolds guards the rule that a
// release archives a file undefaced only when defacing holds it: a file held
// for another reason is refused as a precondition, one held deface_failed is
// let through.
func TestReleaseUndefacedOnlyOfAFileDefacingHolds(t *testing.T) {
	rel := Release{ID: "q", Mode: ReleaseAsIs, Undefaced: true}
	for _, c := range []struct {
		reason QuarantineReason
		ok     bool
	}{
		{QuarantineDefaceFailed, true},
		{QuarantineDeidFailed, false},
	} {
		q := receivableHeld(c.reason)
		err := ReleaseAllowed(q, rel, false)
		if c.ok && err != nil {
			t.Fatalf("a release undefaced of a file held %s is refused: %v", c.reason, err)
		}
		if !c.ok && (fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "deface_failed")) {
			t.Fatalf("a release undefaced of a file held %s: %v, want a precondition naming deface_failed", c.reason, err)
		}
	}
}

// receivableHeld is a held record, received as it came, held for reason,
// that a release through a receiver archiving as received puts into a
// reception.
func receivableHeld(reason QuarantineReason) QuarantinedFile {
	return QuarantinedFile{ID: "q", State: QuarantineHeld, Reason: reason, ContentKept: true, SHA256: SHA256{1}, Incoming: "q/q",
		SOPInstanceUID: "1.2.3", StudyUID: "1.2", SeriesUID: "1.2.4", SOPClassUID: "1.2.840.10008.5.1.4.1.1.4",
		TransferSyntaxUID: "1.2.840.10008.1.2.1"}
}

// TestReleaseUndefacedOnlyWhileHeldAndJoining guards the two other refusals
// of a release undefaced: through a receiver where the file would land
// again (held at one that archives as received, released through one that
// de-identifies), and repeated on a file already released but not
// undefaced; a repeat of a release undefaced that was made is allowed.
func TestReleaseUndefacedOnlyWhileHeldAndJoining(t *testing.T) {
	q := receivableHeld(QuarantineDefaceFailed)
	rel := Release{ID: "q", Mode: ReleaseAsIs, Undefaced: true}
	if err := ReleaseAllowed(q, rel, true); fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "land again") {
		t.Fatalf("a release undefaced where the file lands again: %v", err)
	}
	if err := RepeatAllowed(rel, false); fault.KindOf(err) != fault.Precondition {
		t.Fatalf("a repeat asking undefaced of a file not released so: %v", err)
	}
	if err := RepeatAllowed(rel, true); err != nil {
		t.Fatalf("a repeat of a release undefaced that was made: %v", err)
	}
	if err := RepeatAllowed(Release{ID: "q", Mode: ReleaseAsIs}, false); err != nil {
		t.Fatalf("a plain repeat: %v", err)
	}
}

// TestReceptionRouteBoundsItsReleasedUndefaced guards the bound and the
// form of the files a reception keeps released undefaced: keys of a UID and
// a checksum within MaxReleasedUndefaced are valid; a list past it, a UID
// alone, a key whose UID is not one or whose checksum is not 64 hex digits
// is not.
func TestReceptionRouteBoundsItsReleasedUndefaced(t *testing.T) {
	key := UndefacedKey("1.2.3.4", SHA256{1})
	ok := ReceptionRoute{ReleasedUndefaced: []string{key}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("a route with one released file: %v", err)
	}
	if ok.IsZero() {
		t.Fatal("a route with a released file reads as zero")
	}
	for _, k := range []string{"1.2.3.4", "not a uid/" + SHA256{1}.String(), "1.2.3.4/abc", "1.2.3.4/"} {
		if (ReceptionRoute{ReleasedUndefaced: []string{k}}).Validate() == nil {
			t.Fatalf("a route keeps the entry %q", k)
		}
	}
	many := make([]string, MaxReleasedUndefaced+1)
	for i := range many {
		many[i] = key
	}
	if (ReceptionRoute{ReleasedUndefaced: many}).Validate() == nil {
		t.Fatalf("a route keeps %d released files, past the bound", len(many))
	}
}
