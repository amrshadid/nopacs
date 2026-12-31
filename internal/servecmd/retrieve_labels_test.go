// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/testkit"
)

// mrSmallStudyUID is the Study Instance UID of MR_small.dcm, an original one.
const mrSmallStudyUID = "1.3.6.1.4.1.5962.1.2.4.20040826185059.5457"

// startDcmqrscp starts dcmtk's dcmqrscp, a node that is not nopacs, holding
// the corpus files named, and returns its port. It needs dcmtk (NOPACS_DCMTK,
// docs/develop/testing.md).
func startDcmqrscp(t *testing.T, files ...string) int {
	t.Helper()
	dir := os.Getenv(dcmtkEnv)
	if dir == "" {
		testkit.NoDcmtk(t, dcmtkEnv+" names no dcmtk; the outside check is skipped")
	}
	work := t.TempDir()
	store := filepath.Join(work, "db")
	if err := os.Mkdir(store, 0o700); err != nil {
		t.Fatal(err)
	}
	index := []string{store}
	for _, name := range files {
		file := filepath.Join(work, name)
		writeTestFile(t, file, testdata(t, name))
		index = append(index, file)
	}
	if out, err := exec.CommandContext(t.Context(), filepath.Join(dir, "dcmqridx"), index...).CombinedOutput(); err != nil { //nolint:gosec // G204: a test's own tool and files.
		t.Fatalf("dcmqridx: %v: %s", err, out)
	}
	port := freePort(t)
	cfg := filepath.Join(work, "dcmqrscp.cfg")
	writeTestFile(t, cfg, fmt.Appendf(nil, "NetworkTCPPort = %d\nMaxPDUSize = 16384\nMaxAssociations = 4\n"+
		"HostTable BEGIN\nHostTable END\nVendorTable BEGIN\nVendorTable END\n"+
		"AETable BEGIN\nPEER %s RW (10, 64mb) ANY\nAETable END\n", port, store))
	cmd := exec.Command(filepath.Join(dir, "dcmqrscp"), "-c", cfg) //nolint:gosec,noctx // G204: a test's own tool, ended by the cleanup below.
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	waitWithin(t, "dcmqrscp to listen", 10*time.Second, func() bool {
		c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 200*time.Millisecond)
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	})
	return port
}

// TestPullUnderGivenLabels guards "nopacs node retrieve --labels" against the
// real server and a node that is not nopacs, dcmtk's dcmqrscp, pulled by C-GET
// (PS3.4 C.4.3) into a receiver that de-identifies: refused while the receiver
// takes no given labels; then each study is archived under the labels of its
// own line, and one whose label repeats its patient's name goes to quarantine,
// so no study of that label is archived; the same file again changes nothing,
// and other labels are refused by the line. No answer and no log holds an
// original Study Instance UID, and no log the label that names the patient.
func TestPullUnderGivenLabels(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process and dcmqrscp; left out under -short")
	}
	port := startDcmqrscp(t, "CT_small.dcm", "MR_small.dcm")
	s := newUploadSite(t)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the jobs: %s\nthe server's log:\n%s", post(t, s.hc, "/nopacs.v1.JobService/ListJobs", `{"tenant":"`+s.tenant+`"}`), s.child.logText())
		}
	})
	post(t, s.hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"sender.destinations","scope":{"installation":{}},"value":"127.0.0.1"}}`)
	post(t, s.hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+s.tenant+`","receiver":{"name":"pulled","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","profile":{"name":"research","version":1},"job":{}}}`)
	post(t, s.hc, "/nopacs.v1.NodeService/CreateNode", `{"tenant":"`+s.tenant+`","node":{"name":"pacs","receiver":"pulled","dimse":{"host":"127.0.0.1","port":`+
		strconv.Itoa(port)+`,"calledAeTitle":"PEER","callingAeTitle":"NOPACS","method":"NODE_RETRIEVE_METHOD_GET"}}}`)
	key, keyID := s.makeKey()
	post(t, s.hc, "/nopacs.v1.AccessService/SetGrant", `{"keyId":"`+keyID+`","scope":{"tenant":"`+s.tenant+`"},"role":"ROLE_OPERATOR"}`)

	var said strings.Builder
	file := filepath.Join(shortDir(t), "labels.csv")
	pull := func(rows string, args ...string) (int, string) {
		t.Helper()
		writeTestFile(t, file, []byte("\ufeffstudy_instance_uid,patient_label,study_label\r\n"+rows))
		code, out, errOut := s.cliAs(key, append([]string{"node", "retrieve", s.tenant, "pacs", "--labels", file, "--reason", "trial intake"}, args...)...)
		t.Logf("nopacs node retrieve %v: exit %d\n%s%s", args, code, out, errOut)
		said.WriteString(out + errOut)
		return code, out + errOut
	}
	rows := ctSmallStudyUID + ",cohort-007,baseline-1\r\n" + mrSmallStudyUID + ",cohort-008,compressedsamples-7\r\n"
	if code, out := pull(rows); code == 0 || !strings.Contains(out, "accept_given_labels") {
		t.Fatalf("a receiver that takes no labels: exit %d: %s", code, out)
	}
	post(t, s.hc, "/nopacs.v1.ReceiverService/UpdateReceiver",
		`{"tenant":"`+s.tenant+`","receiver":{"name":"pulled","acceptGivenLabels":true},"updateMask":"acceptGivenLabels"}`)
	pull(rows, "--dry-run")
	if code, out := pull(rows); code != 0 || !strings.Contains(out, "2 of them will be archived under the labels given") {
		t.Fatalf("the pull: exit %d: %s", code, out)
	}
	s.waitJobsEnded()
	s.waitHeld("QUARANTINE_REASON_RESIDUAL_VALUE")
	want := []string{"cohort-007/baseline-1"}
	waitWithin(t, "the labeled study", time.Minute, func() bool { return len(s.studiesOf()) > 0 })
	if got := s.studiesOf(); !slices.Equal(got, want) || s.instanceCount() != 1 {
		t.Fatalf("the catalog holds %v and %d instances, want %v and 1", got, s.instanceCount(), want)
	}

	if code, out := pull(ctSmallStudyUID+",cohort-007,baseline-1\r\n", "--wait"); code != 0 {
		t.Errorf("the same labels again: exit %d: %s", code, out)
	}
	if code, out := pull(ctSmallStudyUID + ",cohort-009,\r\n"); code == 0 || !strings.Contains(out, "labels.csv line 2: ") || !strings.Contains(out, "does not relabel a study") {
		t.Errorf("other labels for the archived study: exit %d: %s", code, out)
	}
	if got := s.studiesOf(); !slices.Equal(got, want) || s.instanceCount() != 1 {
		t.Errorf("after the repeats the catalog holds %v and %d instances, want %v and 1", got, s.instanceCount(), want)
	}
	log := s.child.logText()
	for _, v := range []string{ctSmallStudyUID, mrSmallStudyUID} {
		if strings.Contains(log+said.String(), v) {
			t.Errorf("an answer or the log holds the original UID %s", v)
		}
	}
	if strings.Contains(strings.ToLower(log), "compressedsamples") {
		t.Error("the log holds the label that names the patient")
	}
}

// waitJobsEnded waits until no job of the tenant is queued or running.
func (s *stowSite) waitJobsEnded() {
	s.t.Helper()
	// The jobs of a tenant just made start at the server's next look for new
	// tenants, up to half a minute away.
	waitWithin(s.t, "the jobs to end", 2*time.Minute, func() bool {
		got := string(post(s.t, s.hc, "/nopacs.v1.JobService/ListJobs", `{"tenant":"`+s.tenant+`"}`))
		return !strings.Contains(got, "JOB_STATE_QUEUED") && !strings.Contains(got, "JOB_STATE_RUNNING")
	})
}
