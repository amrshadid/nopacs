// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestLookupImportIsCountedBeforeItIsStored guards the import of lookup
// codes: the table is picked or a new name typed, the file is read only when
// asked, a plan with the count comes before anything is sent, the plan and
// the answer never show a value or a code of the file, and the codes go in
// one request that carries every entry.
func TestLookupImportIsCountedBeforeItIsStored(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, deidSetup)
		r.key("enter", "enter", "L")
		r.expect("Lookup tables of t000", "no lookup table yet")
		file := filepath.Join(t.TempDir(), "codes.csv")
		if err := os.WriteFile(file, []byte("value,code\nSECRET-PATIENT-1,AA1\nSECRET-PATIENT-2,AA2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		r.key("a")
		r.expect("Add codes to a lookup table of t000")
		r.focus(lblLookupTable)
		r.key("enter")
		r.typeText("subjects")
		r.key("enter")
		r.put(lblLookupFile, file)
		r.key("enter")
		r.expect("Add 2 codes to subjects", "counted by this program")
		r.refuseEverywhere("SECRET-PATIENT-1", "AA1")
		if r.calls("ImportLookupCodes") != 0 {
			t.Fatal("codes were sent before they were confirmed")
		}
		r.key("s")
		r.expect("table subjects: 2 added", "Lookup tables of t000")
		r.refuseEverywhere("SECRET-PATIENT-1", "AA2")
		imports := r.fake.ImportRequests()
		if len(imports) != 1 || imports[0].GetTable() != "subjects" || len(imports[0].GetEntries()) != 2 || imports[0].GetEntries()[0].GetValue() != "SECRET-PATIENT-1" {
			t.Fatalf("the import sent: %v", imports)
		}
		r.expect("subjects", "2")
	})
}

// TestLookupImportRefusesAFileThatIsNotCodes guards the file read: a file with
// one column is refused naming its line and never its value, and nothing is
// sent.
func TestLookupImportRefusesAFileThatIsNotCodes(t *testing.T) {
	r := newRig(t, 120, 40, deidSetup)
	r.key("enter", "enter", "L", "a")
	file := filepath.Join(t.TempDir(), "bad.csv")
	if err := os.WriteFile(file, []byte("SECRET-ONLY-ONE-COLUMN\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.focus(lblLookupTable)
	r.key("enter")
	r.typeText("subjects")
	r.key("enter")
	r.put(lblLookupFile, file)
	r.key("enter")
	r.expect("line 1")
	r.refuseEverywhere("SECRET-ONLY-ONE-COLUMN")
	if r.calls("ImportLookupCodes") != 0 {
		t.Fatal("a bad file was sent")
	}
}

// codeSetup is tenant t000 with the answer a code lookup gives.
func codeSetup(f *fakeserver.Server) {
	deidSetup(f)
	f.SetCodeAnswer(&v1.CodeResponse{Attribute: "PatientID", Code: "CODE-77",
		Patients: []*v1.PatientLabelCode{{Receiver: "scanner1", PatientLabel: "pat-77", Held: true}},
		Lookups:  []*v1.LookupTableCode{{Table: "subjects", Code: "AA77"}}})
}

// TestDeidCodeValueIsMaskedAndGoneAfterTheAnswer guards the code lookup: the
// value is typed into a field drawn as stars, is sent once as typed, and the
// answer replaces the form, so no screen of the stack holds the value; the
// answer shows the code and the patient labels.
func TestDeidCodeValueIsMaskedAndGoneAfterTheAnswer(t *testing.T) {
	r := newRig(t, 120, 40, codeSetup)
	r.key("enter", "enter", "K")
	r.expect("Find the codes of a value in t000", "PatientID")
	r.focus(lblCodeValue)
	r.typeText("ORIGINAL-ID-77")
	r.refuseEverywhere("ORIGINAL-ID-77")
	r.key("enter", "enter", "enter")
	r.expect("Codes of the value", "CODE-77", "pat-77", "the catalog holds it", "subjects: AA77")
	r.refuseEverywhere("ORIGINAL-ID-77")
	reqs := r.fake.CodeRequests()
	if len(reqs) != 1 || reqs[0].GetValue() != "ORIGINAL-ID-77" || reqs[0].GetAttribute() != "PatientID" {
		t.Fatalf("the code requests: %v", reqs)
	}
	for i, s := range r.m.stack {
		if _, form := s.(formScreen); form && strings.Contains(r.m.commandOf(s), "ORIGINAL") {
			t.Fatalf("screen %d of the stack still holds the value", i)
		}
	}
}

// TestDeidCodeIsAnAdminsAndNeverAMaskedKeys guards who is offered the lookup
// of a value's codes: an admin of the tenant, not an operator and not a masked
// key.
func TestDeidCodeIsAnAdminsAndNeverAMaskedKeys(t *testing.T) {
	r := openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_OPERATOR}}, codeSetup)
	helpOf(r, "Tenant t000")
	if helpNamesPlace(r, "codes") {
		t.Errorf("an operator is offered the codes place:\n%s", r.screen())
	}
	r = openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_ADMIN}}, codeSetup)
	helpOf(r, "Tenant t000")
	if !helpNamesPlace(r, "codes") {
		t.Errorf("an admin is not offered the codes place:\n%s", r.screen())
	}
	r = openKeyTenant(t, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(codeSetup))
	helpOf(r, "Tenant t000")
	if helpNamesPlace(r, "codes") {
		t.Errorf("a masked key is offered the codes place:\n%s", r.screen())
	}
}

// helpNamesPlace says whether the help screen of a tenant lists the place with
// the words, as a line that starts with them.
func helpNamesPlace(r *rig, words string) bool {
	for _, l := range r.lines() {
		if strings.HasPrefix(strings.TrimSpace(l), words+" ") {
			return true
		}
	}
	return false
}
