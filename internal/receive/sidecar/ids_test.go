// SPDX-License-Identifier: Apache-2.0

package sidecar

import (
	"bytes"
	"errors"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestHeaderKeepsTheIDs guards the ids a version 3 header holds: written
// after the series UID and read back as written, so a rebuild gives every
// row its id again; a header without them still reads (its rows are given
// new ones); and a header that holds some levels' ids and not others, or an
// id of another level, is refused as not of the format.
func TestHeaderKeepsTheIDs(t *testing.T) {
	ids := tenant.CatalogIDs{Patient: tenant.NewPatientID(), Study: tenant.NewStudyID(), Series: tenant.NewSeriesID()}
	h := head()
	h.IDs = IDsOf(ids)
	var buf bytes.Buffer
	w := NewWriterV3(&buf, h)
	if err := w.Add(v3inst(t, "1.2.3.4", false)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(buf.Bytes(), []byte(`"series_uid":"1.2.826.0.1.2","ids":{"patient":"`+ids.Patient+`","study":"`+ids.Study+`","series":"`+ids.Series+`"}`)) {
		t.Fatalf("the header does not hold the ids after the series UID:\n%s", buf.Bytes())
	}
	r := NewReader(&buf)
	if _, _, err := r.Next(); err != nil {
		t.Fatal(err)
	}
	if got := r.Series().IDs.Tenant(); got != ids {
		t.Errorf("the header reads back the ids %+v, want %+v", got, ids)
	}
	if IDsOf(tenant.CatalogIDs{Patient: ids.Patient}) != nil {
		t.Error("IDsOf of one level gives a header ids")
	}
	for name, bad := range map[string]*IDs{
		"a missing series id":     {Patient: ids.Patient, Study: ids.Study},
		"ids at the wrong levels": {Patient: ids.Study, Study: ids.Patient, Series: ids.Series},
	} {
		h := head()
		h.IDs = bad
		if err := h.Validate(); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: %v, want ErrFormat", name, err)
		}
	}
	if err := head().Validate(); err != nil {
		t.Errorf("a header without ids: %v", err)
	}
}
