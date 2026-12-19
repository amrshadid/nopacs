// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestUnknownStorageClass guards which classes are unknown: a private UID
// and one a later edition may add to the Storage arc are; a class the
// registry holds, current, retired or no storage class at all, another UID
// of the standard's root and a malformed one are not.
func TestUnknownStorageClass(t *testing.T) {
	for class, want := range map[string]bool{
		"1.3.12.2.1107.5.9.1":            true,  // Siemens CSA Non-Image Storage
		"1.2.840.10008.5.1.4.1.1.9999.1": true,  // unassigned, under the Storage arc
		"1.2.840.10008.5.1.4.1.1.2":      false, // CT Image Storage
		"1.2.840.10008.5.1.4.1.1.6":      false, // Ultrasound Image Storage (Retired)
		"1.2.840.10008.5.1.4.1.2.2.1":    false, // Study Root Query/Retrieve - FIND
		"1.2.840.10008.5.1.4.9999":       false, // unassigned, not under the Storage arc
		"1.2.840.10008.1.2.1":            false, // a transfer syntax
		"1.2.03":                         false,
		"":                               false,
	} {
		if got := UnknownStorageClass(class); got != want {
			t.Errorf("%q is unknown: %v, want %v", class, got, want)
		}
	}
}

// TestAListedReceiverHoldsAnUnknownClassUnlessItTakesThem guards the check
// of a landed file's class against the receiver's list, which an upload or a
// STOW-RS store reaches without a negotiation: a private class is held
// unless the receiver takes unknown classes, and a known class that is not
// listed is held either way.
func TestAListedReceiverHoldsAnUnknownClassUnlessItTakesThem(t *testing.T) {
	const ct, private = "1.2.840.10008.5.1.4.1.1.2", "1.3.12.2.1107.5.9.1"
	for _, c := range []struct {
		class   string
		unknown bool
		held    bool
	}{{ct, false, false}, {private, false, true}, {private, true, false}, {"1.2.840.10008.5.1.4.1.1.4", true, true}} {
		b := rewrite(t, corpus(t, studyFiles[0]), "", func(ds *dataset.Dataset) {
			ds.Remove(tag.New(0x0008, 0x0016))
			if err := ds.Add(dataelem.NewDataElement(tag.New(0x0008, 0x0016), dataelem.VR("UI"), []byte(c.class))); err != nil {
				t.Fatal(err)
			}
		})
		h, err := header.Read(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		rcv := tenant.Receiver{DIMSE: tenant.DIMSEReceiver{SOPClasses: []string{ct}, AcceptUnknownClasses: c.unknown}}
		if reason, _ := classHold(rcv, h); (reason != "") != c.held {
			t.Errorf("%s with unknown classes taken %v: held %q, want held %v", c.class, c.unknown, reason, c.held)
		}
	}
}

// withSyntax returns the Part 10 file b with its Transfer Syntax UID
// replaced by syntax and its data set's bytes as they are: what a device
// that writes a syntax of its own sends.
func withSyntax(t *testing.T, b []byte, syntax string) []byte {
	t.Helper()
	if len(syntax)%2 != 0 {
		syntax += "\x00"
	}
	const at = 128 + 4
	end := at + 12 + int(binary.LittleEndian.Uint32(b[at+8:]))
	i := bytes.Index(b[at:end], []byte{0x02, 0x00, 0x10, 0x00, 'U', 'I'})
	if i < 0 {
		t.Fatal("no Transfer Syntax UID in the file meta information")
	}
	i += at
	was := int(binary.LittleEndian.Uint16(b[i+6:]))
	out := bytes.Clone(b[:i+6])
	out = binary.LittleEndian.AppendUint16(out, uint16(len(syntax))) // #nosec G115 -- a UID of the test, under 64 bytes.
	out = append(append(out, syntax...), b[i+8+was:]...)
	binary.LittleEndian.PutUint32(out[at+8:], uint32(end-at-12-was+len(syntax))) // #nosec G115 -- the length of a file meta group.
	return out
}

// TestAFileInAnUnknownSyntaxIsNeverDeidentified guards the receiver that
// de-identifies against a transfer syntax the standard does not hold: how
// such a file is encoded is a guess, so even one that reads as Explicit VR
// Little Endian is held (deid_failed, unreadable), its bytes kept, and never
// archived; a receiver that archives as received keeps the same file byte
// for byte.
func TestAFileInAnUnknownSyntaxIsNeverDeidentified(t *testing.T) {
	const private = "1.2.826.0.1.3680043.2.1.99"
	body := withSyntax(t, corpus(t, "CT_small.dcm"), private)
	e := newEnv(t, envOptions{deid: &deidOptions{}})
	e.sendBytes(body, Received)
	e.waitFor("the hold", time.Second, func() bool { return len(e.held()) == 1 })
	q := e.held()[0]
	if q.Reason != tenant.QuarantineDeidFailed || q.Details["cause"] != "unreadable" || !q.Deidentified || !q.ContentKept {
		t.Fatalf("held %s %v, de-identified %v, content kept %v; want deid_failed, unreadable, both", q.Reason, q.Details, q.Deidentified, q.ContentKept)
	}
	if n := len(archivedObjects(t, e, e.settle(1)[0])); n != 0 {
		t.Errorf("%d files were archived", n)
	}

	raw := newEnv(t, envOptions{})
	raw.sendBytes(body, Received)
	r := raw.settle(1)[0]
	_, _, inst := fileUIDs(t, body)
	if got := archivedObjects(t, raw, r)[inst]; !bytes.Equal(got, body) {
		t.Errorf("archived as received, the file is %d bytes, want the %d sent; held %+v", len(got), len(body), raw.held())
	}
}
