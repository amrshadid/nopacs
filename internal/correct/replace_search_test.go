// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"testing"

	"github.com/amrshadid/nopacs/internal/driver"
)

// TestAReplaceWritesTheInstanceSearchRowOfItsLine guards the instance
// search row a replace leaves: it is read from the data set of the line the
// replace writes for the new revision, so a corrected file whose Instance
// Number (0020,0013) differs is found under the new number and no longer
// under the old one, and the other instances' rows are left as they were.
func TestAReplaceWritesTheInstanceSearchRowOfItsLine(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles...)
	e := r.engine()
	s := r.seriesWith(2)
	path := pathOf(s)
	held := r.held(path)
	in, other := held[0], held[1]
	file, err := (driver.SQLiteTenants{DataDir: r.dataDir}).Path("lab")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", file+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	number := func(uid string) any {
		t.Helper()
		var n any
		if err := db.QueryRowContext(r.ctx, `SELECT instance_number FROM instance_search WHERE sop_instance_uid = ?`, uid).Scan(&n); err != nil {
			t.Fatalf("the instance row of %s: %v", uid, err)
		}
		return n
	}
	otherBefore := number(other.SOPInstanceUID)
	if number(in.SOPInstanceUID) == float64(99) {
		t.Fatal("the instance is already numbered 99")
	}

	line := r.lineFor(path, in.SOPInstanceUID)
	var ds map[string]json.RawMessage
	if err := json.Unmarshal(line.Dataset, &ds); err != nil {
		t.Fatal(err)
	}
	ds["00200013"] = json.RawMessage(`{"vr":"IS","Value":[99]}`)
	if line.Dataset, err = json.Marshal(ds); err != nil {
		t.Fatal(err)
	}
	old := readKey(t, r.storage, in.Key)
	corrected := append(append([]byte(nil), old...), 0)
	q := r.holdDifferent(s, in, corrected)
	if c, err := e.Replace(r.ctx, ReplaceRequest{Quarantine: q, Storage: "main", Path: path, UID: in.SOPInstanceUID,
		Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(corrected)), nil }, Line: line,
		Reason: "corrected re-send", Audit: r.audit()}); err != nil {
		t.Fatalf("Replace = %v, %v", c.State, err)
	}
	if got := number(in.SOPInstanceUID); got != float64(99) {
		t.Fatalf("the replaced instance's number is %v, want 99", got)
	}
	if got := number(other.SOPInstanceUID); got != otherBefore {
		t.Fatalf("the other instance's number is %v, was %v", got, otherBefore)
	}
}
