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
	ids := tenant.CatalogIDs{Subject: tenant.NewSubjectID(), Session: tenant.NewSessionID(), Scan: tenant.NewScanID()}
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
	if !bytes.Contains(buf.Bytes(), []byte(`"series_uid":"1.2.826.0.1.2","ids":{"subject":"`+ids.Subject+`","session":"`+ids.Session+`","scan":"`+ids.Scan+`"}`)) {
		t.Fatalf("the header does not hold the ids after the series UID:\n%s", buf.Bytes())
	}
	r := NewReader(&buf)
	if _, _, err := r.Next(); err != nil {
		t.Fatal(err)
	}
	if got := r.Scan().IDs.Tenant(); got != ids {
		t.Errorf("the header reads back the ids %+v, want %+v", got, ids)
	}
	if IDsOf(tenant.CatalogIDs{Subject: ids.Subject}) != nil {
		t.Error("IDsOf of one level gives a header ids")
	}
	for name, bad := range map[string]*IDs{
		"a missing scan id":       {Subject: ids.Subject, Session: ids.Session},
		"ids at the wrong levels": {Subject: ids.Session, Session: ids.Subject, Scan: ids.Scan},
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
