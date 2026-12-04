// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"slices"
	"testing"
)

// TestWithNoValue guards where a facet lists the rows without a value: in its
// place by its count, before the values of the same count, nowhere when every
// row has one, and the list kept within MaxFacetValues.
func TestWithNoValue(t *testing.T) {
	f := func(v string, n int64) FacetCount { return FacetCount{Value: v, Count: n} }
	base := []FacetCount{f("MR", 5), f("CT", 2), f("PT", 1)}
	for _, c := range []struct {
		missing int64
		want    []FacetCount
	}{
		{0, base},
		{9, []FacetCount{f(NoValue, 9), f("MR", 5), f("CT", 2), f("PT", 1)}},
		{2, []FacetCount{f("MR", 5), f(NoValue, 2), f("CT", 2), f("PT", 1)}},
		{1, []FacetCount{f("MR", 5), f("CT", 2), f(NoValue, 1), f("PT", 1)}},
	} {
		if got := WithNoValue(slices.Clone(base), c.missing); !slices.Equal(got, c.want) {
			t.Errorf("WithNoValue(%d) = %v, want %v", c.missing, got, c.want)
		}
	}
	full := make([]FacetCount, MaxFacetValues)
	for i := range full {
		full[i] = f("v", 10)
	}
	if got := WithNoValue(full, 20); len(got) != MaxFacetValues || got[0] != f(NoValue, 20) {
		t.Errorf("a full facet with more rows without a value is %d long starting %v, want %d starting with them", len(got), got[0], MaxFacetValues)
	}
}
