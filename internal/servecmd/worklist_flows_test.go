// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// q is a worklist query of the check: its caller and identifier, built from
// keys at the top and keys of the SPS item.
func q(calling string, top, sps map[string]any) map[string]any {
	id := map[string]any{"00100020": map[string]any{"vr": "LO"}, "00100010": map[string]any{"vr": "PN"}}
	for k, v := range top {
		id[k] = v
	}
	if sps != nil {
		id["00400100"] = map[string]any{"vr": "SQ", "Value": []map[string]any{sps}}
	}
	return map[string]any{"calling": calling, "query": id}
}

// v is a DICOM JSON attribute of one value; "" for a key asked by zero
// length.
func v(vr, value string) map[string]any {
	if value == "" {
		return map[string]any{"vr": vr}
	}
	if vr == "PN" {
		return map[string]any{"vr": vr, "Value": []map[string]string{{"Alphabetic": value}}}
	}
	return map[string]any{"vr": vr, "Value": []string{value}}
}

// queries guards the worklist's answers to pynetdicom, query by query.
func (w *worklistSite) queries(t *testing.T) {
	t.Helper()
	station := func(s string) map[string]any { return map[string]any{"00400001": v("AE", s)} }
	queries := map[string]any{
		// dcmtk's wlistqry1: the top keys and an SPS Sequence of one empty
		// item, which asks for the whole item (C.2.2.2.6).
		"empty_item":    q("CT1", nil, map[string]any{}),
		"station_ct1":   q("CT1", nil, station("CT1")),
		"station_star":  q("CT1", nil, station("*")),
		"station_glob":  q("CT1", nil, station("CT*")),
		"station_other": q("CT1", nil, station("MR1")),
		"date_time": q("CT1", nil, map[string]any{"00400002": v("DA", "20261201-20261202"), "00400003": v("TM", "1000-1500"),
			"00400001": v("AE", "")}),
		"name_case":  q("CT1", map[string]any{"00100010": v("PN", "doe*")}, nil),
		"name_space": q("CT1", map[string]any{"00100010": v("PN", "doe jane")}, nil),
		"pid":        q("CT1", map[string]any{"00100020": v("LO", "P003")}, nil),
		"pid_glob":   q("CT1", map[string]any{"00100020": v("LO", "P00*")}, nil),
		"accession":  q("CT1", map[string]any{"00080050": v("SH", "A002")}, nil),
		"latin1":     q("CT1", map[string]any{"00080005": v("CS", "ISO_IR 100"), "00100010": v("PN", "MÜLLER*")}, nil),
		"all_mr":     q("ALLSEE", nil, map[string]any{"00080060": v("CS", "MR")}),
		"all_none":   q("ALLSEE", nil, nil),
		"no_station": q("ALLSEE", map[string]any{"00100020": v("LO", "P010")}, nil),
		"ct1_nostat": q("CT1", map[string]any{"00100020": v("LO", "P010")}, nil),
		"stranger":   q("STRANGER", nil, nil),
		"storer":     q("STORESCU", nil, nil),
	}
	spec := w.writeSpec(t, "find", w.plainPort, map[string]any{"queries": queries})
	find := func(name string) wlFind {
		t.Helper()
		var f wlFind
		w.runScript(t, &f, "find", spec, name)
		return f
	}
	want := func(name string, ids ...string) wlFind {
		t.Helper()
		f := find(name)
		if f.Refused != nil || f.Status == nil || *f.Status != 0 {
			t.Errorf("%s: refused %v, status %s; want success", name, f.Refused, statusText(f.Status))
			return f
		}
		if got := f.ids(); !reflect.DeepEqual(got, ids) && (len(got) != 0 || len(ids) != 0) {
			t.Errorf("%s: answered %v, want %v", name, got, ids)
		}
		return f
	}
	empty := want("empty_item", "P001", "P002", "P003", "P004")
	for _, a := range empty.Answers {
		items, _ := a["00400100"]["Value"].([]any)
		if len(items) != 1 || len(items[0].(map[string]any)) < 7 {
			t.Errorf("an empty SPS item was answered %v; want the whole item", a["00400100"])
		}
	}
	want("station_ct1", "P001", "P002", "P003", "P004")
	want("station_star", "P001", "P002", "P003", "P004")
	want("station_glob")
	want("station_other")
	want("date_time", "P002", "P003", "P004")
	want("name_case", "P001", "P002")
	want("name_space", "P002")
	want("pid", "P003")
	want("pid_glob")
	want("accession", "P002")
	want("all_mr", "P005", "P006", "P007", "P008")
	want("no_station", "P010")
	want("ct1_nostat")

	w.setting(t, "worklist.charset", "ISO_IR 100")
	latin := want("latin1", "P004")
	if len(latin.Answers) == 1 {
		cs, _ := latin.Answers[0]["00080005"]["Value"].([]any)
		name, _ := json.Marshal(latin.Answers[0]["00100010"])
		if len(cs) != 1 || cs[0] != "ISO_IR 100" || !strings.Contains(string(name), "MÜLLER^JÖRG") {
			t.Errorf("an answer in Latin-1: character set %v, name %s", cs, name)
		}
	}
	w.setting(t, "worklist.charset", "ISO_IR 192")

	if f := find("all_none"); f.Status == nil || *f.Status != 0xA700 || len(f.Answers) != 8 || f.ErrorComment == nil {
		t.Errorf("a query past worklist.max-matches: status %s after %d answers; want A700 with a comment after 8", statusText(f.Status), len(f.Answers))
	}
	if f := find("stranger"); f.Refused == nil || *f.Refused != "association" {
		t.Errorf("a caller no rule lists: %+v, want its association refused", f)
	}
	if f := find("storer"); f.Refused == nil || *f.Refused != "context" {
		t.Errorf("a caller admitted only to store: %+v, want the worklist class refused", f)
	}
}

// statusText writes a status a query ended with, "none" for none.
func statusText(s *int) string {
	if s == nil {
		return "none"
	}
	return fmt.Sprintf("%04X", *s)
}

// cancel guards C-CANCEL (PS3.4 K.4.1.3): three hundred more steps on a
// station of their own, asked by a caller that sees every station and
// canceled after the first answer, end FE00 before all are sent.
func (w *worklistSite) cancel(t *testing.T) {
	t.Helper()
	w.setting(t, "worklist.max-matches", "500")
	for i := range 300 {
		s := wlStepSpec{"BULK^PATIENT", fmt.Sprintf("B%03d", i), fmt.Sprintf("BA%03d", i), "BULK", "US", "20261205", "080000", fmt.Sprintf("BSPS%03d", i), ""}
		b, _ := json.Marshal(s.dicomJSON())
		post(t, w.hc, "/nopacs.v1.WorklistService/CreateStep", `{"tenant":"`+worklistTenant+`","attributes":`+quoted(string(b))+`}`)
	}
	queries := map[string]any{"cancel": map[string]any{"calling": "ALLSEE", "cancel_after": 1,
		"query": q("", nil, map[string]any{"00080060": v("CS", "US")})["query"]}}
	var f wlFind
	w.runScript(t, &f, "find", w.writeSpec(t, "cancel", w.plainPort, map[string]any{"queries": queries}), "cancel")
	if f.Status == nil || *f.Status != 0xFE00 || len(f.Answers) >= 300 || len(f.Answers) < 1 {
		t.Errorf("a query canceled after its first answer: status %s after %d answers; want FE00 before all 300", statusText(f.Status), len(f.Answers))
	}
}

// compareWithDcmtk guards the worklist against dcmtk: findscu -W asks the
// receiver, as a caller that sees every station, and wlmscpfs serving the
// same steps as .wl files, dcmtk's own example queries and IHE RAD-5's
// Patient Based and Broad queries; each answers the same steps (by Patient
// ID). The queries are those whose answers the two must agree on: what
// NoPACs answers differently (names without regard to case, a station
// filter per caller, answers in a set the query did not ask) is checked by
// queries above.
func (w *worklistSite) compareWithDcmtk(t *testing.T) {
	t.Helper()
	dcmtk := os.Getenv("NOPACS_DCMTK")
	if dcmtk == "" {
		if os.Getenv(requireDcmtkEnv) != "" {
			t.Fatal("NOPACS_DCMTK is not set, and " + requireDcmtkEnv + " is")
		}
		t.Log("NOPACS_DCMTK is not set; the comparison with dcmtk's findscu and wlmscpfs is skipped")
		return
	}
	// The whole worklist is answered by both, wlmscpfs having no bound.
	w.setting(t, "worklist.max-matches", "500")
	spec := w.writeSpec(t, "wl", w.plainPort, nil)
	wldir := filepath.Join(w.work, "wlmscpfs")
	w.runScript(t, nil, "wlfiles", spec, filepath.Join(wldir, "ARCHIVE"))
	if err := os.WriteFile(filepath.Join(wldir, "ARCHIVE", "lockfile"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	wlPort := freePort(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	ref := exec.CommandContext(ctx, filepath.Join(dcmtk, "wlmscpfs"), "-dfp", wldir, strconv.Itoa(wlPort)) //nolint:gosec // G204, G702: a test's own tool, which the operator names.
	if err := ref.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = ref.Process.Kill()
		_ = ref.Wait()
	}()
	time.Sleep(time.Second)
	share := filepath.Join(filepath.Dir(dcmtk), "share")
	dumps, _ := filepath.Glob(filepath.Join(share, "dcmtk*", "wlistqry", "wlistqry1.dump"))
	queries := map[string][]string{
		"rad5_patient_name": {"-k", "PatientName=DOE*", "-k", "PatientID", "-k", "ScheduledProcedureStepSequence[0].Modality"},
		"rad5_patient_id":   {"-k", "PatientID=P005", "-k", "AccessionNumber", "-k", "RequestedProcedureID"},
		"rad5_accession":    {"-k", "AccessionNumber=A007", "-k", "PatientID"},
		"rad5_requested":    {"-k", "RequestedProcedureID=RP009", "-k", "PatientID"},
		"rad5_broad_date":   {"-k", "PatientID", "-k", "ScheduledProcedureStepSequence[0].ScheduledProcedureStepStartDate=20261202"},
		"rad5_broad_mod":    {"-k", "PatientID", "-k", "ScheduledProcedureStepSequence[0].Modality=MR"},
		"rad5_broad_aet":    {"-k", "PatientID", "-k", "ScheduledProcedureStepSequence[0].ScheduledStationAETitle=MR2"},
		"rad5_broad_all": {"-k", "PatientID", "-k", "ScheduledProcedureStepSequence[0].ScheduledStationAETitle=CT1",
			"-k", "ScheduledProcedureStepSequence[0].ScheduledProcedureStepStartDate=20261201-20261202",
			"-k", "ScheduledProcedureStepSequence[0].Modality=CT"},
		"time_range": {"-k", "PatientID", "-k", "ScheduledProcedureStepSequence[0].ScheduledProcedureStepStartDate=20261201-20261203",
			"-k", "ScheduledProcedureStepSequence[0].ScheduledProcedureStepStartTime=1000-1500"},
	}
	if len(dumps) == 1 {
		query := filepath.Join(w.work, "wlistqry1.dcm")
		if out, err := exec.CommandContext(ctx, filepath.Join(dcmtk, "dump2dcm"), dumps[0], query).CombinedOutput(); err != nil { //nolint:gosec // G204, G702: a test's own tool.
			t.Fatalf("dump2dcm: %v %s", err, out)
		}
		queries["wlistqry1"] = []string{query}
	} else {
		t.Log("dcmtk's wlistqry1.dump was not found beside NOPACS_DCMTK; its query is left out")
	}
	ask := func(name string, port int, args []string) []string {
		t.Helper()
		dir := filepath.Join(w.work, "rsp-"+name+"-"+strconv.Itoa(port))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		full := append([]string{"-W", "-X", "-aet", "FINDSCU", "-aec", "ARCHIVE", "127.0.0.1", strconv.Itoa(port)}, args...)
		cmd := exec.CommandContext(ctx, filepath.Join(dcmtk, "findscu"), full...) //nolint:gosec // G204, G702: a test's own tool, with the test's own arguments.
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("findscu %s: %v %s", name, err, out)
		}
		rsps, _ := filepath.Glob(filepath.Join(dir, "rsp*.dcm"))
		var ids []string
		for _, r := range rsps {
			out, err := exec.CommandContext(ctx, filepath.Join(dcmtk, "dcmdump"), "+P", "PatientID", "-q", r).Output() //nolint:gosec // G204, G702: a test's own tool.
			if err != nil {
				t.Fatalf("dcmdump: %v", err)
			}
			if i := strings.Index(string(out), "["); i >= 0 {
				if j := strings.Index(string(out)[i:], "]"); j > 0 {
					ids = append(ids, string(out)[i+1:i+j])
				}
			}
		}
		slices.Sort(ids)
		return ids
	}
	// The step with no station is answered by the receiver to a caller that
	// sees every station; wlmscpfs takes a step without one for incomplete
	// and answers it to nobody.
	extra := map[string]string{"wlistqry1": "P010"}
	for name, args := range queries {
		got, ref := ask(name, w.plainPort, args), ask(name, wlPort, args)
		if e := extra[name]; e != "" {
			if !slices.Contains(got, e) {
				t.Errorf("%s: the receiver did not answer the step with no station", name)
			}
			got = slices.DeleteFunc(got, func(id string) bool { return id == e })
		}
		if !reflect.DeepEqual(got, ref) || len(ref) == 0 {
			t.Errorf("%s: the receiver answered %v, wlmscpfs %v; want the same, not none", name, got, ref)
		}
	}
}
