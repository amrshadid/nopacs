// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

// RejectionPolicy is a receiver's rule for rejection notes (IHE RAD IOCM,
// RAD-66): which callers' notes it applies, which titles, how far a note
// reaches and how long it waits for an instance not archived yet. Absent,
// or with no title, a note is archived as an ordinary document. A note that
// hides data is a delete as far as a reader can tell, so a peer allowed to
// store is not thereby allowed to delete: the callers are listed one by one,
// never an AE title alone, which any program may send.
type RejectionPolicy struct {
	// Callers are the callers whose notes are applied: on a DIMSE receiver
	// "TITLE@CIDR" or "@CIDR"; on a stow receiver a key id or "@CIDR". At
	// most MaxRejectionCallers, each once.
	Callers []string
	// Titles are the titles applied, each once.
	Titles []RejectionTitle
	// Scope is which instances a note may reach; empty is ScopeReceiver.
	Scope RejectionScope
	// BeforeStorage is how long a reference to an instance not archived
	// yet waits for it, whole seconds from 0 to MaxBeforeStorage.
	BeforeStorage time.Duration
}

// FieldDIMSERejections and FieldSTOWRejections are the receiver fields that
// set a receiver's rejection policy whole; absent in the change removes it.
const (
	FieldDIMSERejections ReceiverField = "dimse.rejections"
	FieldSTOWRejections  ReceiverField = "stow.rejections"
)

// Clone returns a copy of p that shares nothing with it; nil for nil.
func (p *RejectionPolicy) Clone() *RejectionPolicy {
	if p == nil {
		return nil
	}
	o := *p
	o.Callers = slices.Clone(p.Callers)
	o.Titles = slices.Clone(p.Titles)
	return &o
}

// Equal reports whether p and o are the same policy, nil for none.
func (p *RejectionPolicy) Equal(o *RejectionPolicy) bool {
	if p == nil || o == nil {
		return p == o
	}
	return p.Scope == o.Scope && p.BeforeStorage == o.BeforeStorage && slices.Equal(p.Callers, o.Callers) && slices.Equal(p.Titles, o.Titles)
}

// ScopeOrDefault returns the policy's scope, ScopeReceiver when it names
// none.
func (p *RejectionPolicy) ScopeOrDefault() RejectionScope {
	if p == nil || p.Scope == "" {
		return ScopeReceiver
	}
	return p.Scope
}

// validate returns an Invalid error unless p can be kept on a receiver of
// type t.
func (p *RejectionPolicy) validate(t ReceiverType) error {
	if len(p.Callers) > MaxRejectionCallers {
		return invalid("a rejection policy lists at most " + strconv.Itoa(MaxRejectionCallers) + " callers")
	}
	for i, c := range p.Callers {
		if err := validateRejectionCaller(t, c); err != nil {
			return err
		}
		if slices.Contains(p.Callers[:i], c) {
			return invalid("a rejection policy lists each caller once")
		}
	}
	for i, title := range p.Titles {
		if !title.Valid() {
			return invalid("a rejection policy's title is one of 113001, 113037, 113038, 113039 and 131360")
		}
		if slices.Contains(p.Titles[:i], title) {
			return invalid("a rejection policy names each title once")
		}
	}
	if p.Scope != "" && p.Scope != ScopeReceiver && p.Scope != ScopeTenant {
		return invalid("a rejection policy's scope is receiver or tenant")
	}
	if p.BeforeStorage < 0 || p.BeforeStorage > MaxBeforeStorage || p.BeforeStorage%time.Second != 0 {
		return invalid("a rejection policy waits a whole number of seconds from 0 to 24 hours for an instance not archived yet")
	}
	return nil
}

// validateRejectionCaller returns an Invalid error unless c is a caller a
// policy of a receiver of type t lists.
func validateRejectionCaller(t ReceiverType, c string) error {
	title, cidr, hasAt := strings.Cut(c, "@")
	if !hasAt {
		if t == ReceiverSTOW {
			if err := validateKeyID(c); err != nil {
				return invalid("a stow receiver's rejection caller is a key id or \"@CIDR\"")
			}
			return nil
		}
		return invalid("a DIMSE receiver's rejection caller is \"TITLE@CIDR\" or \"@CIDR\", never an AE title alone, which any program may send")
	}
	if title != "" {
		if t == ReceiverSTOW {
			return invalid("a stow receiver's rejection caller is a key id or \"@CIDR\"")
		}
		if err := ValidateAETitle(title); err != nil {
			return err
		}
	}
	p, err := netip.ParsePrefix(cidr)
	if err != nil || p.Masked() != p {
		return invalid("a rejection caller's address range is in CIDR form with its host bits zero")
	}
	return nil
}

// Allows answers why the policy does not apply a note of title from caller
// at a receiver of type t, one of the Ignored phrases, or "" when it does: a
// caller matches an entry that names its key id (a stow receiver), or whose
// address range holds its address and, when it names one, whose AE title is
// its Calling AE Title exactly.
func (p *RejectionPolicy) Allows(t ReceiverType, c Caller, title RejectionTitle) string {
	if p == nil || len(p.Titles) == 0 {
		return IgnoredNoPolicy
	}
	if !p.admits(t, c) {
		return IgnoredCaller
	}
	if !slices.Contains(p.Titles, title) {
		return IgnoredTitle
	}
	return ""
}

// admits reports whether a caller matches one of the policy's entries.
func (p *RejectionPolicy) admits(t ReceiverType, c Caller) bool {
	var addr netip.Addr
	if ap, err := netip.ParseAddrPort(c.Address); err == nil {
		addr = ap.Addr().Unmap().WithZone("")
	} else if a, err := netip.ParseAddr(c.Address); err == nil {
		addr = a.Unmap().WithZone("")
	}
	for _, entry := range p.Callers {
		title, cidr, hasAt := strings.Cut(entry, "@")
		if !hasAt {
			if t == ReceiverSTOW && c.KeyID != "" && entry == c.KeyID {
				return true
			}
			continue
		}
		if title != "" && title != c.CallingAETitle {
			continue
		}
		pr, err := netip.ParsePrefix(cidr)
		if err != nil || !addr.IsValid() || !pr.Contains(addr) {
			continue
		}
		return true
	}
	return false
}

// RejectionsOf returns the rejection policy of a receiver of r's type, nil
// for none or for a type that takes no notes.
func (r Receiver) RejectionsOf() *RejectionPolicy {
	switch r.Type {
	case ReceiverDIMSE:
		return r.DIMSE.Rejections
	case ReceiverSTOW:
		return r.STOW.Rejections
	}
	return nil
}
