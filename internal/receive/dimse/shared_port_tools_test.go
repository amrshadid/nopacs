// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/network"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/receive/supervise"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// marked stores a profile of Annex E's basic profile that writes name into
// InstitutionalDepartmentName, so an archived file says which profile it went
// through, and gives it to the receiver of the same name.
func marked(a *archive, name string) {
	a.t.Helper()
	remove := &v1.ProfileAction{Kind: &v1.ProfileAction_Remove{Remove: &v1.RemoveAction{}}}
	doc := &v1.ProfileDocument{Bases: []string{profile.AnnexE("basic")}, Rules: []*v1.ProfileRule{{Name: "mark",
		Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "InstitutionalDepartmentName"}},
		Action:   &v1.ProfileAction{Kind: &v1.ProfileAction_Set{Set: &v1.SetAction{Value: &v1.SetAction_Constant{Constant: "BY-" + name}}}}}}}
	for _, k := range []string{"Manufacturer", "ManufacturerModelName", "ScanOptions", "ContentLabel"} {
		doc.Rules = append(doc.Rules, &v1.ProfileRule{Name: strings.ToLower(k),
			Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: k}}, Action: remove})
	}
	v, err := profile.New(name, 1, doc, profile.Shipped())
	if err != nil {
		a.t.Fatal(err)
	}
	if _, _, err := a.store.(tenant.Profiles).CreateProfileVersion(a.ctx, tenant.NewProfileVersion{
		Name: name, Source: v.Source(), Expanded: v.ExpandedText(), Checksum: v.Checksum()}, t0, a.audit("p"+name), nil); err != nil {
		a.t.Fatal(err)
	}
	if _, err := a.store.UpdateReceiver(a.ctx, tenant.Receiver{Name: name, Profile: tenant.ProfileRef{Name: name, Version: 1}},
		[]tenant.ReceiverField{tenant.FieldDeidentification}, t0, a.audit("d"+name), nil); err != nil {
		a.t.Fatal(err)
	}
}

// TestDcmtkSendsToTwoProfilesOnOnePort guards the whole way of a file sent to
// one of two receivers on one port, with programs that are not the archive's:
// dcmtk's echoscu is answered by each title and refused for another, and its
// storescu sends a study to each. Each study ends archived by the receiver
// whose title was called, and pydicom reads in every archived file the mark
// of that receiver's own profile, and no patient's name.
func TestDcmtkSendsToTwoProfilesOnOnePort(t *testing.T) {
	py := python(t)
	storescu, echoscu := tool(t, "storescu"), tool(t, "echoscu")
	port := freePort(t)
	receiver := func(name, title string) tenant.Receiver {
		return row(func(r *tenant.Receiver) {
			r.Name, r.DIMSE.AETitle, r.DIMSE.Port, r.DIMSE.BindAddress = name, title, port, "127.0.0.1"
		})
	}
	one, two := receiver("one", "ONE"), receiver("two", "TWO")
	a := newArchive(t, one, func(a *archive, cfg *receive.Config) {
		if _, err := a.store.CreateReceiver(a.ctx, two, t0, a.audit("two"), nil); err != nil {
			t.Fatal(err)
		}
		marked(a, "one")
		marked(a, "two")
		cfg.DeidKeys = func(context.Context) (engine.Keys, error) { return deidKeys, nil }
		cfg.Check = func(n int64) receive.Checker { return check.New(check.Options{MaxFileBytes: n}) }
	})
	ports := dimse.NewPorts()
	var s *started
	for _, r := range []tenant.Receiver{one, two} {
		s = listen(t, r, a.p, nil, func(c *dimse.Config) { c.Ports, c.Tenant = ports, "lab" })
	}
	for title, answered := range map[string]bool{"ONE": true, "TWO": true, "THREE": false} {
		out, err := command(t, echoscu, "-v", "-aet", "SCANNER", "-aec", title, s.host, s.port).CombinedOutput() // #nosec G204 -- the test's own arguments.
		if (err == nil) != answered || (!answered && !strings.Contains(string(out), "Called AE Title Not Recognized")) {
			t.Errorf("echoscu calling %s: %v\n%s", title, err, out)
		}
	}
	study := make([]string, len(studyFiles))
	for i, f := range studyFiles {
		study[i] = corpusPath(f)
	}
	sent := map[string]struct {
		title string
		files []string
	}{"one": {"ONE", study}, "two": {"TWO", []string{corpusPath("MR_small.dcm")}}}
	for _, name := range []string{"two", "one"} {
		args := append([]string{"-aet", "SCANNER", "-aec", sent[name].title, s.host, s.port}, sent[name].files...)
		if out, err := command(t, storescu, args...).CombinedOutput(); err != nil { // #nosec G204 -- the test's own arguments.
			t.Fatalf("storescu to %s: %v\n%s", sent[name].title, err, out)
		}
	}
	read := "import sys, pydicom\nfor p in sys.argv[1:]:\n    d = pydicom.dcmread(p)\n    print(d.get('InstitutionalDepartmentName'), d.PatientIdentityRemoved, str(d.get('PatientName', '')) or '-')\n"
	for _, rc := range a.settle(2) {
		want, ok := sent[rc.Receiver]
		if !ok || rc.State != reception.Done || rc.Counts.FilesArchived != int64(len(want.files)) {
			t.Fatalf("reception %+v, want the %d files sent to %q archived", rc, len(want.files), rc.Receiver)
		}
		var paths []string
		dir := t.TempDir()
		for _, b := range a.archived(rc) {
			paths = append(paths, filepath.Join(dir, fmt.Sprintf("%d.dcm", len(paths))))
			if err := os.WriteFile(paths[len(paths)-1], b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		out, err := command(t, py, append([]string{"-I", "-c", read}, paths...)...).Output()
		if err != nil {
			t.Fatalf("pydicom: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		t.Logf("%s sent to %s; pydicom reads %q", strings.Join(want.files, " "), want.title, lines)
		for _, line := range lines {
			if f := strings.Fields(line); len(f) != 3 || f[0] != "BY-"+rc.Receiver || f[1] != "YES" || strings.Contains(line, "CompressedSamples") {
				t.Errorf("a file of the receiver %s reads %q", rc.Receiver, line)
			}
		}
		if len(lines) != len(want.files) {
			t.Errorf("%d files of %s archived, want %d", len(lines), rc.Receiver, len(want.files))
		}
	}
}

// TestTheSupervisorSharesAPort guards two stored receivers of one port as the
// server runs them: while another program holds the port both are down with
// the address in use, and both come up when it is let go; then a change of
// one's AE title restarts that one alone, an association of the other staying
// open through it, and disabling it leaves the other on the port.
func TestTheSupervisorSharesAPort(t *testing.T) {
	p := newSharedPort(t)
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	p.addr = held.Addr().String()
	receiver := func(name, title, caller string) tenant.Receiver {
		return row(func(r *tenant.Receiver) {
			r.Name, r.DIMSE.AETitle, r.DIMSE.Port, r.DIMSE.BindAddress = name, title, held.Addr().(*net.TCPAddr).Port, "127.0.0.1"
			r.DIMSE.Callers = []tenant.CallerRule{{CallingAETitle: caller}}
		})
	}
	a := newArchive(t, receiver("one", "ONE", "CT"))
	if _, err := a.store.CreateReceiver(a.ctx, receiver("two", "TWO", "MR"), t0, a.audit("two"), nil); err != nil {
		t.Fatal(err)
	}
	sup, err := supervise.New(supervise.Config{
		Tenants: oneTenant{a}, Installation: testkit.Installation{}, Interval: time.Hour, MinBackoff: 10 * time.Millisecond, MaxBackoff: 50 * time.Millisecond,
		StartPipeline: func(context.Context, string, tenant.Pipeline, supervise.Gates) (supervise.Pipeline, error) {
			return a.p, nil
		},
		NewListener: func(spec supervise.ListenerSpec) (supervise.Listener, error) {
			return dimse.New(dimse.Config{Tenant: spec.Tenant, Receiver: spec.Receiver, BindAddress: spec.BindAddress, Sink: spec.Sink, Ports: p.ports,
				Refusal: dimse.Refusal(spec.Refusal), Report: dimse.Report(spec.Report), ReportPort: dimse.ReportPort(spec.ReportPort)})
		},
		OpenStorage: func(context.Context, string, tenant.Pipeline, string) (blob.Store, error) {
			return nil, fault.New(fault.Unavailable, "none")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sup.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Stop(context.Background()) })
	both := func(state tenant.ReceiverState, reason tenant.ReceiverDownReason) func() bool {
		return func() bool {
			for _, name := range []string{"one", "two"} {
				r, err := a.store.Receiver(a.ctx, name)
				if err != nil {
					return false
				}
				if h := sup.Health("lab", r); h.State != state || h.Reason != reason {
					return false
				}
			}
			return true
		}
	}
	waitFor(t, "both receivers of a port that is held to be down", both(tenant.ReceiverDown, tenant.DownAddressInUse))
	_ = held.Close()
	waitFor(t, "both receivers to be up", both(tenant.ReceiverUp, ""))
	stays := p.open("CT", "ONE")
	if _, err := a.store.UpdateReceiver(a.ctx, tenant.Receiver{Name: "two", DIMSE: tenant.DIMSEReceiver{AETitle: "RENAMED"}},
		[]tenant.ReceiverField{tenant.FieldDIMSEAETitle}, t0.Add(time.Minute), a.audit("c"), nil); err != nil {
		t.Fatal(err)
	}
	sup.Poke("lab")
	waitFor(t, "the changed receiver to answer to its new title", func() bool {
		scu, err := call(p.addr, "MR", "RENAMED")
		if err == nil {
			_ = scu.Release(context.Background())
		}
		return err == nil
	})
	if got := p.rejection("MR", "TWO"); got[2] != rjCalledNotKnown {
		t.Errorf("the title before the change is answered %v", got)
	}
	if _, err := a.store.UpdateReceiver(a.ctx, tenant.Receiver{Name: "two"}, []tenant.ReceiverField{tenant.FieldEnabled}, t0.Add(2*time.Minute),
		a.audit("e"), nil); err != nil {
		t.Fatal(err)
	}
	sup.Poke("lab")
	waitFor(t, "the disabled receiver's caller to be a stranger", func() bool {
		scu, err := call(p.addr, "MR", "RENAMED")
		if err == nil {
			_ = scu.Release(context.Background())
		}
		var rj *network.AssociationError
		return errors.As(err, &rj) && rj.Reason == rjCallingNotKnown
	})
	if err := echo(stays); err != nil {
		t.Errorf("the other receiver's association, open through both changes: %v", err)
	}
}
