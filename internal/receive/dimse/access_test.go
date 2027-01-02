// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestTheAccessPolicyNeverRefusesAListedCaller guards the access policy
// written from a receiver's lists: whoever a list admits, by title, by
// range, by both, or by a certificate the policy cannot name, has a rule of
// it, so the second check never turns away a caller the first let in; a
// stranger, a listed title from outside its range, and a rule whose range
// cannot be read have none; and every rule is one the library can match.
func TestTheAccessPolicyNeverRefusesAListedCaller(t *testing.T) {
	d := tenant.DIMSEReceiver{AETitle: "ARCHIVE",
		Callers: []tenant.CallerRule{{CallingAETitle: "CT1"}, {AddressRange: "10.1.0.0/16"}, {CallingAETitle: "MR1", AddressRange: "2001:db8::/32"}},
		QueryRetrieve: &tenant.QueryRetrieve{Find: true, Move: true, Get: true, StudyRoot: true, PatientRoot: true,
			Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", AddressRange: "192.0.2.0/24"}, {CallingAETitle: "WS", CertificateSHA256: "ab"}})},
		Commitment: &tenant.Commitment{Callers: []tenant.CallerRule{{CallingAETitle: "CT2", AddressRange: "192.0.2.0/24"}}},
		Worklist:   &tenant.Worklist{Find: true, MPPS: true, Callers: []tenant.WorklistCaller{{Rule: tenant.CallerRule{CallingAETitle: "US1", AddressRange: "192.0.2.0/24"}}}}}
	p := dimse.AccessPolicy(d)
	if err := p.Check(); err != nil {
		t.Fatalf("the library finds a fault in the policy: %v", err)
	}
	from := func(title, addr string) bool {
		a := netip.MustParseAddr(addr)
		rj, _ := p.Refusal(&network.AssociationRequest{CallingAE: title, CalledAE: "ARCHIVE", RemoteAddr: &net.TCPAddr{IP: a.AsSlice(), Port: 4000}})
		return rj == nil
	}
	for _, title := range []string{"CT1", "CT2", "MR1", "VIEWER", "WS", "US1", "NOBODY"} {
		for _, addr := range []string{"192.0.2.7", "10.1.2.3", "::ffff:10.1.2.3", "2001:db8::7", "198.51.100.1"} {
			a, cert := netip.MustParseAddr(addr), "ab"
			_, worklists := d.Worklist.Admits(title, a, cert)
			listed := d.Admits(title, a) || d.QueryRetrieve.Admits(title, a, cert) || d.Commitment.Admits(title, a, cert) || worklists
			if got := from(title, addr); got != listed {
				t.Errorf("%s from %s: the policy admits %v, the receiver's lists %v", title, addr, got, listed)
			}
		}
	}
	if rj, _ := dimse.AccessPolicy(tenant.DIMSEReceiver{Callers: []tenant.CallerRule{{CallingAETitle: "CT1", AddressRange: "not a range"}}}).Refusal(
		&network.AssociationRequest{CallingAE: "CT1", CalledAE: "ARCHIVE", RemoteAddr: &net.TCPAddr{IP: net.ParseIP("192.0.2.7"), Port: 4000}}); rj == nil {
		t.Error("a rule whose range cannot be read admits a caller from anywhere")
	}
	if rj, _ := dimse.AccessPolicy(tenant.DIMSEReceiver{AnyCaller: true}).Refusal(
		&network.AssociationRequest{CallingAE: "ANY", CalledAE: "ARCHIVE", RemoteAddr: &net.TCPAddr{IP: net.ParseIP("192.0.2.7"), Port: 4000}}); rj != nil {
		t.Error("a receiver open to every caller refuses one")
	}
}

// TestTheAccessPolicyClosesWhatTheListenerMisses guards the second layer:
// with the listener's own narrowing taken away, a caller admitted to store
// still negotiates no Query/Retrieve class and a viewer no class it may not
// use, each rejected whole and reported as having no acceptable context;
// and each still negotiates its own.
func TestTheAccessPolicyClosesWhatTheListenerMisses(t *testing.T) {
	py := python(t)
	s := listenSeams(t, row(func(r *tenant.Receiver) {
		r.DIMSE.SOPClasses = []string{ctImageStorage}
		r.DIMSE.QueryRetrieve = &tenant.QueryRetrieve{Find: true, StudyRoot: true, Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", AddressRange: "127.0.0.0/8"}})}
	}), &fakeSink{}, nil, dimse.SetAccessAlone)
	for i, c := range []struct{ caller, class string }{{"SCANNER", network.StudyRootQueryRetrieveFind}, {"VIEWER", ctImageStorage}} {
		if res := scu(t, py, s, "propose", c.caller, "ARCHIVE", c.class, explicitLE); len(res.Accepted) != 0 {
			t.Errorf("%s negotiated %s: %+v", c.caller, c.class, res)
		}
		waitFor(t, "the refusal to be reported", func() bool { return len(s.reports.get()) > i })
		if rep := s.reports.get()[i]; rep.failure != tenant.FailureNoAcceptableContext || rep.caller.CallingAETitle != c.caller {
			t.Errorf("report %+v, want %s with no acceptable context", rep, c.caller)
		}
	}
	for _, c := range []struct{ caller, class string }{{"SCANNER", ctImageStorage}, {"VIEWER", network.StudyRootQueryRetrieveFind}} {
		if res := scu(t, py, s, "propose", c.caller, "ARCHIVE", c.class, explicitLE); len(res.Accepted) != 1 {
			t.Errorf("%s did not negotiate its own %s: %+v", c.caller, c.class, res)
		}
	}
}

// TestARefusedProposalIsNamed guards what the archive's operator reads of a
// caller with no acceptable context: the SOP classes it proposed, whether it
// was rejected whole (a class it may not use) or accepted with every context
// rejected (a transfer syntax the receiver does not take), each once; and
// nothing of a class that is not written as a UID, which is the caller's own
// text.
func TestARefusedProposalIsNamed(t *testing.T) {
	py := python(t)
	var mu sync.Mutex
	var got []string
	s := listenSeams(t, row(func(r *tenant.Receiver) {
		r.DIMSE.SOPClasses = []string{ctImageStorage}
		r.DIMSE.TransferSyntaxes = []string{explicitLE}
	}), &fakeSink{}, nil, nil, func(c *dimse.Config) {
		c.NoContext = func(caller tenant.GroupCaller, classes []string) {
			mu.Lock()
			got = append(got, caller.CallingAETitle+" "+strings.Join(classes, ","))
			mu.Unlock()
		}
	})
	for i, c := range []struct{ class, syntax string }{{network.StudyRootQueryRetrieveFind, explicitLE}, {ctImageStorage, "1.2.840.10008.1.2.4.70"}} {
		if res := scu(t, py, s, "propose", "SCANNER", "ARCHIVE", c.class, c.syntax); len(res.Accepted) != 0 {
			t.Fatalf("%s in %s was accepted: %+v", c.class, c.syntax, res)
		}
		waitFor(t, "the caller to be named", func() bool { mu.Lock(); defer mu.Unlock(); return len(got) > i })
		mu.Lock()
		if got[i] != "SCANNER "+c.class {
			t.Errorf("%s in %s is told as %q", c.class, c.syntax, got[i])
		}
		mu.Unlock()
	}
	many := []string{"Doe^John", "", "1.2.03", "1.2.3", "1.2.3\x00", "1.2.3"}
	for i := range 40 {
		many = append(many, "1.2.4."+strconv.Itoa(i))
	}
	if named := dimse.ProposedClasses(many); len(named) != tenant.MaxProposedClasses || named[0] != "1.2.3" || named[1] != "1.2.4.0" {
		t.Errorf("of 46 classes proposed, %d are named: %q", len(named), named)
	}
}
