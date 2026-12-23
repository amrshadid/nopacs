// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"sync"

	"github.com/amrshadid/go-dicom/network"
	dicomuid "github.com/amrshadid/go-dicom/uid"

	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// What the standard, as this version knows it, does not hold (a vendor's
// private SOP class or transfer syntax, a class of a later edition) is
// refused at negotiation, unless the receiver says it takes it
// (tenant.DIMSEReceiver, AcceptUnknownClasses and AcceptUnknownSyntaxes). A
// context of an unknown class is for C-STORE alone: the library answers any
// other request on it Unrecognized Operation (0211H, PS3.7 C.5.23).

// acceptUnknown sets on scfg what decides the classes and syntaxes the
// receiver's sets do not hold; nothing for a receiver that takes neither,
// which then refuses them as it always has.
func (l *Listener) acceptUnknown(scfg *network.SCPConfig) {
	d := l.cfg.Receiver.DIMSE
	if d.AcceptUnknownClasses {
		scfg.AcceptAbstractSyntax = func(class string, _ network.RoleProposal) network.AbstractSyntaxDecision {
			if !receive.UnknownStorageClass(class) {
				return network.Refuse
			}
			l.unknown.add(class)
			return network.AcceptAsStorage
		}
	}
	if d.AcceptUnknownSyntaxes {
		scfg.AcceptTransferSyntax = func(_, syntax string) bool { return unknownSyntax(syntax) }
	}
}

// unknownSyntax reports whether the registry (PS3.6 Table A-1) does not hold
// the transfer syntax: a vendor's private one, or one of a later edition. A
// UID the registry knows as anything else is no transfer syntax at all.
func unknownSyntax(syntax string) bool { return dicomuid.GetUIDInfo(syntax) == nil }

// takesClass reports whether the receiver takes a C-STORE of the class: one
// of its own list, or of the server's default set when it has none, or one
// unknown where it takes those.
func takesClass(d tenant.DIMSEReceiver, class string) bool {
	return contains(abstractSyntaxes(d.SOPClasses), class) || (d.AcceptUnknownClasses && receive.UnknownStorageClass(class))
}

// takesSyntax is takesClass for the transfer syntax of a store.
func takesSyntax(d tenant.DIMSEReceiver, syntax string) bool {
	return contains(transferSyntaxes(d.TransferSyntaxes), syntax) || (d.AcceptUnknownSyntaxes && unknownSyntax(syntax))
}

// maxSeenClasses bounds the unknown classes a listener remembers. It is past
// what every association it serves at once can propose together
// (DefaultMaxAssociations times the 128 presentation contexts of PS3.8
// 9.3.2.2), so the classes of one being negotiated are never forgotten.
const maxSeenClasses = 4 * DefaultMaxAssociations * 128

// seenClasses are the unknown SOP classes callers have proposed. The
// library asks which unknown classes it may accept before it asks which
// classes this caller may negotiate (narrow), and tells the second question
// nothing of what was proposed; the answer to it lists classes by UID, so
// the ones just accepted are kept here to be listed. It decides nothing: a
// class is here only once receive.UnknownStorageClass has taken it.
type seenClasses struct {
	mu   sync.Mutex
	have map[string]bool
	// order is a ring of the classes by when they were first proposed.
	order []string
	next  int
}

// add remembers class, forgetting the oldest past maxSeenClasses.
func (s *seenClasses) add(class string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.have[class] {
		return
	}
	if s.have == nil {
		s.have = map[string]bool{}
	}
	if len(s.order) < maxSeenClasses {
		s.order = append(s.order, class)
	} else {
		delete(s.have, s.order[s.next])
		s.order[s.next] = class
		s.next = (s.next + 1) % maxSeenClasses
	}
	s.have[class] = true
}

// list returns the classes remembered.
func (s *seenClasses) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.order...)
}
