// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/receive/header"
)

// uidOfFile returns the SOP Instance UID of a corpus file, read by the
// pipeline's own header reader.
func uidOfFile(t *testing.T, name string) string {
	t.Helper()
	id, err := header.Identify(testdata(t, name), true)
	if err != nil || id.SOPInstanceUID == "" {
		t.Fatalf("%s: %v", name, err)
	}
	return id.SOPInstanceUID
}

// stowItems returns the items of the Referenced SOP Sequence (0008,1199)
// and the Failed SOP Sequence (0008,1198) of a STOW-RS answer (PS3.18
// 10.5.3), each item's JSON as it came.
func stowItems(t *testing.T, body []byte) (stored, failed []string) {
	t.Helper()
	var answer map[string]struct {
		Value []json.RawMessage `json:"Value"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatalf("the answer is not JSON: %v\n%s", err, body)
	}
	for _, v := range answer["00081199"].Value {
		stored = append(stored, string(v))
	}
	for _, v := range answer["00081198"].Value {
		failed = append(failed, string(v))
	}
	return stored, failed
}

// TestSTOWSentAgainIsStoredOnce guards what a STOW-RS client whose answer
// was lost may do: send the request again. In a real server process, a CT
// instance is stored (200), then the same request is sent again, as a
// client that never saw the first answer does: it is answered 200 again
// with the instance in the Referenced SOP Sequence, and the archive holds
// one copy. Once MR_small.dcm is archived, a file of its SOP Instance UID
// with other bytes is answered 409 with Failure Reason 0111H, Duplicate SOP
// Instance, in the Failed SOP Sequence, which names the instance by its SOP
// Instance UID, and is held in quarantine as a different file; the archive
// still holds two instances.
func TestSTOWSentAgainIsStoredOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process and stores over the network; left out under -short")
	}
	s := newSTOWSite(t, 1<<20)
	ctUID := `"` + uidOfFile(t, ctStudy[0]) + `"`
	for i := range 2 {
		status, body := s.store(s.key, "studies", stowPart{file: ctStudy[0]})
		stored, failed := stowItems(t, body)
		if status != http.StatusOK || len(stored) != 1 || len(failed) != 0 || !strings.Contains(stored[0], ctUID) {
			t.Fatalf("send %d: %d %s", i+1, status, body)
		}
	}
	if status, body := s.store(s.key, "studies", stowPart{file: "MR_small.dcm"}); status != http.StatusOK {
		t.Fatalf("MR_small.dcm: %d %s", status, body)
	}
	if n := s.waitArchived(); n != 2 {
		t.Fatalf("%d files archived, want 2: the CT instance once and the MR one", n)
	}

	status, body := s.store(s.key, "studies", stowPart{file: "MR_small_changed.dcm"})
	stored, failed := stowItems(t, body)
	mrUID := `"` + uidOfFile(t, "MR_small.dcm") + `"`
	if status != http.StatusConflict || len(stored) != 0 || len(failed) != 1 ||
		!strings.Contains(failed[0], mrUID) || !strings.Contains(failed[0], `[273]`) {
		t.Fatalf("a different file of an archived instance: %d %s, want 409 with 0111H", status, body)
	}
	events := strings.Join(s.events(`"QUARANTINE_REASON_DIFFERENT_FILE"`), "\n")
	if !strings.Contains(events, `"QUARANTINE_REASON_DIFFERENT_FILE"`) {
		t.Fatalf("the different file was not held:\n%s", events)
	}
	// The reception of the different file ends quarantined, not done, so
	// the files archived are summed over every reception.
	var list struct {
		Receptions []struct {
			Counts struct {
				FilesArchived string `json:"filesArchived"`
			} `json:"counts"`
		} `json:"receptions"`
	}
	if err := json.Unmarshal(post(t, s.hc, "/nopacs.v1.ReceptionService/ListReceptions", `{"tenant":"`+s.tenant+`"}`), &list); err != nil {
		t.Fatal(err)
	}
	archived := 0
	for _, r := range list.Receptions {
		n, _ := strconv.Atoi(r.Counts.FilesArchived)
		archived += n
	}
	if archived != 2 {
		t.Fatalf("%d files archived after the different file, want 2", archived)
	}
}
