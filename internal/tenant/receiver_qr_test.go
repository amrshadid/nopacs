// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// qrReceiver returns a DIMSE receiver with the contract's defaults and q.
func qrReceiver(q *QueryRetrieve) Receiver {
	return Receiver{Name: "scanner", Type: ReceiverDIMSE, Storage: "main", DIMSE: DIMSEReceiver{Port: 11112, AETitle: "ARCHIVE", QueryRetrieve: q},
		QuietPeriod: DefaultQuietPeriod, MaxOpenTime: DefaultMaxOpenTime, MaxFileBytes: DefaultMaxFileBytes}
}

// TestQueryRetrieveValidate guards the rules of a Query/Retrieve block: at
// least one service and one model, callers by a receiver's rules, and
// destinations that are sender names, each once and at most
// MaxQRDestinations; an empty caller list is valid and admits nobody.
func TestQueryRetrieveValidate(t *testing.T) {
	ok := &QueryRetrieve{Find: true, StudyRoot: true}
	if err := qrReceiver(ok).Validate(); err != nil {
		t.Fatalf("a block with no caller: %v", err)
	}
	many := make([]string, MaxQRDestinations+1)
	for i := range many {
		many[i] = "s" + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	for what, q := range map[string]*QueryRetrieve{
		"no service":                        {StudyRoot: true},
		"no model":                          {Find: true},
		"an empty caller rule":              {Find: true, StudyRoot: true, Callers: QRCallers([]CallerRule{{}})},
		"a bad range":                       {Find: true, StudyRoot: true, Callers: QRCallers([]CallerRule{{AddressRange: "10.0.0.1/8"}})},
		"a bad title":                       {Find: true, StudyRoot: true, Callers: QRCallers([]CallerRule{{CallingAETitle: `A\B`, AddressRange: "10.0.0.0/8"}})},
		"a title alone":                     {Find: true, StudyRoot: true, Callers: QRCallers([]CallerRule{{CallingAETitle: "VIEWER"}})},
		"a bad certificate":                 {Find: true, StudyRoot: true, Callers: QRCallers([]CallerRule{{CertificateSHA256: "ABCD"}})},
		"TLS without TLS":                   {Find: true, StudyRoot: true, RequireTLS: true},
		"a certificate without a client CA": {Find: true, StudyRoot: true, Callers: QRCallers([]CallerRule{{CertificateSHA256: testCert}})},
		"a bad sender name":                 {Move: true, StudyRoot: true, Destinations: []string{"Not A Name"}},
		"a sender twice":                    {Move: true, StudyRoot: true, Destinations: []string{"viewer", "viewer"}},
		"too many senders":                  {Move: true, StudyRoot: true, Destinations: many},
	} {
		if err := qrReceiver(q).Validate(); fault.KindOf(err) != fault.Invalid {
			t.Errorf("%s: %v, want invalid", what, err)
		}
	}
	stow := Receiver{Name: "web", Type: ReceiverSTOW, Storage: "main", STOW: STOWReceiver{MaxRequestBytes: DefaultMaxRequestBytes},
		DIMSE: DIMSEReceiver{QueryRetrieve: ok}, QuietPeriod: DefaultQuietPeriod, MaxOpenTime: DefaultMaxOpenTime, MaxFileBytes: DefaultMaxFileBytes}
	if err := stow.Validate(); fault.KindOf(err) != fault.Invalid {
		t.Errorf("a stow receiver with a block: %v, want invalid", err)
	}
}

// testCert is a certificate's SHA-256 as a rule names it.
const testCert = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// TestQueryRetrieveCallersAreMoreThanATitle guards who may be listed to
// query: a rule names an address range or a client certificate, an AE
// title alone being a label any program may send; a certificate is
// compared with the leaf the receiver verified, which needs its TLS with a
// client CA file; require_tls needs its TLS; and a receiver's storing
// callers name no certificate.
func TestQueryRetrieveCallersAreMoreThanATitle(t *testing.T) {
	withTLS := func(q *QueryRetrieve, ca string) Receiver {
		r := qrReceiver(q)
		r.DIMSE.TLS = &ReceiverTLS{CertificateFile: "c.pem", PrivateKeyFile: "k.pem", ClientCAFile: ca}
		return r
	}
	for what, r := range map[string]Receiver{
		"a title and a range": qrReceiver(&QueryRetrieve{Find: true, StudyRoot: true, Callers: QRCallers([]CallerRule{{CallingAETitle: "VIEWER", AddressRange: "10.0.0.0/8"}})}),
		"a range alone":       qrReceiver(&QueryRetrieve{Find: true, StudyRoot: true, Callers: QRCallers([]CallerRule{{AddressRange: "10.0.0.0/8"}})}),
		"a certificate from any address": withTLS(&QueryRetrieve{Find: true, StudyRoot: true, RequireTLS: true,
			Callers: QRCallers([]CallerRule{{CallingAETitle: "VIEWER", CertificateSHA256: testCert}})}, "ca.pem"),
	} {
		if err := r.Validate(); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
	if err := withTLS(&QueryRetrieve{Find: true, StudyRoot: true, Callers: QRCallers([]CallerRule{{CertificateSHA256: testCert}})}, "").Validate(); fault.KindOf(err) != fault.Invalid {
		t.Errorf("a certificate on TLS without a client CA: %v, want invalid", err)
	}
	stores := qrReceiver(nil)
	stores.DIMSE.Callers = []CallerRule{{CallingAETitle: "CT1", CertificateSHA256: testCert}}
	if err := stores.Validate(); fault.KindOf(err) != fault.Invalid {
		t.Errorf("a storing caller named by certificate: %v, want invalid", err)
	}
	addr := netip.MustParseAddr("198.51.100.1")
	q := &QueryRetrieve{Find: true, StudyRoot: true, Callers: QRCallers([]CallerRule{{CallingAETitle: "VIEWER", CertificateSHA256: testCert}})}
	switch {
	case !q.Admits("VIEWER", addr, testCert):
		t.Error("the caller with its certificate is refused")
	case q.Admits("VIEWER", addr, ""):
		t.Error("the caller without a certificate is admitted")
	case q.Admits("VIEWER", addr, "f"+testCert[1:]):
		t.Error("the caller with another certificate is admitted")
	case q.Admits("OTHER", addr, testCert):
		t.Error("another title with the certificate is admitted")
	}
}

// TestQueryRetrieveAdmits guards that the block is closed: a caller it does
// not list is refused whatever the receiver admits to store, an empty list
// admits nobody, a nil block nobody, and an IPv4 caller seen as IPv6 is
// matched as the IPv4 address it is.
func TestQueryRetrieveAdmits(t *testing.T) {
	addr := netip.MustParseAddr("192.0.2.7")
	q := &QueryRetrieve{Find: true, StudyRoot: true, Callers: QRCallers([]CallerRule{{CallingAETitle: "VIEWER", AddressRange: "192.0.2.0/24"}})}
	switch {
	case !q.Admits("VIEWER", addr, ""):
		t.Error("the listed caller is refused")
	case !q.Admits("VIEWER", netip.MustParseAddr("::ffff:192.0.2.7"), ""):
		t.Error("the listed caller seen as IPv6 is refused")
	case q.Admits("VIEWER", netip.MustParseAddr("198.51.100.1"), ""):
		t.Error("the listed title from another range is admitted")
	case q.Admits("MODALITY", addr, ""):
		t.Error("another title is admitted")
	case (&QueryRetrieve{Find: true, StudyRoot: true}).Admits("VIEWER", addr, ""):
		t.Error("an empty list admits a caller")
	case (*QueryRetrieve)(nil).Admits("VIEWER", addr, ""):
		t.Error("no block admits a caller")
	}
}

// TestApplyReceiverQueryRetrieve guards the field that sets the block
// whole: named with a block, it replaces the stored one, sharing nothing
// with the change; named with none, it removes it; and a field of another
// change leaves it as stored.
func TestApplyReceiverQueryRetrieve(t *testing.T) {
	stored := qrReceiver(&QueryRetrieve{Find: true, StudyRoot: true})
	next := &QueryRetrieve{Move: true, PatientRoot: true, Destinations: []string{"viewer"}, Callers: QRCallers([]CallerRule{{CallingAETitle: "VIEWER", AddressRange: "10.0.0.0/8"}})}
	out, err := ApplyReceiver(stored, Receiver{DIMSE: DIMSEReceiver{QueryRetrieve: next}}, []ReceiverField{FieldDIMSEQueryRetrieve})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out.DIMSE.QueryRetrieve, next) || out.DIMSE.QueryRetrieve == next {
		t.Errorf("the block set is %+v (same pointer %v), want a copy of %+v", out.DIMSE.QueryRetrieve, out.DIMSE.QueryRetrieve == next, next)
	}
	next.Destinations[0] = "changed"
	if out.DIMSE.QueryRetrieve.Destinations[0] != "viewer" {
		t.Error("the block set shares its destinations with the change")
	}
	out, err = ApplyReceiver(stored, Receiver{}, []ReceiverField{FieldDIMSEQueryRetrieve})
	if err != nil || out.DIMSE.QueryRetrieve != nil {
		t.Errorf("a removal kept %+v, %v", out.DIMSE.QueryRetrieve, err)
	}
	out, err = ApplyReceiver(stored, Receiver{Enabled: true}, []ReceiverField{FieldEnabled})
	if err != nil || !reflect.DeepEqual(out.DIMSE.QueryRetrieve, stored.DIMSE.QueryRetrieve) || out.DIMSE.QueryRetrieve == stored.DIMSE.QueryRetrieve {
		t.Errorf("another field's change left the block %+v, %v", out.DIMSE.QueryRetrieve, err)
	}
}

// TestCheckQRDestinations guards the store's rule of destinations: each a
// DIMSE sender the tenant has, no two of one called AE title, each refusal
// a precondition naming the senders, never their peers' addresses.
func TestCheckQRDestinations(t *testing.T) {
	dimse := func(name, ae string) Sender {
		return Sender{Name: name, Type: SenderDIMSE, DIMSE: DIMSESender{Host: "pacs.example", Port: 104, CalledAETitle: ae}}
	}
	senders := map[string]Sender{"a": dimse("a", "VIEWER"), "b": dimse("b", "OTHER"), "c": dimse("c", "VIEWER"),
		"web": {Name: "web", Type: SenderSTOW}}
	if err := CheckQRDestinations(&QueryRetrieve{Destinations: []string{"a", "b"}}, senders); err != nil {
		t.Errorf("two senders of two titles: %v", err)
	}
	if err := CheckQRDestinations(nil, senders); err != nil {
		t.Errorf("no block: %v", err)
	}
	for what, d := range map[string][]string{"a sender missing": {"a", "x"}, "a stow sender": {"web"}, "one title twice": {"a", "c"}} {
		err := CheckQRDestinations(&QueryRetrieve{Destinations: d}, senders)
		if fault.KindOf(err) != fault.Precondition {
			t.Errorf("%s: %v, want a precondition failure", what, err)
		}
	}
}

// TestQRJobStartValidate guards a retrieve's job to make: of a retrieve's
// kind, a C-MOVE naming its destination and a C-GET none, a level, a valid
// caller AE title when given, counts that are not negative.
func TestQRJobStartValidate(t *testing.T) {
	at := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	ok := QRJobStart{ID: "j1", Kind: JobQRMove, Receiver: "scanner", CallingAE: "VIEWER", Address: "192.0.2.7", Destination: "viewer",
		Level: "STUDY", Instances: 2, Bytes: 10, Now: at}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for what, change := range map[string]func(*QRJobStart){
		"a send's kind":         func(s *QRJobStart) { s.Kind = JobSend },
		"a move with no sender": func(s *QRJobStart) { s.Destination = "" },
		"a get with a sender":   func(s *QRJobStart) { s.Kind = JobQRGet },
		"no level":              func(s *QRJobStart) { s.Level = "" },
		"a bad AE title":        func(s *QRJobStart) { s.CallingAE = `A\B` },
		"negative counts":       func(s *QRJobStart) { s.Instances = -1 },
	} {
		s := ok
		change(&s)
		if err := s.Validate(); fault.KindOf(err) != fault.Invalid {
			t.Errorf("%s: %v, want invalid", what, err)
		}
	}
	if !JobQRMove.IsQR() || !JobQRGet.IsQR() || JobSend.IsQR() {
		t.Error("IsQR names the wrong kinds")
	}
}

// TestQueryRetrieveEqual guards the comparison that decides whether a
// receiver's listener restarts: every field of the block counts, callers
// and destinations in order, and nil equals only nil.
func TestQueryRetrieveEqual(t *testing.T) {
	base := func() *QueryRetrieve {
		return &QueryRetrieve{Find: true, StudyRoot: true, Callers: QRCallers([]CallerRule{{CallingAETitle: "A"}}), Destinations: []string{"v"}}
	}
	if !base().Equal(base()) || !(*QueryRetrieve)(nil).Equal(nil) {
		t.Fatal("equal blocks compare unequal")
	}
	for what, change := range map[string]func(*QueryRetrieve){
		"move":             func(q *QueryRetrieve) { q.Move = true },
		"patient root":     func(q *QueryRetrieve) { q.PatientRoot = true },
		"allow_identified": func(q *QueryRetrieve) { q.AllowIdentified = true },
		"a caller": func(q *QueryRetrieve) {
			q.Callers = append(q.Callers, QRCaller{CallerRule: CallerRule{AddressRange: "10.0.0.0/8"}})
		},
		"a destination":    func(q *QueryRetrieve) { q.Destinations = nil },
		"move_as_called":   func(q *QueryRetrieve) { q.MoveAsCalled = true },
		"a caller's limit": func(q *QueryRetrieve) { q.Callers[0].MaxAssociations = 2 },
		// No list and an empty one are opposite answers.
		"a caller's empty list": func(q *QueryRetrieve) { q.Callers[0].Destinations = &QRCallerDestinations{} },
	} {
		q := base()
		change(q)
		if q.Equal(base()) {
			t.Errorf("a block with %s changed compares equal", what)
		}
	}
	if base().Equal(nil) || (*QueryRetrieve)(nil).Equal(base()) {
		t.Error("a block compares equal to none")
	}
}

// TestQueryRetrieveRangesNameASite guards the widest range a rule without
// a certificate may name: an IPv4 /8 and an IPv6 /32; anywhere, /0, only
// with a certificate.
func TestQueryRetrieveRangesNameASite(t *testing.T) {
	for _, r := range []string{"0.0.0.0/0", "::/0", "10.0.0.0/7", "2001:d00::/24"} {
		q := &QueryRetrieve{Find: true, StudyRoot: true, Callers: QRCallers([]CallerRule{{CallingAETitle: "VIEWER", AddressRange: r}})}
		if err := q.validate(); fault.KindOf(err) != fault.Invalid {
			t.Errorf("VIEWER@%s without a certificate: %v, want invalid", r, err)
		}
	}
	for _, c := range []CallerRule{{AddressRange: "10.0.0.0/8"}, {AddressRange: "2001:db8::/32"}, {AddressRange: "0.0.0.0/0", CertificateSHA256: testCert}} {
		q := &QueryRetrieve{Find: true, StudyRoot: true, Callers: QRCallers([]CallerRule{c})}
		if err := q.validate(); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

// TestAnIdentifiedBlockSendsToMarkedSendersOnly guards that a block with
// allow_identified lists only senders marked allow_identified: data
// archived as received goes only where a person chose it may.
func TestAnIdentifiedBlockSendsToMarkedSendersOnly(t *testing.T) {
	sender := func(marked bool) Sender {
		return Sender{Name: "viewer", Type: SenderDIMSE, AllowIdentified: marked, DIMSE: DIMSESender{Host: "pacs.example", Port: 104, CalledAETitle: "VIEWER"}}
	}
	q := &QueryRetrieve{Move: true, StudyRoot: true, AllowIdentified: true, Destinations: []string{"viewer"}}
	if err := CheckQRDestinations(q, map[string]Sender{"viewer": sender(false)}); fault.KindOf(err) != fault.Precondition {
		t.Errorf("an unmarked sender in a block with allow_identified: %v, want a precondition", err)
	}
	if err := CheckQRDestinations(q, map[string]Sender{"viewer": sender(true)}); err != nil {
		t.Errorf("a marked sender: %v", err)
	}
	q.AllowIdentified = false
	if err := CheckQRDestinations(q, map[string]Sender{"viewer": sender(false)}); err != nil {
		t.Errorf("an unmarked sender in a block without allow_identified: %v", err)
	}
}

// own returns a rule's own list of destinations.
func own(senders ...string) *QRCallerDestinations { return &QRCallerDestinations{Senders: senders} }

// TestTheFirstRuleDecidesForACaller guards which rule of a block decides for
// a caller several rules match: the first, whole, so what a wider rule after
// it has is never added; a rule whose range cannot be read admits nobody and
// does not leave its caller to a later one.
func TestTheFirstRuleDecidesForACaller(t *testing.T) {
	q := &QueryRetrieve{Move: true, StudyRoot: true, Destinations: []string{"a", "b"}, Callers: []QRCaller{
		{CallerRule: CallerRule{CallingAETitle: "WS", CertificateSHA256: testCert}, Destinations: own("b")},
		{CallerRule: CallerRule{CallingAETitle: "WS", AddressRange: "10.1.0.0/16"}, Destinations: own("a"), MaxAssociations: 1},
		{CallerRule: CallerRule{CallingAETitle: "BAD", AddressRange: "10.1.0.0"}},
		{CallerRule: CallerRule{AddressRange: "10.0.0.0/8"}},
	}}
	inside := netip.MustParseAddr("10.1.2.3")
	for _, c := range []struct {
		title, addr, cert string
		rule              int
		admitted          bool
	}{
		{"WS", "10.1.2.3", testCert, 0, true}, {"WS", "10.1.2.3", "", 1, true}, {"WS", "10.2.0.1", "", 3, true},
		{"OTHER", "10.1.2.3", "", 3, true}, {"BAD", "10.1.2.3", "", 0, false}, {"WS", "192.0.2.1", "", 0, false},
	} {
		if i, ok := q.Rule(c.title, netip.MustParseAddr(c.addr), c.cert); i != c.rule || ok != c.admitted {
			t.Errorf("%s from %s (certificate %q): rule %d, %v; want %d, %v", c.title, c.addr, c.cert, i, ok, c.rule, c.admitted)
		}
	}
	i, _ := q.Rule("WS", inside, "")
	if r := q.Callers[i]; !r.MayMoveTo("a") || r.MayMoveTo("b") || r.MaxAssociations != 1 {
		t.Errorf("the rule that decides has %+v, want its own settings and none of the later rule's", r)
	}
	if none := (QRCaller{Destinations: own()}); none.MayMoveTo("a") || !(QRCaller{}).MayMoveTo("a") {
		t.Error("an empty list is not told apart from no list")
	}
	if _, ok := (*QueryRetrieve)(nil).Rule("WS", inside, ""); ok {
		t.Error("no block admits a caller")
	}
}

// TestACallersOwnSettingsArePartOfTheBlock guards what a caller rule may
// have of its own: destinations of the block's list, each once, and a limit
// from 1 to what a receiver serves. Each refusal names the field's path.
func TestACallersOwnSettingsArePartOfTheBlock(t *testing.T) {
	block := func(c QRCaller) *QueryRetrieve {
		c.CallerRule = CallerRule{AddressRange: "10.0.0.0/8"}
		return &QueryRetrieve{Move: true, StudyRoot: true, Destinations: []string{"a", "b"},
			Callers: []QRCaller{{CallerRule: CallerRule{AddressRange: "192.0.2.0/24"}}, c}}
	}
	for _, c := range []QRCaller{{}, {Destinations: own()}, {Destinations: own("b", "a"), MaxAssociations: MaxReceiverAssociations}, {MaxAssociations: 1}} {
		if err := qrReceiver(block(c)).Validate(); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
	for path, c := range map[string]QRCaller{
		"move_destinations.senders[1]: is one of":  {Destinations: own("a", "c")},
		"move_destinations.senders[1]: a caller's": {Destinations: own("a", "a")},
		"max_associations: is 1 to 64":             {MaxAssociations: MaxReceiverAssociations + 1},
		"max_associations: is 1 to 64, the assoc":  {MaxAssociations: -1},
	} {
		err := qrReceiver(block(c)).Validate()
		if fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), "dimse.query_retrieve.callers[1]."+path) {
			t.Errorf("%+v: %v, want invalid at callers[1].%s", c, err, path)
		}
	}
}

// TestACloneSharesNoCallersList guards that a copy of a block does not share
// a rule's own list: a change of the copy would otherwise open the stored
// one, and an empty list stays one.
func TestACloneSharesNoCallersList(t *testing.T) {
	q := &QueryRetrieve{Callers: []QRCaller{{Destinations: own("a")}, {Destinations: own()}}}
	c := q.Clone()
	if !c.Equal(q) || c.Callers[1].Destinations == nil {
		t.Fatalf("the copy is %+v", c)
	}
	c.Callers[0].Destinations.Senders[0] = "b"
	if q.Callers[0].Destinations.Senders[0] != "a" {
		t.Error("a change of the copy's list changed the block's")
	}
}
