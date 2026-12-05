// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/stow"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestReasonTokensAreTheServers guards the copy of the server's header name
// and refusal tokens this client keeps, so a renamed token cannot leave the
// upload waiting out a full disk.
func TestReasonTokensAreTheServers(t *testing.T) {
	if refusalReasonHeader != stow.RefusalReasonHeader {
		t.Errorf("header %q, the server's is %q", refusalReasonHeader, stow.RefusalReasonHeader)
	}
	if reasonStorageNearlyFull != string(tenant.GateStorageNearlyFull) || reasonIncomingNearlyFull != string(tenant.GateIncomingNearlyFull) {
		t.Errorf("tokens %q %q, the server's are %q %q", reasonStorageNearlyFull, reasonIncomingNearlyFull, tenant.GateStorageNearlyFull, tenant.GateIncomingNearlyFull)
	}
}

// TestSendStopsAtOnceForADiskBelowItsReserve guards the end of an upload
// whose server says (Nopacs-Refusal-Reason) that its storage or incoming
// area is below the free-space reserve: one request, no wait, a
// Precondition error that says what to do, every file not sent. A 503 for
// any other reason is still waited out.
func TestSendStopsAtOnceForADiskBelowItsReserve(t *testing.T) {
	for reason, want := range map[string]string{
		"storage_nearly_full":  "the archive's storage is below its free-space reserve; free space or raise the reserve, then run the upload again",
		"incoming_nearly_full": "the archive's incoming area is below its free-space reserve; free space or raise the reserve, then run the upload again",
	} {
		dir := t.TempDir()
		copyCorpus(t, dir, "CT_small.dcm", "MR_small.dcm")
		p := planOf(t, dir)
		f := newFakeSTOW(t)
		asked := 0
		f.answer = func(_ int, parts []stowPart, w http.ResponseWriter, _ *http.Request) bool {
			if parts != nil {
				return false
			}
			asked++
			w.Header().Set("Retry-After", "60")
			w.Header().Set(refusalReasonHeader, reason)
			http.Error(w, "below its reserve", http.StatusServiceUnavailable)
			return true
		}
		ws := &waits{}
		o := SendOptions{Parallel: 1}
		o.test.wait = ws.wait
		sent, err := Send(t.Context(), f.store(t), p, o)
		if fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: error %v (kind %v), want %q", reason, err, fault.KindOf(err), want)
		}
		if got := outcomes(p, sent); strings.Count(got, "=not_sent") != 2 {
			t.Errorf("%s: outcomes %s", reason, got)
		}
		if ws.all() != "[]" || asked != 1 {
			t.Errorf("%s: waited %s over %d requests, want no wait and one request", reason, ws.all(), asked)
		}
	}

	dir := t.TempDir()
	copyCorpus(t, dir, "CT_small.dcm")
	p := planOf(t, dir)
	f := newFakeSTOW(t)
	f.answer = func(n int, parts []stowPart, w http.ResponseWriter, _ *http.Request) bool {
		if parts != nil || n > 0 {
			return false
		}
		w.Header().Set("Retry-After", "7")
		w.Header().Set(refusalReasonHeader, "rebuilding")
		http.Error(w, "rebuilding", http.StatusServiceUnavailable)
		return true
	}
	ws := &waits{}
	o := SendOptions{MaxWait: time.Minute}
	o.test.wait = ws.wait
	sent, err := Send(t.Context(), f.store(t), p, o)
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomes(p, sent); got != "CT_small.dcm=stored" || ws.all() != "[7s]" {
		t.Errorf("a rebuild: outcomes %s, waits %s, want stored after [7s]", got, ws.all())
	}
}

// TestRunFollowsTheStudiesStoredBeforeADiskFilled guards the report of an
// upload that stops for a disk below its free-space reserve after some of its
// files were stored: the error is returned, and the receptions of what was
// stored are followed, so their outcome is shown beside it.
func TestRunFollowsTheStudiesStoredBeforeADiskFilled(t *testing.T) {
	p := threeFiles(t)
	full := step{parts: -1, ans: Answer{Status: http.StatusServiceUnavailable, Reason: reasonStorageNearlyFull}}
	st := &scriptedStore{steps: []step{{parts: -1, ans: Answer{Status: http.StatusOK}}, full}}
	var followed []string
	o := RunOptions{Send: SendOptions{MaxParts: 1, Parallel: 1}}
	o.Send.test.wait = (&waits{}).wait
	o.test.follow = func(_ context.Context, _ *client.Client, f FollowOptions) (*Followed, error) {
		followed = f.Studies
		return &Followed{}, nil
	}
	rep, err := Run(t.Context(), nil, st, p, o)
	if fault.KindOf(err) != fault.Precondition {
		t.Fatalf("error %v, want the full disk's", err)
	}
	if rep == nil || len(followed) != 1 || followed[0] != p.Studies[0].UID {
		t.Errorf("followed %v, want the one study stored before the stop", followed)
	}
}
