// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// mppsCreateDS returns an N-CREATE's attribute list of PS3.4 Table F.7.2-1
// for a study and its SPS ID, IN PROGRESS, its patient values invented.
func mppsCreateDS(studyUID, sps, modality, status string) map[string]any {
	item := map[string]any{"0020000D": v("UI", studyUID), "00400009": v("SH", sps), "00080050": v("SH", ""), "00401001": v("SH", ""),
		"00400007": v("LO", ""), "00081110": map[string]any{"vr": "SQ"}}
	ds := map[string]any{
		"00400270": map[string]any{"vr": "SQ", "Value": []map[string]any{item}},
		"00100010": v("PN", "DOE^JOHN"), "00100020": v("LO", "P001"), "00100030": v("DA", ""), "00100040": v("CS", ""),
		"00400253": v("SH", "PPS-"+sps), "00400241": v("AE", "CT1"), "00400242": v("SH", ""), "00400243": v("SH", ""),
		"00400244": v("DA", "20261201"), "00400245": v("TM", "093100"), "00400250": v("DA", ""), "00400251": v("TM", ""),
		"00080060": v("CS", modality), "00200010": v("SH", ""), "00400254": v("LO", ""), "00400340": map[string]any{"vr": "SQ"},
	}
	if status != "" {
		ds["00400252"] = v("CS", status)
	}
	return ds
}

// performedDS returns an N-SET's attribute list naming one series and its
// instance, at status (none for an intermediate N-SET).
func performedDS(u wlUIDs, status string) map[string]any {
	ref := map[string]any{"00081150": v("UI", u.Class), "00081155": v("UI", u.SOP)}
	seriesUID := map[string]any{"0020000E": v("UI", u.Series), "00181030": v("LO", "invented protocol"),
		"00081140": map[string]any{"vr": "SQ", "Value": []map[string]any{ref}}, "00400220": map[string]any{"vr": "SQ"},
		"0008103E": v("LO", ""), "00081050": v("PN", ""), "00081070": v("PN", ""), "00080054": v("AE", "")}
	ds := map[string]any{"00400340": map[string]any{"vr": "SQ", "Value": []map[string]any{seriesUID}}}
	if status != "" {
		ds["00400252"] = v("CS", status)
		ds["00400250"] = v("DA", "20261201")
		ds["00400251"] = v("TM", "094500")
	}
	return ds
}

// mppsFlows guards MPPS through pynetdicom, the steps following their
// MPPS, and study_completed once the images named arrive after the final
// N-SET, at the receiver that archives as received and at the one that
// de-identifies.
func (w *worklistSite) mppsFlows(t *testing.T) {
	t.Helper()
	ct, mr := w.uids["CT_small.dcm"], w.uids["MR_small.dcm"]
	op := func(kind string, uid any, ds map[string]any) map[string]any {
		return map[string]any{"op": kind, "uid": uid, "ds": ds}
	}
	u1 := "2.25.2220000000000000000000000001"
	discontinue := map[string]any{"00400252": v("CS", "DISCONTINUED"), "00400250": v("DA", "20261202"), "00400251": v("TM", "120500"),
		"00400281": map[string]any{"vr": "SQ", "Value": []map[string]any{{"00080100": v("SH", "110514"), "00080102": v("SH", "DCM"),
			"00080104": v("LO", "Incorrect Worklist Entry Selected")}}}}
	scenarios := map[string]any{
		"flow": map[string]any{"calling": "CT1", "ops": []any{
			op("create", u1, mppsCreateDS(ct.Study, "SPS000", "CT", "IN PROGRESS")),
			op("set", u1, performedDS(ct, "")),
			op("set", u1, performedDS(ct, "COMPLETED")),
			op("set", u1, performedDS(ct, "COMPLETED")),
		}},
		"statuses": map[string]any{"calling": "CT1", "ops": []any{
			op("create", u1, mppsCreateDS(ct.Study, "SPS000", "CT", "IN PROGRESS")),
			op("create", "2.25.2220000000000000000000000002", mppsCreateDS(ct.Study, "SPS000", "CT", "COMPLETED")),
			op("create", "2.25.2220000000000000000000000003", map[string]any{"00400252": v("CS", "IN PROGRESS")}),
			op("set", "2.25.2220000000000000000000000009", map[string]any{"00400252": v("CS", "IN PROGRESS")}),
			op("create", nil, mppsCreateDS("2.25.1110000000000000000000000006", "SPS005", "MR", "IN PROGRESS")),
			op("set", "$assigned", discontinue),
			// No data set at all (Command Data Set Type 0101H, PS3.7
			// 10.1.5): answered 0120, its status missing.
			op("create", "2.25.2220000000000000000000000005", nil),
		}},
		"stranger": map[string]any{"calling": "STRANGER", "ops": []any{op("create", u1, mppsCreateDS(ct.Study, "SPS000", "CT", "IN PROGRESS"))}},
		"deid": map[string]any{"calling": "SCANNER2", "ops": []any{
			op("create", "2.25.2220000000000000000000000004", mppsCreateDS(mr.Study, "SPS004", "MR", "IN PROGRESS")),
			op("set", "2.25.2220000000000000000000000004", performedDS(mr, "COMPLETED")),
		}},
	}
	plain := w.writeSpec(t, "mpps-plain", w.plainPort, map[string]any{"mpps": scenarios})
	deid := w.writeSpec(t, "mpps-deid", w.deidPort, map[string]any{"mpps": scenarios})
	status := func(m wlMPPS, i int) int {
		if i >= len(m.Ops) || m.Ops[i].Status == nil {
			return -1
		}
		return *m.Ops[i].Status
	}
	var flow, statuses, stranger, deidFlow wlMPPS
	w.runScript(t, &flow, "mpps", plain, "flow")
	if status(flow, 0) != 0 || status(flow, 1) != 0 || status(flow, 2) != 0 {
		t.Errorf("an N-CREATE, an intermediate and a final N-SET: %+v; want each 0000", flow.Ops)
	}
	if status(flow, 3) != 0x0110 || flow.Ops[3].ErrorID == nil || *flow.Ops[3].ErrorID != 0xA710 || flow.Ops[3].ErrorComment == nil ||
		*flow.Ops[3].ErrorComment != "Performed Procedure Step Object may no longer be updated" {
		t.Errorf("an N-SET after the final one: %+v; want 0110 with Error ID A710 and its comment", flow.Ops[3])
	}
	w.runScript(t, &statuses, "mpps", plain, "statuses")
	switch {
	case status(statuses, 0) != 0x0111:
		t.Errorf("an N-CREATE of a UID kept: %d, want 0111", status(statuses, 0))
	case status(statuses, 1) != 0x0106 || !slices.Contains(statuses.Ops[1].Offending, 0x00400252):
		t.Errorf("an N-CREATE not IN PROGRESS: %+v, want 0106 naming (0040,0252)", statuses.Ops[1])
	case status(statuses, 2) != 0x0120 || !slices.Contains(statuses.Ops[2].Missing, 0x00080060):
		t.Errorf("an N-CREATE missing type 1 attributes: %+v, want 0120 naming Modality among them", statuses.Ops[2])
	case status(statuses, 3) != 0x0112:
		t.Errorf("an N-SET of a UID not kept: %d, want 0112", status(statuses, 3))
	case status(statuses, 4) != 0 || statuses.Ops[4].UID == nil || !strings.HasPrefix(*statuses.Ops[4].UID, "2.25."):
		t.Errorf("an N-CREATE naming no UID: %+v, want 0000 and a UID assigned", statuses.Ops[4])
	case status(statuses, 5) != 0:
		t.Errorf("an N-SET of the assigned UID discontinuing it: %d, want 0000", status(statuses, 5))
	case status(statuses, 6) != 0x0120 || !slices.Contains(statuses.Ops[6].Missing, 0x00400252):
		t.Errorf("an N-CREATE with no data set: %+v, want an answer, 0120 naming (0040,0252) missing", statuses.Ops)
	}
	w.runScript(t, &stranger, "mpps", plain, "stranger")
	if stranger.Refused == nil || *stranger.Refused != "association" {
		t.Errorf("an MPPS caller no rule lists: %+v, want its association refused", stranger)
	}
	w.runScript(t, &deidFlow, "mpps", deid, "deid")
	if status(deidFlow, 0) != 0 || status(deidFlow, 1) != 0 {
		t.Errorf("an MPPS at the receiver that de-identifies: %+v; want 0000 twice", deidFlow.Ops)
	}

	// The steps follow their MPPS: the CT step and the MR step (joined at
	// the receiver that de-identifies by the remapped study) completed, the
	// step of the discontinued MPPS discontinued.
	var list struct {
		Counts []struct {
			Status string `json:"status"`
			Steps  string `json:"steps"`
		} `json:"counts"`
	}
	if err := json.Unmarshal(post(t, w.hc, "/nopacs.v1.WorklistService/ListSteps", `{"tenant":"`+worklistTenant+`"}`), &list); err != nil {
		t.Fatal(err)
	}
	counts := map[string]string{}
	for _, c := range list.Counts {
		counts[c.Status] = c.Steps
	}
	if counts["WORKLIST_STEP_STATUS_COMPLETED"] != "2" || counts["WORKLIST_STEP_STATUS_DISCONTINUED"] != "1" {
		t.Errorf("the steps by status after the MPPS: %v; want 2 completed and 1 discontinued", counts)
	}

	// The images come after the final N-SET; each completed MPPS's study
	// is then complete.
	storeSpec := w.writeSpec(t, "store-plain", w.plainPort, map[string]any{"files": []string{w.ct}})
	w.runScript(t, nil, "store", storeSpec)
	storeSpec = w.writeSpec(t, "store-deid", w.deidPort, map[string]any{"files": []string{w.mr}})
	w.runScript(t, nil, "store", storeSpec)
	waitArchived(t, w.hc, worklistTenant, 2, w.child)
	events := watchAll(t, w.hc, `"studyCompleted"`, 2)
	all := strings.Join(events, "\n")
	if n := strings.Count(all, `"studyCompleted"`); n != 2 {
		t.Errorf("study_completed events: %d, want 2 (one per completed MPPS)", n)
	}
	for _, e := range events {
		if strings.Contains(e, `"studyCompleted"`) && (!strings.Contains(e, `"expected":"1"`) || !strings.Contains(e, `"archived":"1"`)) {
			t.Errorf("a study_completed event does not count the one instance named as archived: %s", e)
		}
		if strings.Contains(e, `"mppsDiscontinued"`) && !strings.Contains(e, `"incorrectWorklistEntry":true`) {
			t.Errorf("the discontinued MPPS's event does not say the worklist entry was incorrect: %s", e)
		}
	}
	if !strings.Contains(all, `"mppsInProgress"`) || !strings.Contains(all, `"mppsCompleted"`) || !strings.Contains(all, `"mppsDiscontinued"`) ||
		!strings.Contains(all, `"worklistStepCreated"`) {
		t.Errorf("the feed lacks an MPPS or a step event")
	}
	if !strings.Contains(all, `"state":"MPPS_STATE_COMPLETED"`) {
		t.Errorf("no study_settled event says its study's MPPS completed")
	}
}

// watchAll reads every tenant's events from the first kept through Watch
// as the local operator, until want is held n times or two keep-alives
// follow the last event, and returns each event's JSON (stowSite.events'
// reading).
func watchAll(t *testing.T, hc *http.Client, want string, n int) []string {
	t.Helper()
	payload := []byte(`{"scope":{"installation":{}},"resume":true}`)
	frame := append([]byte{0, 0, 0, 0, 0}, payload...)
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(payload))) //nolint:gosec // G115: a short constant body.
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://local/nopacs.v1.MonitorService/Watch", bytes.NewReader(frame))
	req.Header.Set("Content-Type", "application/connect+json")
	req.Header.Set("Connect-Protocol-Version", "1")
	c := &http.Client{Transport: hc.Transport, Timeout: 60 * time.Second}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	rd := bufio.NewReader(res.Body)
	var out []string
	for keepAlives := 0; keepAlives < 2; {
		var head [5]byte
		if _, err := io.ReadFull(rd, head[:]); err != nil {
			t.Fatalf("Watch ended: %v", err)
		}
		msg := make([]byte, binary.BigEndian.Uint32(head[1:]))
		if _, err := io.ReadFull(rd, msg); err != nil {
			t.Fatal(err)
		}
		switch {
		case head[0]&2 != 0:
			t.Fatalf("Watch ended: %s", msg)
		case bytes.Contains(msg, []byte(`"keepAlive"`)):
			keepAlives++
		default:
			out = append(out, string(msg))
			if strings.Count(strings.Join(out, "\n"), want) >= n {
				return out
			}
		}
	}
	return out
}
