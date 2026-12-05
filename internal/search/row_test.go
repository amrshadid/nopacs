// SPDX-License-Identifier: Apache-2.0

package search

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/amrshadid/go-dicom/config"
)

// TestExtractJSONLogsNothingForRetiredAttributes guards a rebuild's read of
// a series' metadata: a header holding a retired attribute (Image Position,
// 0020,0030, of older files) beside the table's own gives the row of the
// table's attributes, and nothing reaches the DICOM library's process-wide
// logger, which a restore of many such series filled with one warning for
// each.
func TestExtractJSONLogsNothingForRetiredAttributes(t *testing.T) {
	var logged bytes.Buffer
	was := config.GetLogger()
	config.SetLogger(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { config.SetLogger(was) })
	js := []byte(`{"00200030":{"vr":"DS","Value":[1,2,3]},"00080060":{"vr":"CS","Value":["CT"]},"00200011":{"vr":"IS","Value":[7]}}`)
	r := ExtractJSON(js, "1.2.3")
	if logged.Len() != 0 {
		t.Errorf("the DICOM library logged: %s", logged.String())
	}
	if c, _ := r.Cell("Modality"); len(c.Texts) != 1 || c.Texts[0] != "CT" {
		t.Errorf("Modality cell %+v, want CT", c)
	}
	if c, _ := r.Cell("SeriesNumber"); c.Number == nil || *c.Number != 7 {
		t.Errorf("SeriesNumber cell %+v, want 7", c)
	}
	if r.Source != "1.2.3" {
		t.Errorf("source %q", r.Source)
	}
	if e := ExtractJSON([]byte("not json"), "1.2.3"); e.Source != "1.2.3" || len(e.Cells) != len(attributes) {
		t.Errorf("a header that does not read gives %+v, want an empty row from its source", e)
	}
}
