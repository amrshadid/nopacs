// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// openSeries opens the series of the newest study of lab1's first patient on
// a key rig.
func openSeries(r *rig) {
	r.t.Helper()
	r.key("enter", "enter", "c", "enter", "enter")
	r.expect("Series of pat-u7ltdkd4/stu-k9w0p4ra")
}

// TestLinksOfAScanJoinTheServersAddress guards L on a series' row at three
// sizes: the links are asked for the series, each is shown whole, joined to the
// address the program called, with when they end and what holding one means;
// the command shown names the series and never a link.
func TestLinksOfAScanJoinTheServersAddress(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newKeyRig(t, w, h, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, addLab)
		openSeries(r)
		r.key("L")
		r.expect("Links of pat-u7ltdkd4/stu-k9w0p4ra/ser-f1abc", "Ends", "2026-11-17 15:15", "hand it only to")
		var req v1.MakeLinksRequest
		lastRequest(t, r, "MakeLinks", &req)
		if req.GetTenant() != "lab1" || req.GetSeriesLabel() != "ser-f1abc" || req.GetInstanceId() != "" {
			t.Errorf("the links asked %v", &req)
		}
		joined := strings.ReplaceAll(r.whole(), "\n", "")
		base := r.m.c.client.Base()
		if !strings.Contains(joined, base+"/tenants/lab1/instances/pat-u7ltdkd4/stu-k9w0p4ra/ser-f1abc/") || !strings.Contains(joined, "?link=fake") {
			t.Errorf("a link is not joined to %s:\n%s", base, r.whole())
		}
		hint := r.lines()[h-3]
		if !strings.Contains(hint, "nopacs series link lab1 pat-u7ltdkd4/stu-k9w0p4ra/ser-f1abc") || strings.Contains(hint, "link=") {
			t.Errorf("the command shown is %q", hint)
		}
	})
}

// TestLinkOfAnInstanceIsCopied guards L on an instance's row: the link of
// that one instance, and the clipboard is given the first link whole (OSC
// 52).
func TestLinkOfAnInstanceIsCopied(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, addLab)
	openSeries(r)
	r.key("enter")
	r.expect("Instances of ser-f1abc")
	r.key("L")
	r.expect("Link of instance")
	var req v1.MakeLinksRequest
	lastRequest(t, r, "MakeLinks", &req)
	if req.GetInstanceId() == "" {
		t.Fatalf("an instance's link asked for the whole series: %v", &req)
	}
	s, ok := r.m.top().(linksScreen)
	if !ok || s.set == nil || len(s.set.links) != 1 {
		t.Fatalf("the screen on top is %T with %v", r.m.top(), s.set)
	}
	_, cmd := s.update(r.m.c, linksMsg{set: *s.set})
	if cmd == nil {
		t.Fatal("no clipboard command was made")
	}
	want := r.m.c.client.Base() + s.set.links[0].GetUrl()
	if got := fmt.Sprint(cmd()); got != want {
		t.Errorf("the clipboard was given %q, want %q", got, want)
	}
}

// TestLinksNotOfferedWhereTheServerRefuses guards where L is left out: on the
// local socket, whose operator holds no key; and for a masked key, on the
// instances of a series archived as received, its row on the series list saying
// why without a call.
func TestLinksNotOfferedWhereTheServerRefuses(t *testing.T) {
	r := newRig(t, 120, 40, addLab)
	r.key("1", "enter", "c", "enter", "enter")
	helpOf(r, "Series of pat-u7ltdkd4/stu-k9w0p4ra")
	r.refuse("copy link")

	r = newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, maskedKeySetup(func(f *fakeserver.Server) {
		addLab(f)
		f.AddSeries("lab1", &v1.Series{PatientLabel: "pat-u7ltdkd4", StudyLabel: "stu-k9w0p4ra", Label: "ser-asrx", ValuesWithheld: true, InstanceCount: 1,
			ArchiveTime: timestamp(-1)}, mrInstance("ser-asrx", 1))
	}))
	openSeries(r)
	for range 4 {
		if strings.Contains(selectedLine(r), "ser-asrx") {
			break
		}
		r.key("down")
	}
	r.key("L")
	r.expect("no link: a masked key makes none for a series archived as received")
	if r.calls("MakeLinks") != 0 {
		t.Error("a link was asked for a series the server refuses")
	}
	// The instances of a series archived as received are never listed to a
	// masked key: enter says why and opens no list that could only fail.
	r.key("enter")
	r.expect("no instances list: a masked key is never answered an original value")
	r.refuse("Instances of ser-asrx")
	if r.calls("GetSeriesMetadata") != 0 {
		t.Error("the instances were asked for a series the server refuses a masked key")
	}
}
