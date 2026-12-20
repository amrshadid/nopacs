// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"encoding/json"
	"testing"

	"github.com/amrshadid/nopacs/internal/receive/sidecar"
)

// TestALineWithoutItsDatasetHasNoKnownValues guards that a line whose data
// set was omitted for its length is known to say nothing, and is not read as a
// file without attributes: a study moved to a patient whose first file has
// such a header would be given that patient's "missing" Patient ID, and lose
// its own.
func TestALineWithoutItsDatasetHasNoKnownValues(t *testing.T) {
	for what, c := range map[string]struct {
		in    sidecar.Instance
		known bool
		id    string
	}{
		"omitted": {sidecar.Instance{SOPInstanceUID: "1.2.3", DatasetOmitted: true}, false, ""},
		"kept":    {sidecar.Instance{SOPInstanceUID: "1.2.3", Dataset: json.RawMessage(`{"00100020":{"vr":"LO","Value":["PID-1"]}}`)}, true, "PID-1"},
		"empty":   {sidecar.Instance{SOPInstanceUID: "1.2.3", Dataset: json.RawMessage(`{}`)}, true, ""},
	} {
		line, err := json.Marshal(c.in)
		if err != nil {
			t.Fatal(err)
		}
		values, known := datasetValues(line)
		if known != c.known || values["00100020"] != c.id {
			t.Errorf("%s: known %v, Patient ID %q; want %v, %q", what, known, values["00100020"], c.known, c.id)
		}
	}
}
