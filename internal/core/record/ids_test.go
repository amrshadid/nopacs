// SPDX-License-Identifier: Apache-2.0

package record

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

const (
	idPat = "pat_abcdefghijklmnop"
	idStu = "stu_abcdefghijklmnop"
	idSer = "ser_abcdefghijklmnop"
)

// TestCorrectionIDs guards that the stable ids a correction's row recorded
// travel in its record, authenticated with it: written and read back equal,
// refused when they are not of their level, and covered by the MAC, so an
// edited id makes the record unauthenticated instead of renaming the
// events of a correction a restore rebuilds from it.
func TestCorrectionIDs(t *testing.T) {
	c := deleteRec()
	c.TargetIDs = &CatalogIDs{Patient: idPat, Study: idStu, Series: idSer}
	c.ToID = "pat_zyxwvutsrqponmlk"
	b, err := encode(c)
	if err != nil {
		t.Fatal(err)
	}
	back, err := decodeRec(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	back.KeyVersion, back.MAC = 0, ""
	if !reflect.DeepEqual(back, c) {
		t.Fatalf("read back %+v; wrote %+v", back, c)
	}
	forged := strings.Replace(string(b), idStu, "stu_aaaaaaaaaaaaaaaa", 1)
	if forged == string(b) {
		t.Fatal("the record does not hold the study id")
	}
	if _, err := decodeRec(strings.NewReader(forged)); err == nil {
		t.Fatal("a record with an edited id was taken")
	}
	for name, bad := range map[string]*CatalogIDs{
		"patient id that is a study's": {Patient: idStu},
		"series id that is shapeless":  {Series: "ser_x"},
	} {
		c := deleteRec()
		c.TargetIDs = bad
		if _, err := encode(c); err == nil {
			t.Errorf("%s: written", name)
		}
	}
	c = deleteRec()
	c.ToID = "move"
	if _, err := encode(c); err == nil {
		t.Error("a destination that is no id was written")
	}
}

// TestCorrectionDestinationIsAPatientOrAStudy guards to_id's level: a move
// or a merge goes to a patient or a study, so a record naming a series' id,
// which has an id's shape, as its destination is refused when written, with
// the reason, and a study's id is taken.
func TestCorrectionDestinationIsAPatientOrAStudy(t *testing.T) {
	c := deleteRec()
	c.ToID = idSer
	if _, err := encode(c); err == nil || !strings.Contains(err.Error(), "patient's or a study's") {
		t.Errorf("a series' id as the destination: %v, want refused as not a patient's or a study's id", err)
	}
	c = deleteRec()
	c.ToID = idStu
	if _, err := encode(c); err != nil {
		t.Errorf("a study's id as the destination: %v", err)
	}
}
