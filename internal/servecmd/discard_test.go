// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Two localizers and an axial image of one public CT study.
const (
	scoutDropped = "ct2n-6293.dcm"
	scoutHeld    = "ct2n-6924.dcm"
	axialKept    = "ct5n-2062.dcm"
)

// dropSite is a server with a DIMSE receiver, ct, that archives as received,
// whose active rules drop localizers, and a file held from before they ran.
type dropSite struct {
	*stowSite
	port, reports int
	scu           string
	// held is the quarantine record of scoutHeld.
	held string
	dir  string
}

// newDropSite makes a dropSite: scoutHeld is sent first, while the rules
// route nothing but MR and hold the rest, so it waits for a person; then the
// rules that drop localizers are made and activated.
func newDropSite(t *testing.T) *dropSite {
	t.Helper()
	scu := storescu(t)
	s := &dropSite{stowSite: newUploadSite(t), port: freePort(t), reports: freePort(t), scu: scu, dir: t.TempDir()}
	for _, name := range []string{scoutDropped, scoutHeld, axialKept} {
		writeTestFile(t, s.file(name), testdata(t, name))
	}
	post(t, s.hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"sender.destinations","scope":{"installation":{}},"value":"127.0.0.1"}}`)
	for name, value := range map[string]string{"receiver.ports": strconv.Itoa(s.port), "receiver.allow-as-received": "true", "commitment.timeout": "1m"} {
		post(t, s.hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"`+name+`","scope":{"tenant":"`+s.tenant+`"},"value":`+quoted(value)+`}}`)
	}
	post(t, s.hc, "/nopacs.v1.SenderService/CreateSender", `{"tenant":"`+s.tenant+`","sender":{"name":"modality","enabled":true,`+
		`"dimse":{"host":"127.0.0.1","port":`+strconv.Itoa(s.reports)+`,"calledAeTitle":"MODALITY","callingAeTitle":"ARCHIVE"}}}`)
	post(t, s.hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+s.tenant+`","receiver":{"name":"ct","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","asReceived":{},"dimse":{"port":`+strconv.Itoa(s.port)+`,"aeTitle":"ARCHIVE","allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]},`+
		`"commitment":{"callers":[{"callingAeTitle":"MODALITY","addressRange":"127.0.0.1/32"}],"destinations":["modality"]}}}}`)
	s.activate(`"quarantineUnmatched":true,"archiveRules":[{"name":"mr","when":"Modality == \"MR\"","storage":"main"}]`)
	waitWithin(t, "the receivers to be up", 10*time.Second, func() bool {
		return bytes.Count(post(t, s.hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+s.tenant+`"}`), []byte(`"RECEIVER_STATE_UP"`)) == 2
	})
	s.send(scoutHeld)
	waitWithin(t, "the first localizer to be held", time.Minute, func() bool {
		held := heldFiles(t, s.hc, s.tenant, "QUARANTINE_REASON_UNROUTED")
		if len(held) == 1 {
			s.held = held[0]
		}
		return len(held) == 1
	})
	s.activate(`"discardRules":[{"name":"localizers","when":"ImageType[2] == \"LOCALIZER\"","reason":"scouts are not kept"}]`)
	// The receiving side reads its receiver's rules again within a second.
	time.Sleep(1500 * time.Millisecond)
	return s
}

// file is where the site keeps a corpus file to send.
func (s *dropSite) file(name string) string { return filepath.Join(s.dir, name) }

// send sends corpus files to the receiver with storescu, each answered
// Success.
func (s *dropSite) send(names ...string) {
	s.t.Helper()
	paths := make([]string, len(names))
	for i, n := range names {
		paths[i] = s.file(n)
	}
	sendFiles(s.t, s.scu, s.port, paths...)
}

// activate makes a rule set of the receiver with the fields given and
// activates it.
func (s *dropSite) activate(rules string) {
	s.t.Helper()
	var made struct {
		RuleSet struct {
			Version int `json:"version"`
		} `json:"ruleSet"`
	}
	if err := json.Unmarshal(post(s.t, s.hc, "/nopacs.v1.RouteService/CreateRuleSet",
		`{"tenant":"`+s.tenant+`","receiver":"ct","ruleSet":{`+rules+`}}`), &made); err != nil {
		s.t.Fatal(err)
	}
	post(s.t, s.hc, "/nopacs.v1.RouteService/ActivateRuleSet",
		`{"tenant":"`+s.tenant+`","receiver":"ct","version":`+strconv.Itoa(made.RuleSet.Version)+`}`)
}

// dropped is the number of files the receiver's discard rules are counted to
// have dropped.
func (s *dropSite) dropped() string {
	s.t.Helper()
	var hits struct {
		Hits []struct {
			Rule  string `json:"rule"`
			Files string `json:"files"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(post(s.t, s.hc, "/nopacs.v1.RouteService/GetRouteHits", `{"tenant":"`+s.tenant+`","receiver":"ct"}`), &hits); err != nil {
		s.t.Fatal(err)
	}
	for _, h := range hits.Hits {
		if h.Rule == "localizers" {
			return h.Files
		}
	}
	return "0"
}

// TestADiscardRuleOverDIMSE guards the way of a dropped file through a real
// server fed by dcmtk's storescu, which is answered Success for every file
// (PS3.4 B.2.3 gives no status for one taken and not kept). Of a localizer
// and an axial image sent together the image is archived and the localizer is
// nowhere: no file of the storage, the incoming area or the database and no line of
// the log names it. It is counted once, with one audit entry that names the
// rule and its reason. A localizer that waited in quarantine and is released
// by a person is archived, though the rule holds for it. A study of
// localizers alone makes no reception.
func TestADiscardRuleOverDIMSE(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process and dcmtk; left out under -short")
	}
	s := newDropSite(t)
	s.send(scoutDropped, axialKept)
	waitWithin(t, "the image to be archived", time.Minute, func() bool {
		return total(patientCounts(t, s.hc, s.tenant)) == 1
	})
	if got := s.dropped(); got != "1" {
		t.Errorf("%s files counted dropped, want 1", got)
	}
	gone, kept := uidOfFile(t, scoutDropped), uidOfFile(t, axialKept)
	if at := s.naming(gone); len(at) != 0 {
		t.Errorf("the dropped instance is named in %v", at)
	}
	if len(s.naming(kept)) == 0 {
		t.Error("the archived instance is named in no file: the search reads nothing it should")
	}
	if strings.Contains(s.child.logText(), gone) {
		t.Error("the server's log names the dropped instance")
	}
	if at := s.naming(uidOfFile(t, scoutHeld)); !slices.ContainsFunc(at, func(p string) bool { return strings.HasPrefix(p, filepath.Join(s.dataDir, "incoming")) }) {
		t.Errorf("the file in quarantine is found in %v, not in the incoming area: the search does not read it", at)
	}
	var audit struct {
		Entries []struct {
			Method  string            `json:"method"`
			Reason  string            `json:"reason"`
			Details map[string]string `json:"details"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(post(t, s.hc, "/nopacs.v1.AuditService/ListAuditEntries", `{"scope":{"tenant":"`+s.tenant+`"},"pageSize":1000}`), &audit); err != nil {
		t.Fatal(err)
	}
	entries := 0
	for _, e := range audit.Entries {
		if e.Method != "reception.files_dropped" {
			continue
		}
		entries++
		if e.Details["rule"] != "localizers" || e.Reason != "scouts are not kept" || e.Details["files"] != "1" {
			t.Errorf("the audit entry says %q, %v", e.Reason, e.Details)
		}
	}
	if entries != 1 {
		t.Errorf("%d audit entries of dropped files, want 1", entries)
	}

	post(t, s.hc, "/nopacs.v1.QuarantineService/ReleaseQuarantinedFile", `{"tenant":"`+s.tenant+`","id":"`+s.held+`","mode":"RELEASE_MODE_AS_IS","storage":"main"}`)
	waitWithin(t, "the released localizer to be archived", time.Minute, func() bool {
		return total(patientCounts(t, s.hc, s.tenant)) == 2
	})
	if got := s.dropped(); got != "1" {
		t.Errorf("after the release %s files are counted dropped, want 1", got)
	}

	before := s.receptions()
	s.send(scoutDropped)
	waitWithin(t, "the localizer sent alone to be counted", time.Minute, func() bool { return s.dropped() == "2" })
	if after := s.receptions(); after != before {
		t.Errorf("a localizer sent alone made a reception: %d, then %d", before, after)
	}
}

// TestACommitmentFailsADroppedInstance guards that nobody deletes their copy
// of a file the archive dropped: asked by pynetdicom about the archived
// image and the dropped localizer, the archive commits the first and reports
// the second failed with 0112H, No such object instance (PS3.4 J.3.3).
func TestACommitmentFailsADroppedInstance(t *testing.T) {
	python := os.Getenv(pythonCommitEnv)
	if python == "" {
		t.Skip(pythonCommitEnv + " is not set; `make check-commitment` runs this check with pynetdicom")
	}
	s := newDropSite(t)
	s.send(scoutDropped, axialKept)
	waitWithin(t, "the image to be archived", time.Minute, func() bool {
		return total(patientCounts(t, s.hc, s.tenant)) == 1
	})
	spec, err := json.Marshal(map[string]any{"host": "127.0.0.1", "port": s.port, "aet": "ARCHIVE", "storer": "STORESCU",
		"files": []string{s.file(scoutDropped), s.file(axialKept)},
		"requests": map[string]any{"both": map[string]any{"calling": "MODALITY", "on": "new", "report_port": s.reports,
			"references": []string{scoutDropped, axialKept}, "wait": 150}}})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, s.file("spec.json"), spec)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, python, "-I", filepath.Join("..", "..", "scripts", "check", "commitment-scu.py"), "ask", s.file("spec.json"), "both").Output() //nolint:gosec // G204: the operator's interpreter.
	if err != nil {
		t.Fatalf("the request: %v\n%s", err, out)
	}
	var a commitAnswer
	if err := json.Unmarshal(out, &a); err != nil || a.Report == nil {
		t.Fatalf("the request answered %s: %v", out, err)
	}
	gone, kept := uidOfFile(t, scoutDropped), uidOfFile(t, axialKept)
	r := a.Report
	if r.EventType != 2 || len(r.Committed) != 1 || r.Committed[0][1] != kept || len(r.Failed) != 1 || r.Failed[0][1] != gone || r.Failed[0][2] != float64(0x0112) {
		t.Errorf("the report: event type %d, committed %v, failed %v; want %s committed and %s failed 0112H", r.EventType, r.Committed, r.Failed, kept, gone)
	}
}

// receptions is the number of receptions the tenant has.
func (s *dropSite) receptions() int {
	s.t.Helper()
	return bytes.Count(post(s.t, s.hc, "/nopacs.v1.ReceptionService/ListReceptions", `{"tenant":"`+s.tenant+`"}`), []byte(`"step"`))
}

// naming returns the files of the data directory and of the storage that
// hold the text, or have it in their name.
func (s *dropSite) naming(text string) []string {
	s.t.Helper()
	at := found(s.t, filepath.Dir(s.dataDir), text)
	ctx, cancel := context.WithTimeout(s.t.Context(), time.Minute)
	defer cancel()
	for _, dir := range []string{s.dataDir, s.storage} {
		// grep answers 1 for no match, and leaves out what it cannot read.
		out, _ := exec.CommandContext(ctx, "find", dir, "-type", "f", "-exec", "grep", "-l", "-a", "-F", text, "{}", "+").Output() //nolint:gosec // G204: the system's tools over the test's own directories.
		at = append(at, strings.Fields(string(out))...)
	}
	slices.Sort(at)
	return slices.Compact(at)
}

// total is the instances of all patients.
func total(counts map[string]int) int {
	n := 0
	for _, c := range counts {
		n += c
	}
	return n
}
