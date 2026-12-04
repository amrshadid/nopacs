// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// rowsNamed makes rows whose first cell is each name given.
func rowsNamed(names ...string) []row {
	out := make([]row, len(names))
	for i, n := range names {
		out[i] = row{cells: []string{n}}
	}
	return out
}

// numbered is the names r1 to rn.
func numbered(from, to int) []string {
	var out []string
	for i := from; i <= to; i++ {
		out = append(out, fmt.Sprintf("r%d", i))
	}
	return out
}

// TestRefreshOfTheFirstPageKeepsEveryLoadedRow guards a refresh of a list
// with more than one page loaded: a row that came in at the top pushes the
// first page's last row onto the rows kept instead of out of sight, and a row
// that went away leaves no row twice.
func TestRefreshOfTheFirstPageKeepsEveryLoadedRow(t *testing.T) {
	old := rowsNamed(numbered(1, 150)...)
	added := mergeFirstPage(rowsNamed(append([]string{"new"}, numbered(1, pageSize-1)...)...), old)
	if len(added) != 151 || added[pageSize].cells[0] != fmt.Sprintf("r%d", pageSize) {
		t.Errorf("a row added at the top lost a row: %d rows, row %d is %v", len(added), pageSize, added[min(pageSize, len(added)-1)].cells)
	}
	page := append(numbered(1, 4), numbered(6, pageSize+1)...)
	removed := mergeFirstPage(rowsNamed(page...), old)
	seen := map[string]int{}
	for _, r := range removed {
		seen[r.cells[0]]++
	}
	for k, n := range seen {
		if n > 1 {
			t.Errorf("row %s is shown %d times after a row went away", k, n)
		}
	}
	if len(removed) != 149 {
		t.Errorf("a row removed gives %d rows, want 149", len(removed))
	}
}

// TestNodesFollowHealthEventsWithASlowTimer guards the nodes list's refresh:
// it follows only the health events of receivers and senders, and while that
// stream is open a slower timer still reads the rows, since the stream does
// not bring what the other events change (last activity, a node someone
// added); an unfiltered stream, which brings everything, stops the timer.
func TestNodesFollowHealthEventsWithASlowTimer(t *testing.T) {
	r := newRig(t, 120, 40, addPeers)
	r.key("1", "enter", "N")
	l := r.m.top().(listScreen)
	if l.watch != "lab1" || len(l.watchTypes) != 2 || l.watchTypes[0] != v1.EventType_EVENT_TYPE_RECEIVER_HEALTH {
		t.Fatalf("the nodes list does not follow its nodes' health: %q %v", l.watch, l.watchTypes)
	}
	if got := slowRefresh(r.m.c); got < 30*time.Second {
		t.Errorf("the slow timer of a filtered stream is %s, want at least 30s", got)
	}
	armed := armTimers(r)
	l.following, l.ticking = true, true
	r.m.stack[len(r.m.stack)-1] = l
	before := r.calls("ListReceivers")
	r.send(tickMsg{to: l.id})
	if got := r.calls("ListReceivers") - before; got != 1 {
		t.Errorf("a tick with a filtered stream open read the receivers %d times, want 1", got)
	}
	if *armed != 1 || !r.m.top().(listScreen).ticking {
		t.Errorf("the slow timer was not armed again with a filtered stream open: %d armed", *armed)
	}

	l = r.m.top().(listScreen)
	l.watchTypes, l.loading = nil, false
	r.m.stack[len(r.m.stack)-1] = l
	*armed = 0
	before = r.calls("ListReceivers")
	r.send(tickMsg{to: l.id})
	if got := r.calls("ListReceivers") - before; got != 0 || *armed != 0 || r.m.top().(listScreen).ticking {
		t.Errorf("a tick with an unfiltered stream open read %d times and armed %d timers, want none", got, *armed)
	}
	r.send(deliverMsg{to: l.id, msg: streamEndedMsg{}})
	if *armed == 0 || !r.m.top().(listScreen).ticking {
		t.Errorf("the timer did not come back when the stream ended")
	}
}

// TestWebhooksKeepASlowTimerWhileFollowing guards the webhook list: its
// stream brings only health changes, so a tick with it open still reads the
// webhooks (failure counts, next attempts, one someone added).
func TestWebhooksKeepASlowTimerWhileFollowing(t *testing.T) {
	r := newRig(t, 120, 40, addPeers)
	r.key("1", "enter", "W")
	l := r.m.top().(listScreen)
	if len(l.watchTypes) == 0 {
		t.Fatal("the webhook list follows every event; this test guards a filtered one")
	}
	armed := armTimers(r)
	l.following, l.ticking, l.loading = true, true, false
	r.m.stack[len(r.m.stack)-1] = l
	before := r.calls("ListWebhooks")
	r.send(tickMsg{to: l.id})
	if got := r.calls("ListWebhooks") - before; got != 1 || *armed != 1 {
		t.Errorf("a tick with the stream open read the webhooks %d times and armed %d timers, want 1 and 1", got, *armed)
	}
}

// TestNodeOpensItsOwnReceptionsAndJobs guards w on a node: the server is asked
// for that receiver's receptions or that sender's jobs, not the first page of
// all of them narrowed here.
func TestNodeOpensItsOwnReceptionsAndJobs(t *testing.T) {
	r := newRig(t, 120, 40, receptionSetup)
	r.key("1", "enter", "N", "w")
	r.expect("Receptions of lab1 by scanner1", "$ nopacs reception list lab1 --receiver scanner1")
	var rq v1.ListReceptionsRequest
	lastRequest(t, r, "ListReceptions", &rq)
	if rq.GetReceiver() != "scanner1" {
		t.Errorf("the receptions were not asked for by receiver: %v", &rq)
	}
	r.key("esc", "end", "w")
	r.expect("Jobs of lab1 to pacs1")
	var jq v1.ListJobsRequest
	lastRequest(t, r, "ListJobs", &jq)
	if jq.GetSender() != "pacs1" {
		t.Errorf("the jobs were not asked for by sender: %v", &jq)
	}
}
