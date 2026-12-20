// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestAddImportReceiverOffersTheDicomdirLayout guards the layout choice of a
// new import receiver: dicomdir is offered beside plain and pattern, taking
// neither a pattern nor a unit depth, and reaches the receiver as the
// contract's DICOMDIR layout. Without it a root holding a DICOM file-set
// could only be read by a person on the command line.
func TestAddImportReceiverOffersTheDicomdirLayout(t *testing.T) {
	rf := &receiverFlow{tenant: "lab1", set: choiceSet{storages: []string{"main"}, importRoots: []string{"discs"}}}
	f := formScreen{fields: rf.addFields("disc-import", kindImport)}
	for label, word := range map[string]string{lblStorage: "main", lblDeid: asReceivedChoice} {
		fld := &f.fields[f.index(label)]
		fld.choices, fld.sel = []string{word}, 0
	}
	layout := &f.fields[f.index(lblLayout)]
	got := -1
	for i, w := range layout.choices {
		if w == "dicomdir" {
			got = i
		}
	}
	if got < 0 {
		t.Fatalf("the layouts offered are %v, with no dicomdir", layout.choices)
	}
	layout.sel = got
	rc, err := receiverFromAddForm(f, "disc-import", kindImport)
	if err != nil {
		t.Fatal(err)
	}
	im := rc.GetImporter()
	if im.GetLayout() != v1.ImportLayout_IMPORT_LAYOUT_DICOMDIR || im.GetRoot() != "discs" || im.GetPathPattern() != "" || im.GetUnitDepth() != 0 {
		t.Errorf("the import receiver is %v", im)
	}
}
