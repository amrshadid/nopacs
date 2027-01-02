// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"net/netip"
	"slices"
	"strconv"

	"github.com/amrshadid/nopacs/internal/fault"
)

// MaxQRDestinations is the most senders a receiver's Query/Retrieve block
// lists as C-MOVE destinations.
const MaxQRDestinations = 64

// MaxReceiverAssociations is how many associations one DIMSE receiver serves
// at once, and so the most a Query/Retrieve caller rule's own limit may be.
const MaxReceiverAssociations = 64

// QueryRetrieve is the Query/Retrieve service a DIMSE receiver answers for
// the tenant (PS3.4 Annex C): C-FIND, C-MOVE and C-GET, each on or off, in
// the Patient Root and Study Root models (C.6.1, C.6.2; the retired
// Patient/Study Only model never). It is a service of the receiver's own AE
// title and port, as modalities and viewers are configured with one AE per
// archive, and it is closed apart from storing: a caller the receiver admits
// to store is not thereby admitted to read, and its own Callers list,
// empty, admits nobody.
type QueryRetrieve struct {
	// Find, Move and Get turn on C-FIND, C-MOVE and C-GET. At least one is
	// on: a receiver that answers none has no block.
	Find, Move, Get bool
	// PatientRoot and StudyRoot are the information models answered; at
	// least one.
	PatientRoot, StudyRoot bool
	// Callers are the callers admitted to query and retrieve, by calling AE
	// title, address range, or both, as a receiver's callers, each with the
	// destinations and the associations of its own it may have; an empty
	// list admits nobody. The first rule that matches a caller decides, whole
	// (Rule).
	Callers []QRCaller
	// Destinations names the tenant's DIMSE senders a C-MOVE may send to,
	// each found by its called AE title, the Move Destination a C-MOVE names
	// (PS3.4 C.4.2.1.3); a destination the list does not hold is answered
	// A801. At most MaxQRDestinations, each once; that each is a DIMSE
	// sender of the tenant and no two share a called AE title is the
	// store's to check.
	Destinations []string
	// RequireTLS refuses Query/Retrieve to a caller on plain TCP; it needs
	// the receiver's TLS.
	RequireTLS bool
	// AllowIdentified lets the service answer, and send, what the tenant
	// archived as received. Without it every answer and every retrieve
	// leaves those rows out, as a key that may not see original values is
	// answered: a DIMSE caller has no key to be masked by. A tenant that
	// holds or receives such data may have a block without it.
	AllowIdentified bool
	// TranscodeNever sends a C-MOVE or C-GET sub-operation only in the
	// syntax the instance is stored in: one the destination does not accept
	// fails. False, the default, re-encodes it losslessly for the
	// destination, within transcode.max-bytes.
	TranscodeNever bool
	// MoveAsCalled makes the association of a C-MOVE's sub-operations call
	// out under the title its requestor called, the receiver's own AE title,
	// in place of the calling AE title of the sender it goes to.
	MoveAsCalled bool
}

// QRCaller is one caller rule of a Query/Retrieve block: who it admits, and
// what of the block a caller it admits may use.
type QRCaller struct {
	CallerRule
	// Destinations are the C-MOVE destinations of the callers the rule
	// admits; nil gives them the block's whole list. A list present and
	// empty is no destination: the two are told apart by the pointer, never
	// by a length, so a list that was emptied never opens the whole.
	Destinations *QRCallerDestinations
	// MaxAssociations is how many associations that ask for Query/Retrieve
	// the callers the rule admits hold open at once, all together, 1 to
	// MaxReceiverAssociations; 0 is no limit of the rule's own.
	MaxAssociations int
}

// QRCallerDestinations is a caller rule's own list of C-MOVE destinations.
type QRCallerDestinations struct {
	// Senders names senders of the block's Destinations, each once; empty
	// for none.
	Senders []string
}

// QRCallers returns rules as the callers of a Query/Retrieve block, with
// nothing of their own.
func QRCallers(rules []CallerRule) []QRCaller {
	if rules == nil {
		return nil
	}
	out := make([]QRCaller, len(rules))
	for i, r := range rules {
		out[i].CallerRule = r
	}
	return out
}

// Rules returns who the block's callers are, in order, without what each may
// use.
func (q *QueryRetrieve) Rules() []CallerRule {
	if q == nil {
		return nil
	}
	out := make([]CallerRule, len(q.Callers))
	for i, c := range q.Callers {
		out[i] = c.CallerRule
	}
	return out
}

// MayMoveTo reports whether a caller the rule admits may name the sender, one
// of the block's Destinations, as its C-MOVE destination.
func (c QRCaller) MayMoveTo(sender string) bool {
	return c.Destinations == nil || slices.Contains(c.Destinations.Senders, sender)
}

// equal reports whether c and o are the same rule.
func (c QRCaller) equal(o QRCaller) bool {
	if c.CallerRule != o.CallerRule || c.MaxAssociations != o.MaxAssociations || (c.Destinations == nil) != (o.Destinations == nil) {
		return false
	}
	return c.Destinations == nil || slices.Equal(c.Destinations.Senders, o.Destinations.Senders)
}

// FieldDIMSEQueryRetrieve is the receiver field that sets a DIMSE
// receiver's Query/Retrieve block whole; absent in the change removes it.
const FieldDIMSEQueryRetrieve ReceiverField = "dimse.query_retrieve"

// Admits reports whether the block admits a caller that gives the Calling
// AE Title aeTitle from addr presenting the verified certificate whose
// SHA-256 is cert (empty for none), by the rules of a receiver's callers
// (DIMSEReceiver.Admits) without "any caller", a rule's certificate
// compared exactly: Query/Retrieve is opened to the callers listed only.
// That the caller came over TLS where the block requires it is the
// caller's to check (RequireTLS).
func (q *QueryRetrieve) Admits(aeTitle string, addr netip.Addr, cert string) bool {
	_, admitted := q.Rule(aeTitle, addr, cert)
	return admitted
}

// Rule returns the place in Callers of the rule that decides for a caller,
// and whether one admits it (Admits): the first that matches, whole. A
// later rule that matches too adds nothing, neither a destination nor an
// association, so what a caller may do is read in one place. A rule whose
// address range cannot be read decides too, and admits nobody: passed over,
// it would leave the caller to a later, wider rule.
func (q *QueryRetrieve) Rule(aeTitle string, addr netip.Addr, cert string) (int, bool) {
	if q == nil {
		return 0, false
	}
	for i, c := range q.Callers {
		rule := c.CallerRule
		if (rule.CertificateSHA256 != "" && rule.CertificateSHA256 != cert) || (rule.CallingAETitle != "" && rule.CallingAETitle != aeTitle) {
			continue
		}
		if rule.AddressRange != "" {
			if _, err := netip.ParsePrefix(rule.AddressRange); err != nil {
				return 0, false
			}
		}
		rule.CertificateSHA256 = ""
		if (DIMSEReceiver{Callers: []CallerRule{rule}}).Admits(aeTitle, addr) {
			return i, true
		}
	}
	return 0, false
}

// Clone returns a copy of q that shares nothing with it; nil for nil.
func (q *QueryRetrieve) Clone() *QueryRetrieve {
	if q == nil {
		return nil
	}
	c := *q
	c.Callers = slices.Clone(q.Callers)
	for i, r := range c.Callers {
		if r.Destinations != nil {
			c.Callers[i].Destinations = &QRCallerDestinations{Senders: slices.Clone(r.Destinations.Senders)}
		}
	}
	c.Destinations = slices.Clone(q.Destinations)
	return &c
}

// Equal reports whether q and o are the same block, nil for none: the same
// services, models and choices, and the same callers, each with the same
// settings of its own, and destinations in the same order.
func (q *QueryRetrieve) Equal(o *QueryRetrieve) bool {
	if q == nil || o == nil {
		return q == o
	}
	return q.Find == o.Find && q.Move == o.Move && q.Get == o.Get && q.PatientRoot == o.PatientRoot && q.StudyRoot == o.StudyRoot &&
		q.AllowIdentified == o.AllowIdentified && q.RequireTLS == o.RequireTLS && q.TranscodeNever == o.TranscodeNever && q.MoveAsCalled == o.MoveAsCalled &&
		slices.EqualFunc(q.Callers, o.Callers, QRCaller.equal) && slices.Equal(q.Destinations, o.Destinations)
}

// validate returns an Invalid error unless q is a block a receiver can
// keep.
func (q *QueryRetrieve) validate() error {
	if !q.Find && !q.Move && !q.Get {
		return invalid("a query_retrieve block turns on at least one of find, move and get; a receiver that answers none has no block")
	}
	if !q.PatientRoot && !q.StudyRoot {
		return invalid("a query_retrieve block answers the patient root model, the study root model, or both")
	}
	if err := validateCallerRules(q.Rules(), true); err != nil {
		return err
	}
	for _, c := range q.Callers {
		// An AE title is a label any program may send: a caller that may
		// read the archive is named by where it calls from or by the
		// certificate it proves itself with.
		if c.AddressRange == "" && c.CertificateSHA256 == "" {
			return invalid("a query_retrieve caller names an address range (TITLE@CIDR or @CIDR) or a client certificate; an AE title alone may be sent by any program")
		}
		// A range wider than a site's network names no caller: anywhere is
		// admitted only by a certificate.
		if p, err := netip.ParsePrefix(c.AddressRange); err == nil && c.CertificateSHA256 == "" &&
			((p.Addr().Is4() && p.Bits() < minQRBits4) || (!p.Addr().Is4() && p.Bits() < minQRBits6)) {
			return invalid("a query_retrieve caller's address range is at least /8 (IPv4) or /32 (IPv6) unless it names a client certificate")
		}
	}
	if len(q.Destinations) > MaxQRDestinations {
		return invalid("a query_retrieve block lists at most " + strconv.Itoa(MaxQRDestinations) + " destinations")
	}
	for i, d := range q.Destinations {
		if err := ValidateSenderName(d); err != nil {
			return err
		}
		if slices.Contains(q.Destinations[:i], d) {
			return invalid("a query_retrieve block lists each destination once")
		}
	}
	for i, c := range q.Callers {
		if err := c.validateIn(q.Destinations); err != nil {
			return fault.Wrap(fault.Invalid, err, "dimse.query_retrieve.callers["+strconv.Itoa(i)+"]."+fault.Message(err))
		}
	}
	return nil
}

// validateIn returns an Invalid error, its message beginning with the field
// of the rule it is about, unless what c gives its callers of its own is a
// part of what its block and its receiver have: destinations of the block's
// list, each once, and no more associations than the receiver serves.
func (c QRCaller) validateIn(destinations []string) error {
	if c.Destinations != nil {
		for i, d := range c.Destinations.Senders {
			switch {
			case !slices.Contains(destinations, d):
				return invalid("move_destinations.senders[" + strconv.Itoa(i) + "]: is one of the block's own destinations; a caller's list only narrows them")
			case slices.Contains(c.Destinations.Senders[:i], d):
				return invalid("move_destinations.senders[" + strconv.Itoa(i) + "]: a caller's list names each destination once")
			}
		}
	}
	if c.MaxAssociations < 0 || c.MaxAssociations > MaxReceiverAssociations {
		return invalid("max_associations: is 1 to " + strconv.Itoa(MaxReceiverAssociations) + ", the associations a receiver serves at once")
	}
	return nil
}

// The widest address range a Query/Retrieve rule without a certificate may
// name: an IPv4 /8 and an IPv6 /32, a large site's network at most.
const (
	minQRBits4 = 8
	minQRBits6 = 32
)

// validateOn returns an Invalid error unless the block can be kept on a
// receiver of the TLS tls: one that requires TLS, or names a caller by
// certificate, needs it, and a certificate needs its client CA file, since
// only a verified chain's leaf is compared.
func (q *QueryRetrieve) validateOn(tls *ReceiverTLS) error {
	if q.RequireTLS && tls == nil {
		return invalid("a query_retrieve block that requires TLS is on a receiver with TLS")
	}
	for _, c := range q.Callers {
		if c.CertificateSHA256 != "" && (tls == nil || tls.ClientCAFile == "") {
			return invalid("a query_retrieve caller named by certificate needs the receiver's TLS with a client CA file, against which its certificate is verified")
		}
	}
	return nil
}

// validateCallerRules returns an Invalid error unless rules are callers a
// receiver (qr false) or its Query/Retrieve block (qr true) can list.
func validateCallerRules(rules []CallerRule, qr bool) error {
	if len(rules) > MaxCallerRules {
		return invalid("a receiver lists at most 256 caller rules")
	}
	for _, c := range rules {
		if c.CertificateSHA256 != "" {
			if !qr {
				return invalid("a caller named by certificate is a query_retrieve caller; a receiver's storing callers are named by AE title and address")
			}
			if !isHex64(c.CertificateSHA256) {
				return invalid("a caller's certificate is its SHA-256 in 64 lowercase hexadecimal digits")
			}
		}
		if c.CallingAETitle == "" && c.AddressRange == "" && c.CertificateSHA256 == "" {
			return invalid("a caller rule names an AE title, an address range, or both")
		}
		if c.CallingAETitle != "" {
			if err := ValidateAETitle(c.CallingAETitle); err != nil {
				return err
			}
		}
		if c.AddressRange != "" {
			p, err := netip.ParsePrefix(c.AddressRange)
			if err != nil || len(c.AddressRange) > MaxAddressRange || p.Masked() != p {
				return invalid("an address range is in CIDR form with its host bits zero")
			}
		}
	}
	return nil
}

// CheckQRDestinations returns a precondition failure unless every
// destination of q is, among senders by name, a DIMSE sender, marked
// allow_identified when q is, and no two share a called AE title: a C-MOVE names its destination by that title
// alone (PS3.4 C.4.2.1.3), so two senders of one title would leave the
// archive to choose where the data goes. A store calls it with the senders
// it holds from removal to its commit.
func CheckQRDestinations(q *QueryRetrieve, senders map[string]Sender) error {
	if q == nil {
		return nil
	}
	byAE := map[string]string{}
	for _, d := range q.Destinations {
		s, ok := senders[d]
		switch {
		case !ok:
			return Precondition("dimse.query_retrieve: the tenant has no sender named " + d)
		case s.Type != SenderDIMSE:
			return Precondition("dimse.query_retrieve: the sender " + d + " is a stow sender; a C-MOVE sends to DIMSE senders only")
		case q.AllowIdentified && !s.AllowIdentified:
			// A block that answers what was archived as received sends it
			// only where a person chose that such data may go: a sender
			// marked allow_identified, whose redirection the mark guards.
			return Precondition("dimse.query_retrieve: the block sets allow_identified, and the sender " + d +
				" does not; a C-MOVE of data archived as received goes only to a sender marked allow_identified")
		}
		if other, taken := byAE[s.DIMSE.CalledAETitle]; taken {
			return Precondition("dimse.query_retrieve: the senders " + other + " and " + d + " share the called AE title " +
				strconv.Quote(s.DIMSE.CalledAETitle) + ", and a C-MOVE names its destination by that title alone; list one of them")
		}
		byAE[s.DIMSE.CalledAETitle] = d
	}
	return nil
}
