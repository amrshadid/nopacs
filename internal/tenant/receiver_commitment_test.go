// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"net/netip"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// commitReceiver returns a DIMSE receiver with the contract's defaults and
// the storage commitment block c.
func commitReceiver(c *Commitment) Receiver {
	r := qrReceiver(nil)
	r.DIMSE.Commitment = c
	return r
}

// TestCommitmentValidate guards the rules of a storage commitment block:
// callers by a Query/Retrieve block's rules (never an AE title alone), a
// wait of whole seconds up to MaxCommitmentWait, destinations that are
// sender names each once, a wait or a destination at least, and TLS where
// the block requires it or names a certificate.
func TestCommitmentValidate(t *testing.T) {
	ok := &Commitment{Callers: []CallerRule{{CallingAETitle: "CT1", AddressRange: "10.30.0.0/24"}}, Destinations: []string{"ct1"}}
	if err := commitReceiver(ok).Validate(); err != nil {
		t.Fatalf("a valid block: %v", err)
	}
	if err := commitReceiver(&Commitment{Wait: MaxCommitmentWait}).Validate(); err != nil {
		t.Fatalf("a block answering on the association alone, admitting nobody: %v", err)
	}
	for what, c := range map[string]*Commitment{
		"neither a wait nor a destination": {Callers: ok.Callers},
		"a title alone":                    {Wait: time.Second, Callers: []CallerRule{{CallingAETitle: "CT1"}}},
		"a range too wide":                 {Wait: time.Second, Callers: []CallerRule{{AddressRange: "10.0.0.0/7"}}},
		"a wait past a minute":             {Wait: MaxCommitmentWait + time.Second},
		"a wait not of whole seconds":      {Wait: 1500 * time.Millisecond},
		"a negative wait":                  {Wait: -time.Second},
		"a destination twice":              {Destinations: []string{"ct1", "ct1"}},
		"a destination not a name":         {Destinations: []string{"a b"}},
		"TLS without TLS":                  {Wait: time.Second, RequireTLS: true},
		"a certificate without a client CA": {Wait: time.Second,
			Callers: []CallerRule{{CertificateSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}}},
	} {
		if err := commitReceiver(c).Validate(); fault.KindOf(err) != fault.Invalid {
			t.Errorf("%s: %v, want Invalid", what, err)
		}
	}
}

// TestCommitmentAdmits guards who a block admits: a caller its rules match
// by title and range, never one outside the range or of another title, and
// nobody without a block.
func TestCommitmentAdmits(t *testing.T) {
	c := &Commitment{Callers: []CallerRule{{CallingAETitle: "CT1", AddressRange: "10.30.0.0/24"}}, Wait: time.Second}
	in, out := netip.MustParseAddr("10.30.0.7"), netip.MustParseAddr("10.31.0.7")
	if !c.Admits("CT1", in, "") || c.Admits("CT2", in, "") || c.Admits("CT1", out, "") {
		t.Error("the block admits other than the rule's caller")
	}
	var none *Commitment
	if none.Admits("CT1", in, "") {
		t.Error("no block admits a caller")
	}
}

// TestApplyCommitment guards the change of the block: set whole, kept a
// copy that shares nothing with the change, and removed by naming the field
// with no block.
func TestApplyCommitment(t *testing.T) {
	stored := commitReceiver(nil)
	c := &Commitment{Wait: 10 * time.Second, Destinations: []string{"ct1"}}
	got, err := ApplyReceiver(stored, Receiver{DIMSE: DIMSEReceiver{Commitment: c}}, []ReceiverField{FieldDIMSECommitment})
	if err != nil {
		t.Fatal(err)
	}
	if !got.DIMSE.Commitment.Equal(c) {
		t.Fatalf("set to %+v, want %+v", got.DIMSE.Commitment, c)
	}
	c.Destinations[0] = "other"
	if got.DIMSE.Commitment.Destinations[0] != "ct1" {
		t.Error("the receiver shares its block's destinations with the change")
	}
	got, err = ApplyReceiver(got, Receiver{}, []ReceiverField{FieldDIMSECommitment})
	if err != nil || got.DIMSE.Commitment != nil {
		t.Errorf("removed: %+v, %v", got.DIMSE.Commitment, err)
	}
}

// TestCheckCommitmentDestinations guards the store's check of a block's
// senders: each a DIMSE sender of the tenant, no two of one called AE
// title.
func TestCheckCommitmentDestinations(t *testing.T) {
	dimse := func(ae string) Sender { return Sender{Type: SenderDIMSE, DIMSE: DIMSESender{CalledAETitle: ae}} }
	senders := map[string]Sender{"ct1": dimse("CT1"), "twin": dimse("CT1"), "ct2": dimse("CT2"), "web": {Type: SenderSTOW}}
	if err := CheckCommitmentDestinations(&Commitment{Destinations: []string{"ct1", "ct2"}}, senders); err != nil {
		t.Errorf("two DIMSE senders of two titles: %v", err)
	}
	for what, d := range map[string][]string{"a missing sender": {"gone"}, "a stow sender": {"web"}, "two of one title": {"ct1", "twin"}} {
		if err := CheckCommitmentDestinations(&Commitment{Destinations: d}, senders); fault.KindOf(err) != fault.Precondition {
			t.Errorf("%s: %v, want a precondition failure", what, err)
		}
	}
}

// TestCommitmentEvents guards the payloads of the commitment events: each
// made and read back whole, and one that names a UID-like id, a port in an
// address, or a refusal outside the contract's list never made.
func TestCommitmentEvents(t *testing.T) {
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	for _, p := range []EventPayload{
		&CommitmentRequested{Receiver: "ct", Commitment: "c1", Caller: GroupCaller{CallingAETitle: "CT1", Address: "10.30.0.7"}, Instances: 3, Sender: "ct1"},
		&CommitmentAnswered{Receiver: "ct", Commitment: "c1", Outcome: CommitmentOutcomeReported, Sender: "ct1", Committed: 2, Failed: 1},
		&CommitmentRefused{Receiver: "ct", Caller: GroupCaller{CallingAETitle: "CT9"}, Refusal: CommitmentRefusedNotListed},
	} {
		ev, err := NewEvent(p, at)
		if err != nil {
			t.Fatalf("%T: %v", p, err)
		}
		back, ok := DecodeEvent(ev.Type(), ev.Payload())
		if !ok || back == nil || back.EventType() != p.EventType() {
			t.Errorf("%T read back as %#v", p, back)
		}
	}
	for what, p := range map[string]EventPayload{
		"an id with dots":   &CommitmentRequested{Receiver: "ct", Commitment: "1.2.3", Instances: 1},
		"no instance":       &CommitmentRequested{Receiver: "ct", Commitment: "c1"},
		"a port":            &CommitmentRefused{Receiver: "ct", Caller: GroupCaller{Address: "10.30.0.7:104"}, Refusal: CommitmentRefusedNotListed},
		"no refusal":        &CommitmentRefused{Receiver: "ct"},
		"no outcome":        &CommitmentAnswered{Receiver: "ct", Commitment: "c1"},
		"a negative count":  &CommitmentAnswered{Receiver: "ct", Commitment: "c1", Outcome: CommitmentOutcomeReported, Failed: -1},
		"a sender not name": &CommitmentRequested{Receiver: "ct", Commitment: "c1", Instances: 1, Sender: "a b"},
	} {
		if _, err := NewEvent(p, at); err == nil {
			t.Errorf("an event with %s was made", what)
		}
	}
}
