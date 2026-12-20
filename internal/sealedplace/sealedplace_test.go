// SPDX-License-Identifier: Apache-2.0

package sealedplace_test

import (
	"slices"
	"testing"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/sealedplace"
)

// TestEveryKindHasAContextAndAColumn guards the two lists a kind needs
// against each other: where the drivers read it, and what it is sealed
// under.
func TestEveryKindHasAContextAndAColumn(t *testing.T) {
	var columns []master.SealedKind
	for _, c := range slices.Concat(sqlkit.MasterSealed, sqlkit.TenantSealed) {
		columns = append(columns, c.Kind)
		row := slices.Repeat([]string{"1"}, len(c.Row))
		if context, err := sealedplace.Context("t1", c.Kind, row); err != nil || context == "" {
			t.Errorf("%s in %s.%s has no context of a row of %d names (%v)", c.Kind, c.Table, c.Column, len(c.Row), err)
		}
	}
	for _, kind := range sealedplace.Kinds() {
		if !slices.Contains(columns, kind) {
			t.Errorf("the kind %s is read from no column", kind)
		}
	}
	if _, err := sealedplace.Context("t1", "no-such-place", []string{"1"}); err == nil {
		t.Error("a place nobody listed has a context")
	}
}
