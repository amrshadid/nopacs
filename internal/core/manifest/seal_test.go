// SPDX-License-Identifier: Apache-2.0

package manifest

import (
	"errors"
	"strings"
	"testing"
)

// goldenSealed is golden with a seal: the files' closing bracket followed
// by the key version and the MAC before the closing brace.
var goldenSealed = strings.TrimSuffix(golden, "]}\n") + `],"mac_key_version":3,"mac":"` + strings.Repeat("0f", 32) + "\"}\n"

// TestSealedGolden guards the sealed form byte for byte, that Decode reads
// the seal back, and that Encode of the decoded manifest writes the form
// with no seal.
func TestSealedGolden(t *testing.T) {
	a, b := file(t, "1.2.5.9", 10), file(t, "1.2.5.10", 20)
	got, err := EncodeSealed(Manifest{Files: []File{a, b}, KeyVersion: 3, MAC: strings.Repeat("0f", 32)})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != goldenSealed {
		t.Fatalf("got\n%s\nwant\n%s", got, goldenSealed)
	}
	m, err := Decode(strings.NewReader(goldenSealed))
	if err != nil {
		t.Fatal(err)
	}
	if m.KeyVersion != 3 || m.MAC != strings.Repeat("0f", 32) || len(m.Files) != 2 {
		t.Fatalf("decoded %+v", m)
	}
	plain, err := Encode(m)
	if err != nil || string(plain) != golden {
		t.Fatalf("Encode of a sealed manifest wrote\n%s (%v), want the unsealed form", plain, err)
	}
	if m, err := Decode(strings.NewReader(golden)); err != nil || m.KeyVersion != 0 || m.MAC != "" {
		t.Fatalf("an unsealed manifest decoded as %+v (%v), want no seal", m, err)
	}
}

// TestSealedRefuses guards every other spelling of a seal: Decode refuses
// it, so a manifest has exactly one sealed form, and EncodeSealed refuses a
// seal it could not read back.
func TestSealedRefuses(t *testing.T) {
	mac := strings.Repeat("0f", 32)
	for name, c := range map[string]struct {
		text string
		want error
	}{
		"fields swapped":   {strings.Replace(goldenSealed, `"mac_key_version":3,"mac":"`+mac+`"`, `"mac":"`+mac+`","mac_key_version":3`, 1), ErrNotCanonical},
		"version zero":     {strings.Replace(goldenSealed, `"mac_key_version":3`, `"mac_key_version":0`, 1), ErrInvalid},
		"version only":     {strings.Replace(goldenSealed, `,"mac":"`+mac+`"`, "", 1), ErrInvalid},
		"mac only":         {strings.Replace(goldenSealed, `"mac_key_version":3,`, "", 1), ErrInvalid},
		"mac upper case":   {strings.Replace(goldenSealed, mac, strings.ToUpper(mac), 1), ErrInvalid},
		"mac short":        {strings.Replace(goldenSealed, mac, mac[2:], 1), ErrInvalid},
		"space before mac": {strings.Replace(goldenSealed, `,"mac":`, `, "mac":`, 1), ErrNotCanonical},
		"leading zero":     {strings.Replace(goldenSealed, `"mac_key_version":3`, `"mac_key_version":03`, 1), ErrInvalid},
	} {
		if _, err := Decode(strings.NewReader(c.text)); !errors.Is(err, c.want) {
			t.Errorf("%s: Decode = %v, want %v", name, err, c.want)
		}
	}
	a := file(t, "1.2.5.9", 10)
	for name, m := range map[string]Manifest{
		"no version": {Files: []File{a}, MAC: mac},
		"no mac":     {Files: []File{a}, KeyVersion: 1},
		"bad mac":    {Files: []File{a}, KeyVersion: 1, MAC: "x" + mac[1:]},
		"no files":   {KeyVersion: 1, MAC: mac},
	} {
		if _, err := EncodeSealed(m); err == nil {
			t.Errorf("%s: EncodeSealed wrote a seal it should refuse", name)
		}
	}
}
