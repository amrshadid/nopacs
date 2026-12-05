// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/importpath"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/fault"
)

// importReceiver returns a valid import receiver with a pattern layout and
// a map, whose naming rule uses the parts both give.
func importReceiver() Receiver {
	return Receiver{Name: "old-import", Type: ReceiverImport, Enabled: true, Storage: "main", QuietPeriod: 5 * time.Second,
		MaxOpenTime: time.Minute, MaxFileBytes: 1 << 20,
		Naming: &naming.Spec{Patient: "{project}_{patient}", Study: "{project}_{study}", Series: "{series}"},
		Import: ImportReceiver{Root: "old", Layout: importpath.Pattern, UnitDepth: 2,
			Pattern: `^(?P<project>[^/]+)/(?P<study>[^/]+)/(?P<series>[^/]+)/[^/]+$`,
			Map: ImportMap{KeyColumns: []string{"project", "label"}, ValueColumn: "subject_label", KeyParts: []string{"project", "study"},
				Gives: "patient"}}}
}

// TestAnImportReceiverIsCheckedWithTheParts guards an import receiver's
// rules: it is valid with a naming rule over the parts its layout and map
// give; a rule using a part neither gives, a map keyed by a part the layout
// lacks or giving one it has, a configuration of another type, a plain
// layout with a pattern, and a receiver of another type with an import
// configuration are refused, each with its kind.
func TestAnImportReceiverIsCheckedWithTheParts(t *testing.T) {
	if err := importReceiver().Validate(); err != nil {
		t.Fatalf("a valid import receiver was refused: %v", err)
	}
	if got := importReceiver().GivenParts(); !slices.Equal(got, []string{"project", "study", "series", "patient"}) {
		t.Errorf("given parts %v", got)
	}
	plain := importReceiver()
	plain.Import = ImportReceiver{Root: "old", Layout: importpath.Plain, UnitDepth: 1}
	plain.Naming = nil
	if err := plain.Validate(); err != nil {
		t.Errorf("a plain import receiver of unit depth 1 was refused: %v", err)
	}
	for _, c := range []struct {
		name   string
		change func(*Receiver)
		kind   fault.Kind
	}{
		{"a part nothing gives", func(r *Receiver) { r.Naming.Series = "{visit}" }, fault.Invalid},
		{"a map keyed by a part the layout lacks", func(r *Receiver) { r.Import.Map.KeyParts = []string{"project", "visit"} }, fault.Precondition},
		{"a map giving a part the layout gives", func(r *Receiver) { r.Import.Map.Gives = "series"; r.Naming.Patient = "{project}" }, fault.Precondition},
		{"a dimse configuration", func(r *Receiver) { r.DIMSE.Port = 104 }, fault.Invalid},
		{"no root", func(r *Receiver) { r.Import.Root = "" }, fault.Invalid},
		{"a plain layout with a pattern", func(r *Receiver) { r.Import.Layout = importpath.Plain }, fault.Invalid},
		{"a unit depth past the bound", func(r *Receiver) { r.Import.UnitDepth = 17 }, fault.Invalid},
		{"a map file breaking the path rule", func(r *Receiver) { r.Import.MapFile = "../map.csv" }, fault.Invalid},
		{"a dimse receiver with an import configuration", func(r *Receiver) {
			r.Type, r.Naming = ReceiverDIMSE, nil
			r.DIMSE = DIMSEReceiver{Port: 104, AETitle: "ARCHIVE", AnyCaller: true}
		}, fault.Invalid},
	} {
		r := importReceiver()
		n := *r.Naming
		r.Naming = &n
		c.change(&r)
		if err := r.Validate(); fault.KindOf(err) != c.kind {
			t.Errorf("%s: %v, want %v", c.name, err, c.kind)
		}
	}
	stored := importReceiver()
	change := Receiver{Import: stored.Import}
	change.Import.Root = "new"
	out, err := ApplyReceiver(stored, change, []ReceiverField{FieldImporter})
	if err != nil || out.Import.Root != "new" {
		t.Errorf("a change of the importer: %v, root %q", err, out.Import.Root)
	}
	dimse := Receiver{Name: "d", Type: ReceiverDIMSE, Enabled: true, Storage: "main", QuietPeriod: 5 * time.Second,
		MaxOpenTime: time.Minute, MaxFileBytes: 1 << 20, DIMSE: DIMSEReceiver{Port: 104, AETitle: "ARCHIVE", AnyCaller: true}}
	if _, err := ApplyReceiver(dimse, change, []ReceiverField{FieldImporter}); fault.KindOf(err) != fault.Invalid {
		t.Errorf("a dimse receiver took an importer: %v", err)
	}
}

// TestImportShapeFollowsWhatAFolderAndItsNamesDependOn guards ImportShape: a
// receiver's root, layout, pattern, unit depth, map file, map configuration,
// naming rule and namespace each change it, an unset naming rule is the
// default one, and the settings a retry is meant to mend (a file's size bound,
// the enabled flag) do not.
func TestImportShapeFollowsWhatAFolderAndItsNamesDependOn(t *testing.T) {
	base := Receiver{Import: ImportReceiver{Root: "src", Layout: importpath.Pattern,
		Pattern: `^(?P<a>[^/]+)/.+$`, UnitDepth: 1}}
	rule := naming.DefaultSpec()
	same := base
	same.Naming, same.MaxFileBytes, same.Enabled = &rule, 99, true
	if ImportShape(same) != ImportShape(base) {
		t.Errorf("an explicit default naming rule, a size bound and the enabled flag changed the shape")
	}
	custom := naming.DefaultSpec()
	custom.Series = "{a}"
	for what, change := range map[string]func(*Receiver){
		"root":        func(r *Receiver) { r.Import.Root = "other" },
		"pattern":     func(r *Receiver) { r.Import.Pattern = `^(?P<b>[^/]+)/.+$` },
		"unit depth":  func(r *Receiver) { r.Import.UnitDepth = 2 },
		"map file":    func(r *Receiver) { r.Import.MapFile = "m.csv" },
		"map columns": func(r *Receiver) { r.Import.Map.KeyColumns = []string{"k"} },
		"map value":   func(r *Receiver) { r.Import.Map.ValueColumn = "v" },
		"map parts":   func(r *Receiver) { r.Import.Map.KeyParts = []string{"a"} },
		"map gives":   func(r *Receiver) { r.Import.Map.Gives = "patient" },
		"naming rule": func(r *Receiver) { r.Naming = &custom },
		"namespace":   func(r *Receiver) { r.Namespace = "ns" },
		"layout":      func(r *Receiver) { r.Import.Layout = importpath.Plain },
	} {
		r := base
		change(&r)
		if ImportShape(r) == ImportShape(base) {
			t.Errorf("a change of the %s left the shape as it was", what)
		}
	}
}

// TestANamingFaultIsWordedOnce guards the text of a refused naming rule, the
// receiver's own and a rule set's: the rule's fault is in the message the
// caller is shown, and the error the log writes holds it once, not twice.
func TestANamingFaultIsWordedOnce(t *testing.T) {
	const want = "{visit} is not a named group"
	r := importReceiver()
	n := *r.Naming
	n.Series = "{visit}"
	r.Naming = &n
	err := r.Validate()
	if err == nil || strings.Count(err.Error(), want) != 1 {
		t.Errorf("the receiver's rule refused as %q, want %q once", err, want)
	}
	rs := RuleSet{Receiver: r.Name, Archive: []ArchiveRule{{Name: "all", Storage: "main", Naming: &n}}}
	err = importReceiver().CheckRuleSet(rs)
	if err == nil || strings.Count(err.Error(), want) != 1 {
		t.Errorf("the rule set's rule refused as %q, want %q once", err, want)
	}
}
