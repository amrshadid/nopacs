// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"strconv"
	"sync"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// The receiver's lists of callers as the DICOM library's access policy
// (network.AccessPolicy). The library narrows what a caller may negotiate by
// it (PS3.8 9.3.3.2) and checks each request against it again before any
// handler is asked, so a service added to the listener without a check of
// its own is closed, not open.
//
// It is a second layer, never the first: admit and narrow decide before it,
// since they tell a stranger one thing whatever it got wrong, and match a
// rule's certificate by its SHA-256, which a rule of the library cannot
// name. Such a rule is written here with its title and range alone, so the
// policy may grant more than the receiver's lists and never less; what the
// certificate decides is decided by admit, narrow and each handler.

// accessPolicy returns the policy of a receiver's lists: a rule per entry,
// granting Verification and the SOP classes of the service the list is of.
func accessPolicy(d tenant.DIMSEReceiver) *network.AccessPolicy {
	p := &network.AccessPolicy{}
	store := services(abstractSyntaxes(d.SOPClasses))
	if d.AcceptUnknownClasses {
		// The classes accepted for storing though the receiver does not name
		// them have no list: they are storage to the library.
		store = append(store, network.AccessStorage)
	}
	if d.AnyCaller {
		p.Rules = append(p.Rules, network.AccessRule{Description: "any caller", Services: store})
	}
	addAccess(p, "caller", d.Callers, store)
	if q := d.QueryRetrieve; q != nil {
		classes := services(qrClasses(q))
		if q.Get {
			// The contexts a C-GET's instances are sent back on. The
			// library grants them with "get" only to a requestor that
			// proposes the SCP role for them (PS3.7 D.3.3.4), which some
			// viewers do not; granted as storage they are negotiated
			// without it, and a C-STORE on one is refused by storeAllowed.
			classes = append(classes, network.AccessStorage)
		}
		addAccess(p, "query/retrieve caller", q.Callers, classes)
	}
	if c := d.Commitment; c != nil {
		addAccess(p, "commitment caller", c.Callers, services([]string{network.StorageCommitmentPushModelUID}))
	}
	if w := d.Worklist; w != nil {
		rules := make([]tenant.CallerRule, len(w.Callers))
		for i, c := range w.Callers {
			rules[i] = c.Rule
		}
		addAccess(p, "worklist caller", rules, services(worklistClasses(w)))
	}
	return p
}

// services returns SOP classes as the services a rule grants, Verification
// with them.
func services(classes []string) []network.AccessService {
	out := []network.AccessService{network.AccessVerification}
	for _, c := range classes {
		if c != network.VerificationSOPClassUID {
			out = append(out, network.AccessService(c))
		}
	}
	return out
}

// addAccess adds a rule for each entry of one of the receiver's lists,
// named by its place in the list, never by its title or range, as the
// library's events repeat the name. An entry whose range cannot be read admits nobody, as it
// does in the list: left out of its rule, the range would match every
// address.
func addAccess(p *network.AccessPolicy, name string, list []tenant.CallerRule, grant []network.AccessService) {
	move := false
	for _, s := range grant {
		move = move || s == network.PatientRootQueryRetrieveMove || s == network.StudyRootQueryRetrieveMove
	}
	for i, c := range list {
		r := network.AccessRule{Description: name + " " + strconv.Itoa(i+1), Services: grant}
		if c.CallingAETitle != "" {
			r.CallingAE = []string{c.CallingAETitle}
		}
		if c.AddressRange != "" {
			a, ok := network.ParseAddressRange(c.AddressRange)
			if !ok {
				continue
			}
			r.Address = []network.AddressRange{a}
		}
		if move {
			// The destinations are the senders the block lists, read as
			// they are when the move comes (resolveOutbound).
			r.MoveDestinations = []string{"*"}
		}
		p.Rules = append(p.Rules, r)
	}
}

// observeAccess reports an association the policy refused after admit let
// the caller in: none of the classes it proposed is one it may use, and it
// is rejected whole (rejected-permanent, no-reason-given, PS3.8 Table 9-21).
// The receiver then says no_acceptable_context, as it does of one accepted
// with every context rejected for its transfer syntaxes (observe).
//
// The library's event of the refusal does not say what was proposed; its
// event of the request, on the same association, does, so the classes are
// kept from the one to the other, and dropped when the connection closes.
func (l *Listener) observeAccess(events *network.EventManager) {
	var mu sync.Mutex
	asked := map[uint64][]string{}
	events.On(network.EVTAssocRequested, func(e *network.Event) {
		rq, ok := e.PDU.(*network.AssociateRQ)
		if !ok || e.AssociationID == 0 {
			return
		}
		proposed := make([]string, len(rq.PresentationContexts))
		for i, c := range rq.PresentationContexts {
			proposed[i] = c.AbstractSyntax
		}
		classes := proposedClasses(proposed)
		mu.Lock()
		asked[e.AssociationID] = classes
		mu.Unlock()
	})
	events.On(network.EVTConnClose, func(e *network.Event) {
		mu.Lock()
		delete(asked, e.AssociationID)
		mu.Unlock()
	})
	events.On(network.EVTAccessRefused, func(e *network.Event) {
		if e.Access == nil || e.Access.Stage != network.AccessStageAssociation {
			return
		}
		mu.Lock()
		classes := asked[e.AssociationID]
		mu.Unlock()
		l.cfg.NoContext(eventCaller(e), classes)
	})
}
