package tui

import (
	"fmt"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// openScans opens the scans of the newest session of lab1's first subject on
// a key rig.
func openScans(r *rig) {
	r.t.Helper()
	r.key("enter", "enter", "c", "enter", "enter")
	r.expect("Scans of sub-u7ltdkd4/ses-k9w0p4ra")
}

// TestLinksOfAScanJoinTheServersAddress guards L on a scan's row at three
// sizes: the links are asked for the scan, each is shown whole, joined to the
// address the program called, with when they end and what holding one means;
// the command shown names the scan and never a link.
func TestLinksOfAScanJoinTheServersAddress(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newKeyRig(t, w, h, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, addLab)
		openScans(r)
		r.key("L")
		r.expect("Links of sub-u7ltdkd4/ses-k9w0p4ra/scan-f1abc", "Ends", "2026-11-17 15:15", "hand it only to")
		var req v1.MakeLinksRequest
		lastRequest(t, r, "MakeLinks", &req)
		if req.GetTenant() != "lab1" || req.GetScanLabel() != "scan-f1abc" || req.GetInstanceId() != "" {
			t.Errorf("the links asked %v", &req)
		}
		joined := strings.ReplaceAll(r.whole(), "\n", "")
		base := r.m.c.client.Base()
		if !strings.Contains(joined, base+"/tenants/lab1/instances/sub-u7ltdkd4/ses-k9w0p4ra/scan-f1abc/") || !strings.Contains(joined, "?link=fake") {
			t.Errorf("a link is not joined to %s:\n%s", base, r.whole())
		}
		hint := r.lines()[h-3]
		if !strings.Contains(hint, "nopacs link lab1 sub-u7ltdkd4/ses-k9w0p4ra/scan-f1abc") || strings.Contains(hint, "link=") {
			t.Errorf("the command shown is %q", hint)
		}
	})
}

// TestLinkOfAnInstanceIsCopied guards L on an instance's row: the link of
// that one instance, and the clipboard is given the first link whole (OSC
// 52).
func TestLinkOfAnInstanceIsCopied(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, addLab)
	openScans(r)
	r.key("enter")
	r.expect("Instances of scan-f1abc")
	r.key("L")
	r.expect("Link of instance")
	var req v1.MakeLinksRequest
	lastRequest(t, r, "MakeLinks", &req)
	if req.GetInstanceId() == "" {
		t.Fatalf("an instance's link asked for the whole scan: %v", &req)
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
// instances of a scan archived as received, its row on the scans list saying
// why without a call.
func TestLinksNotOfferedWhereTheServerRefuses(t *testing.T) {
	r := newRig(t, 120, 40, addLab)
	r.key("1", "enter", "c", "enter", "enter")
	helpOf(r, "Scans of sub-u7ltdkd4/ses-k9w0p4ra")
	r.refuse("copy link")

	r = newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, maskedKeySetup(func(f *fakeserver.Server) {
		addLab(f)
		f.AddScan("lab1", &v1.Scan{SubjectLabel: "sub-u7ltdkd4", SessionLabel: "ses-k9w0p4ra", Label: "scan-asrx", ValuesWithheld: true, InstanceCount: 1,
			ArchiveTime: timestamp(-1)}, mrInstance("scan-asrx", 1))
	}))
	openScans(r)
	for range 4 {
		if strings.Contains(selectedLine(r), "scan-asrx") {
			break
		}
		r.key("down")
	}
	r.key("L")
	r.expect("no link: a masked key makes none for a scan archived as received")
	if r.calls("MakeLinks") != 0 {
		t.Error("a link was asked for a scan the server refuses")
	}
	r.key("enter")
	r.expect("Instances of scan-asrx")
	helpOf(r, "Instances of scan-asrx")
	r.refuse("copy link")
}
