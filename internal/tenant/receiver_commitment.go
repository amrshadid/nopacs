// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"net/netip"
	"slices"
	"strconv"
	"time"
)

// The bounds of a receiver's storage commitment block.
const (
	// MaxCommitmentDestinations is the most senders a block lists as the
	// requestors a report may go to.
	MaxCommitmentDestinations = 64
	// MaxCommitmentWait is the longest a block holds a request's N-ACTION
	// to answer it on its own association: a requestor waits for the
	// N-ACTION-RSP with its own DIMSE timeout (30 seconds in pynetdicom,
	// commonly 60 in modalities), and the library sends that answer only
	// once the result is decided or deferred.
	MaxCommitmentWait = 60 * time.Second
)

// Commitment is the Storage Commitment Push Model a DIMSE receiver answers
// as SCP (PS3.4 Annex J): a requestor names instances it sent (N-ACTION)
// and is told later, by N-EVENT-REPORT, which the archive has taken
// responsibility for, so it may delete its own copies. It is a service of
// the receiver's own AE title and port, closed as its Query/Retrieve block
// is: a caller admitted to store is not thereby admitted to ask, and its
// own Callers list, empty, admits nobody.
type Commitment struct {
	// Callers are the callers admitted to ask, by the rules of a
	// Query/Retrieve block's callers: each names an address range or a
	// client certificate, never an AE title alone.
	Callers []CallerRule
	// RequireTLS refuses a request on plain TCP; it needs the receiver's
	// TLS.
	RequireTLS bool
	// Destinations names the tenant's DIMSE senders a report may go to on
	// a new association (PS3.4 J.3.3): the one whose called AE title is the
	// requestor's Calling AE Title, connected as that sender connects. At
	// most MaxCommitmentDestinations, each once; that each is a DIMSE
	// sender of the tenant and no two share a called AE title is the
	// store's to check (CheckCommitmentDestinations).
	Destinations []string
	// Wait is how long a request's N-ACTION is held to answer it on its own
	// association, whole seconds up to MaxCommitmentWait; 0 never does.
	// What is undecided when it passes is reported later to the listed
	// sender of the requestor's title, or, with none, answered failed on the
	// association. A block has a Wait, a destination, or both: a request it
	// could answer neither way is refused.
	Wait time.Duration
	// Protected commits an instance only once every replica of its storage
	// holds its series in step, not only once its primary does.
	Protected bool
}

// FieldDIMSECommitment is the receiver field that sets a DIMSE receiver's
// storage commitment block whole; absent in the change removes it.
const FieldDIMSECommitment ReceiverField = "dimse.commitment"

// Admits reports whether the block admits a caller that gives the Calling
// AE Title aeTitle from addr presenting the verified certificate whose
// SHA-256 is cert (empty for none), by the rules of a Query/Retrieve
// block's callers (QueryRetrieve.Admits). That the caller came over TLS
// where the block requires it is the caller's to check (RequireTLS).
func (c *Commitment) Admits(aeTitle string, addr netip.Addr, cert string) bool {
	if c == nil {
		return false
	}
	return (&QueryRetrieve{Callers: QRCallers(c.Callers)}).Admits(aeTitle, addr, cert)
}

// Clone returns a copy of c that shares nothing with it; nil for nil.
func (c *Commitment) Clone() *Commitment {
	if c == nil {
		return nil
	}
	o := *c
	o.Callers = slices.Clone(c.Callers)
	o.Destinations = slices.Clone(c.Destinations)
	return &o
}

// Equal reports whether c and o are the same block, nil for none.
func (c *Commitment) Equal(o *Commitment) bool {
	if c == nil || o == nil {
		return c == o
	}
	return c.RequireTLS == o.RequireTLS && c.Wait == o.Wait && c.Protected == o.Protected &&
		slices.Equal(c.Callers, o.Callers) && slices.Equal(c.Destinations, o.Destinations)
}

// validate returns an Invalid error unless c is a block a receiver can
// keep.
func (c *Commitment) validate() error {
	if err := validateCallerRules(c.Callers, true); err != nil {
		return err
	}
	// The callers follow the Query/Retrieve block's rules: a request names
	// instances by UID and is told whether the archive holds them, which an
	// AE title anyone may send must not open.
	if err := (&QueryRetrieve{Find: true, StudyRoot: true, Callers: QRCallers(c.Callers)}).validate(); err != nil {
		return err
	}
	if c.Wait < 0 || c.Wait > MaxCommitmentWait || c.Wait%time.Second != 0 {
		return invalid("a commitment block's wait is a whole number of seconds from 0 to 60")
	}
	if len(c.Destinations) > MaxCommitmentDestinations {
		return invalid("a commitment block lists at most " + strconv.Itoa(MaxCommitmentDestinations) + " destinations")
	}
	for i, d := range c.Destinations {
		if err := ValidateSenderName(d); err != nil {
			return err
		}
		if slices.Contains(c.Destinations[:i], d) {
			return invalid("a commitment block lists each destination once")
		}
	}
	if c.Wait == 0 && len(c.Destinations) == 0 {
		return invalid("a commitment block answers on the association (a wait) or to a listed sender (a destination), or both; with neither no request could be answered")
	}
	return nil
}

// validateOn returns an Invalid error unless the block can be kept on a
// receiver of the TLS tls, by the rules of a Query/Retrieve block.
func (c *Commitment) validateOn(tls *ReceiverTLS) error {
	if c.RequireTLS && tls == nil {
		return invalid("a commitment block that requires TLS is on a receiver with TLS")
	}
	for _, r := range c.Callers {
		if r.CertificateSHA256 != "" && (tls == nil || tls.ClientCAFile == "") {
			return invalid("a commitment caller named by certificate needs the receiver's TLS with a client CA file, against which its certificate is verified")
		}
	}
	return nil
}

// CheckCommitmentDestinations returns a precondition failure unless every
// destination of c is, among senders by name, a DIMSE sender, and no two
// share a called AE title: a report goes to the sender whose called AE
// title is the requestor's own, so two of one title would leave the
// archive to choose where it goes. A store calls it with the senders it
// holds from removal to its commit.
func CheckCommitmentDestinations(c *Commitment, senders map[string]Sender) error {
	if c == nil {
		return nil
	}
	byAE := map[string]string{}
	for _, d := range c.Destinations {
		s, ok := senders[d]
		switch {
		case !ok:
			return Precondition("dimse.commitment: the tenant has no sender named " + d)
		case s.Type != SenderDIMSE:
			return Precondition("dimse.commitment: the sender " + d + " is a stow sender; a commitment report goes to DIMSE senders only")
		}
		if other, taken := byAE[s.DIMSE.CalledAETitle]; taken {
			return Precondition("dimse.commitment: the senders " + other + " and " + d + " share the called AE title " +
				strconv.Quote(s.DIMSE.CalledAETitle) + ", and a report goes to the sender of the requestor's title; list one of them")
		}
		byAE[s.DIMSE.CalledAETitle] = d
	}
	return nil
}
