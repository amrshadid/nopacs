// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// streamDeadline is the default deadline the server of the test below is
// started with, in place of the contract's 30 seconds, so a stream it ends
// at its deadline is seen in seconds. Every other call the test makes must
// end within it too, making a tenant and its database among them, which a
// loaded machine does not do in one second.
const streamDeadline = 5 * time.Second

// queuedJob archives a corpus file into a new site whose server ends every
// call without its own deadline after streamDeadline, adds a stopped
// sender (whose jobs wait, queued, until it is enabled) and returns the
// site and the archived patient's label.
func queuedJobSite(t *testing.T) (*stowSite, string) {
	t.Helper()
	s := newSTOWSite(t, 1<<20, "--default-deadline", streamDeadline.String())
	if status, body := s.store(s.key, "studies/"+ctStudyUID, stowPart{file: ctStudy[0]}); status != http.StatusOK {
		t.Fatalf("store: %d %s", status, body)
	}
	if n := s.waitArchived(); n != 1 {
		t.Fatalf("archived %d, want 1", n)
	}
	post(t, s.hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"sender.destinations","scope":{"installation":{}},"value":"127.0.0.1"}}`)
	post(t, s.hc, "/nopacs.v1.SenderService/CreateSender", `{"tenant":"`+s.tenant+`","sender":{"name":"peer","enabled":false,`+
		`"dimse":{"host":"127.0.0.1","port":`+strconv.Itoa(freePort(t))+`,"calledAeTitle":"PEER","callingAeTitle":"NOPACS"}}}`)
	var patients struct {
		Patients []struct {
			Label string `json:"label"`
		} `json:"patients"`
	}
	if err := json.Unmarshal(post(t, s.hc, "/nopacs.v1.CatalogService/ListPatients", `{"tenant":"`+s.tenant+`"}`), &patients); err != nil || len(patients.Patients) != 1 {
		t.Fatalf("patients: %v %+v", err, patients)
	}
	return s, patients.Patients[0].Label
}

// cancelAfter cancels the site's one job in progress once d has passed,
// as a person would while a command follows it.
func cancelAfter(t *testing.T, s *stowSite, d time.Duration) {
	t.Helper()
	done := make(chan struct{})
	t.Cleanup(func() { <-done })
	go func() {
		defer close(done)
		time.Sleep(d)
		var list struct {
			Jobs []struct {
				ID string `json:"id"`
			} `json:"jobs"`
		}
		for range 100 {
			_ = json.Unmarshal(post(t, s.hc, "/nopacs.v1.JobService/ListJobs", `{"tenant":"`+s.tenant+`","inProgress":true}`), &list)
			if len(list.Jobs) == 1 {
				post(t, s.hc, "/nopacs.v1.JobService/CancelJob", `{"tenant":"`+s.tenant+`","id":"`+list.Jobs[0].ID+`"}`)
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Error("no job in progress to cancel")
	}()
}

// TestJobWatchOutlastsTheStreamDeadline guards "job watch" and "job create
// --wait" on the real server, whose other calls end at a short default
// deadline: each follows the job for twice that deadline until the
// job ends, and says how it ended (exit 1, canceled) rather than the
// stream's end.
func TestJobWatchOutlastsTheStreamDeadline(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process; left out under -short")
	}
	s, patient := queuedJobSite(t)
	// No deadline on the commands' context, as a person's run has none: a
	// deadline would go with each stream and the server would keep to it
	// instead of its own.
	ctx := t.Context()

	code, out, errOut := nopacs(ctx, s.dataDir, "job", "create", s.tenant, "--sender", "peer", patient, "--json")
	var made struct {
		Job struct {
			ID string `json:"id"`
		} `json:"job"`
	}
	if err := json.Unmarshal([]byte(out), &made); code != 0 || err != nil || made.Job.ID == "" {
		t.Fatalf("job create: %d %s %s", code, out, errOut)
	}
	follow := 2 * streamDeadline
	cancelAfter(t, s, follow)
	start := time.Now()
	code, out, errOut = nopacs(ctx, s.dataDir, "job", "watch", s.tenant, made.Job.ID)
	if took := time.Since(start); code != 1 || errOut != "nopacs: job "+made.Job.ID+" ended canceled\n" || took < follow ||
		!strings.Contains(out, "canceled") {
		t.Fatalf("job watch over %s: exit %d after %s\nstdout:\n%s\nstderr:\n%s", follow, code, took, out, errOut)
	}

	cancelAfter(t, s, follow)
	start = time.Now()
	code, out, errOut = nopacs(ctx, s.dataDir, "job", "create", s.tenant, "--sender", "peer", patient, "--wait")
	if took := time.Since(start); code != 1 || !strings.HasSuffix(errOut, " ended canceled\n") || took < follow ||
		!strings.Contains(out, "queued") {
		t.Fatalf("job create --wait over %s: exit %d after %s\nstdout:\n%s\nstderr:\n%s", follow, code, took, out, errOut)
	}
}

// TestWatchWithNoDeadlineOutlastsTheDefault guards a watch of the event
// feed whose client sends no deadline, on the real server: it is not ended
// at the default deadline of other calls, as the contract of Watch says, so
// a follower is not cut and logged as failed every time that deadline
// passes. The stream is read for twice that deadline and must still
// be open.
func TestWatchWithNoDeadlineOutlastsTheDefault(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process; left out under -short")
	}
	s := newSTOWSite(t, 1<<20, "--default-deadline", streamDeadline.String())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	payload := []byte(`{"scope":{"installation":{}},"resume":true}`)
	frame := append([]byte{0, 0, 0, 0, 0}, payload...)
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(payload))) //nolint:gosec // G115: a short constant body.
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://local/nopacs.v1.MonitorService/Watch", bytes.NewReader(frame))
	req.Header.Set("Content-Type", "application/connect+json")
	req.Header.Set("Connect-Protocol-Version", "1")
	// A client of its own, with no Connect-Timeout-Ms and no timeout: the
	// site's client sends a deadline with every call.
	hc := socketClient(s.dataDir)
	hc.Timeout = 0
	res, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("Watch: %d", res.StatusCode)
	}
	ended := make(chan string, 1)
	keptAlive := make(chan struct{})
	go func() {
		rd := bufio.NewReader(res.Body)
		for first := true; ; first = false {
			var head [5]byte
			if _, err := io.ReadFull(rd, head[:]); err != nil {
				ended <- "read: " + err.Error()
				return
			}
			msg := make([]byte, binary.BigEndian.Uint32(head[1:]))
			if _, err := io.ReadFull(rd, msg); err != nil {
				ended <- "read: " + err.Error()
				return
			}
			if head[0]&2 != 0 {
				ended <- "end of stream: " + string(msg)
				return
			}
			if first && bytes.Contains(msg, []byte(`"keepAlive"`)) {
				close(keptAlive)
			}
		}
	}()
	// The stream opens with a keep-alive, so a stream that hangs after its
	// headers is not taken for one kept open.
	select {
	case why := <-ended:
		t.Fatalf("a watch with no deadline ended before its first message: %s", why)
	case <-keptAlive:
	case <-time.After(30 * time.Second):
		t.Fatal("no keep-alive opened the watch")
	}
	open := 2 * streamDeadline
	select {
	case why := <-ended:
		t.Fatalf("a watch with no deadline ended before %s: %s", open, why)
	case <-time.After(open):
	}
}
