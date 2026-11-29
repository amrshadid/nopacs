package rebuild

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/core/record"
)

// TestAddRowsKeepsToTheStorageBeingBuilt guards the corrections read from
// rows when a tenant has two storages: a correction whose scans are all on
// one storage hides and counts there alone, so the other storage's build
// neither hides a scan by it nor warns of it.
func TestAddRowsKeepsToTheStorageBeingBuilt(t *testing.T) {
	c := record.Correction{ID: "01j00000000000000000000001", Kind: record.KindDelete, Level: record.LevelScan, State: record.StateCommitted,
		Scans: []record.Scan{{Subject: "sub-01", Session: "ses-1", Scan: "t1", StudyUID: "1.2.3", SeriesUID: "1.2.3.4"}}}
	rows := []rowHide{{c: c, storages: map[string]bool{"a": true}}}

	other := &hides{scans: map[string]bool{}, instances: map[string]map[string]bool{}}
	if n := other.addRows(rows, "b"); n != 0 || len(other.scans) != 0 {
		t.Fatalf("the other storage applied %d rows and hid %v; want none", n, other.scans)
	}
	own := &hides{scans: map[string]bool{}, instances: map[string]map[string]bool{}}
	if n := own.addRows(rows, "a"); n != 1 || len(own.scans) != 1 {
		t.Fatalf("its own storage applied %d rows and hid %v; want one", n, own.scans)
	}
	// A record already applied on the storage is not applied again.
	own.add(c)
	if n := own.addRows(rows, "a"); n != 0 {
		t.Fatalf("a row whose record was applied was applied again: %d", n)
	}
}
