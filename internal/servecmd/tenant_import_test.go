// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/backup"
)

// TestPrintImportNamesEachDroppedSetting guards what a person is told of
// the settings an import dropped: a setting the installation decides with
// the command that sets it here, and one this version does not know as
// such, never as one this installation's admin could set.
func TestPrintImportNamesEachDroppedSetting(t *testing.T) {
	var out strings.Builder
	rep := backup.ImportReport{Tenant: "lab", From: "SRC1", DroppedSettings: []string{"receiver.ports", "future.setting"}}
	if err := printImport(&out, "/data", rep); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"  setting receiver.ports dropped: the tenant's value was installation SRC1's to give; this installation's admin sets it here " +
			"(nopacs setting set receiver.ports VALUE --tenant lab)\n",
		"  setting future.setting dropped: this version does not know it (a later version's, from installation SRC1); " +
			"it takes no effect here and would take effect unseen after an upgrade\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the output lacks %q:\n%s", want, got)
		}
	}
}
