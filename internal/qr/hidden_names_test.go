// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
)

// TestNamesAreThoseOfTheLowestInstanceShown guards the Patient's Name a
// C-FIND answers of a series whose lowest instance is deleted: its line stays
// in the metadata file until the purge, and the name is read from the line of
// the instance the catalog shows, never from the first. A file without that
// line says nothing of the name, and one without any line cannot be read.
func TestNamesAreThoseOfTheLowestInstanceShown(t *testing.T) {
	const patientName = 0x00100010
	var b bytes.Buffer
	w := sidecar.NewWriter(&b)
	add(t, w, "1.2.1", "Removed^Person")
	add(t, w, "1.2.2", "Kept^Person")
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	for uid, want := range map[string]string{"1.2.1": "Removed^Person", "1.2.2": "Kept^Person", "1.2.3": ""} {
		got, err := namesIn(bytes.NewReader(b.Bytes()), uid, []uint32{patientName})
		if err != nil || got[patientName] != want {
			t.Errorf("the names of %s are %v, %v; want %q", uid, got, err, want)
		}
	}
	if _, err := namesIn(strings.NewReader(""), "1.2.1", []uint32{patientName}); !errors.Is(err, errNoMetadata) {
		t.Errorf("an empty file answered %v, want errNoMetadata", err)
	}
}

// add writes the line of the instance uid, its Patient's Name name.
func add(t *testing.T, w *sidecar.Writer, uid, name string) {
	t.Helper()
	key, err := layout.InstanceKey(label.Path{Patient: "pat-1", Study: "stu-1", Series: "ser-1"}, uid)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Add(sidecar.Instance{SOPInstanceUID: uid, Key: key, SHA256: strings.Repeat("0", 64), Size: 1, TransferSyntax: "1.2.840.10008.1.2.1",
		Dataset: json.RawMessage(`{"00100010":{"vr":"PN","Value":[{"Alphabetic":"` + name + `"}]}}`)}); err != nil {
		t.Fatal(err)
	}
}
