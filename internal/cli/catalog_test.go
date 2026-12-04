// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestSeriesOrder guards the order "catalog series" asks for without --order:
// the series of a patient named alone are served by label only, so asking
// for them newest first was refused by the server and the command could not
// list a patient's series as its help says; with a study, or with a filter
// only the newest order serves, the server's default order is kept.
func TestSeriesOrder(t *testing.T) {
	label, unset := v1.CatalogOrder_CATALOG_ORDER_LABEL, v1.CatalogOrder_CATALOG_ORDER_UNSPECIFIED
	for _, c := range []struct {
		name                               string
		patient, study, modality, receiver string
		span                               bool
		want                               v1.CatalogOrder
	}{
		{"every patient", "", "", "", "", false, unset},
		{"a patient alone", "pat-a", "", "", "", false, label},
		{"a study", "pat-a", "stu-1", "", "", false, unset},
		{"a patient and a modality", "pat-a", "", "MR", "", false, unset},
		{"a patient and a receiver", "pat-a", "", "", "scanner1", false, unset},
		{"a patient and a span of time", "pat-a", "", "", "", true, unset},
		{"a modality alone", "", "", "CT", "", false, unset},
	} {
		if got := seriesOrder(c.patient, c.study, c.modality, c.receiver, c.span); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
