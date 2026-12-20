// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestPageTokenSealing guards the sealing of an ordered search's page
// token: the token opens to the database's cursor under the key file that
// sealed it, for the same tenant and order; it shows none of the cursor's
// bytes (a sort value such as a patient's identifier); and a token made
// under another key file, for another tenant or another order, altered, or
// left unsealed, is refused with the message every refused page token has.
func TestPageTokenSealing(t *testing.T) {
	t.Parallel()
	c := &core{keys: testkit.InstallationKeys(t)}
	other := &core{keys: testkit.InstallationKeys(t)}
	desc, err := query.ParseOrder("PatientID desc")
	if err != nil {
		t.Fatal(err)
	}
	asc, err := query.ParseOrder("PatientID")
	if err != nil {
		t.Fatal(err)
	}
	bound := pageTokenContext("lab1", desc)
	cursor := base64.RawURLEncoding.EncodeToString([]byte("c1 search PATIENT-ID-0042 row 7"))
	token, err := c.sealPageToken(cursor, bound)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		t.Fatalf("the sealed token %q is not unpadded URL-safe base64: %v", token, err)
	}
	if strings.Contains(string(raw), "PATIENT-ID") || strings.Contains(token, cursor[4:20]) {
		t.Errorf("the sealed token shows the cursor's bytes: %q", raw)
	}
	if len(token) > MaxPageTokenLength {
		t.Errorf("the sealed token is %d bytes, past a page token's bound", len(token))
	}
	got, err := c.openPageToken(token, bound)
	if err != nil || got != cursor {
		t.Fatalf("openPageToken = %q, %v; want the cursor", got, err)
	}
	if empty, err := c.sealPageToken("", bound); err != nil || empty != "" {
		t.Errorf("the cursor after the last page seals to %q, %v; want empty", empty, err)
	}
	altered := []byte(token)
	altered[len(altered)/2] ^= 0x01
	if altered[len(altered)/2] == '-' || altered[len(altered)/2] == '_' {
		altered[len(altered)/2] = 'A'
	}
	for name, tc := range map[string]struct {
		c            *core
		token, bound string
	}{
		"another key file": {other, token, bound},
		"another tenant":   {c, token, pageTokenContext("lab2", desc)},
		"another order":    {c, token, pageTokenContext("lab1", asc)},
		"altered":          {c, string(altered), bound},
		"left unsealed":    {c, cursor, bound},
		"not base64":       {c, "not a token!", bound},
	} {
		got, err := tc.c.openPageToken(tc.token, tc.bound)
		if err == nil || got != "" {
			t.Errorf("%s: opened to %q", name, got)
			continue
		}
		if fault.KindOf(err) != fault.Invalid || fault.Message(err) != "page_token: is not one this list returned for these arguments" {
			t.Errorf("%s: refused as %v (%q), want the refusal of every page token", name, fault.KindOf(err), fault.Message(err))
		}
	}
}

// TestExportOrderIsRecordedWithoutTheCallersText guards that an export's
// order that does not parse is answered with the word where it went wrong
// (the caller wrote it) and recorded in the audit log with only its offset:
// a word where a direction goes may be a patient's name.
func TestExportOrderIsRecordedWithoutTheCallersText(t *testing.T) {
	t.Parallel()
	_, err := exportOrder("PatientID SMITH")
	if err == nil {
		t.Fatal("an order with SMITH for a direction is accepted")
	}
	if fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), `"SMITH" is not a direction`) {
		t.Errorf("the answer is %v %q, want Invalid naming the word", fault.KindOf(err), fault.Message(err))
	}
	_, reason := outcomeOf(err)
	if strings.Contains(reason, "SMITH") || !strings.Contains(reason, "order: the order does not parse at offset 10") {
		t.Errorf("the recorded reason is %q, want the offset and never the caller's word", reason)
	}
}
