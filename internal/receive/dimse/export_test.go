// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"context"
	"crypto/tls"
	"net"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// SetStall sets the stall bound of l's Query/Retrieve operations.
func SetStall(l *Listener, d time.Duration) { l.seams.stall = d }

// SetAnyPort makes l listen on a port the system picks, so tests never
// contend for one.
func SetAnyPort(l *Listener) { l.seams.anyPort = true }

// SetAccessAlone leaves what l's callers may negotiate to its access policy.
func SetAccessAlone(l *Listener) { l.seams.accessAlone = true }

// AccessPolicy exposes the library's access policy of a receiver.
func AccessPolicy(d tenant.DIMSEReceiver) *network.AccessPolicy { return accessPolicy(d) }

// ProposedClasses exposes the SOP classes an event names of those proposed.
func ProposedClasses(proposed []string) []string { return proposedClasses(proposed) }

// SetNow sets the clock a certificate's validity is read against.
func SetNow(l *Listener, now func() time.Time) { l.seams.now = now }

// SetBetweenBinds sets what runs, with the port, after a receiver of every
// address binds the IPv4 wildcard and before it binds the IPv6 one.
func SetBetweenBinds(l *Listener, f func(port int)) { l.seams.betweenBinds = f }

// SetBeforeAccept sets what runs in a store just before the Sink is asked.
func SetBeforeAccept(l *Listener, f func()) { l.seams.beforeAccept = f }

// SetAsked sets what runs when the shared port l opens has read a request and
// not yet chosen its receiver.
func SetAsked(l *Listener, f func()) { l.seams.asked = f }

// StatusOf exposes the mapping of an outcome to a C-STORE status.
func StatusOf(out receive.Outcome, werr error) uint16 { return statusOf(out, werr) }

// Narrow exposes the SOP classes a caller of l may negotiate.
func Narrow(l *Listener, req *network.AssociationRequest) []string {
	return l.narrow(context.Background(), req)
}

// Admit exposes l's decision of an association.
func Admit(l *Listener, req *network.AssociationRequest) *network.AssociationRejection {
	return l.admit(context.Background(), req)
}

// StoreAllowed exposes whether a C-STORE on an association of l is kept.
func StoreAllowed(l *Listener, info *network.AssociationInfo, req *network.CStoreRequest, syntax string) (uint16, bool) {
	return l.storeAllowed(info, req, syntax)
}

// ListenSyntaxes exposes the abstract and transfer syntaxes a receiver's
// listener supports.
func ListenSyntaxes(d tenant.DIMSEReceiver) ([]string, []string) { return listenSyntaxes(d) }

// PlanMove keeps rv as the plan of the C-MOVE req, made on the association
// info and naming dest, as PlanCMove keeps one.
func PlanMove(l *Listener, req any, rv *qr.Retrieval, info *network.AssociationInfo, dest string) {
	l.plans.putMove(req, rv, time.Now(), info, dest)
}

// Planned reports whether l keeps a plan of req.
func Planned(l *Listener, req any) bool {
	l.plans.mu.Lock()
	defer l.plans.mu.Unlock()
	_, ok := l.plans.m[req]
	return ok
}

// ResolveOutbound exposes l's resolver of a C-MOVE's destination.
func ResolveOutbound(l *Listener, req network.OutboundRequest) (*network.OutboundTarget, error) {
	return l.resolveOutbound(context.Background(), req)
}

// LoadTLS exposes the reading of a receiver's TLS files.
func LoadTLS(dir string, files tenant.ReceiverTLS, now time.Time) (*tls.Config, error) {
	c, _, err := loadTLS(dir, files, now)
	return c, err
}

// Track exposes the keeping of a Query/Retrieve caller's connection, and
// Untrack its end.
func Track(l *Listener, remote net.Addr, addr netip.Addr, cert string) { l.track(remote, addr, cert) }

// Untrack forgets the connection from remote.
func Untrack(l *Listener, remote string) { l.untrack(remote) }

// Tracked returns how many connections of Query/Retrieve callers l keeps.
func Tracked(l *Listener) int {
	l.conns.mu.Lock()
	defer l.conns.mu.Unlock()
	return len(l.conns.m)
}

// AdmitLate exposes l's decision of an association the library has stopped
// waiting for.
func AdmitLate(l *Listener, req *network.AssociationRequest) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l.admit(ctx, req)
}

// Counted returns how many of them have an association counted against
// qr.caller-associations.
func Counted(l *Listener) int {
	l.conns.mu.Lock()
	defer l.conns.mu.Unlock()
	n := 0
	for _, c := range l.conns.m {
		if c.counted || c.wl {
			n++
		}
	}
	return n
}

// RuleAssociations returns how many associations l counts against the own
// limit of the rule at that place of the block's callers.
func RuleAssociations(l *Listener, rule int) int {
	l.conns.mu.Lock()
	defer l.conns.mu.Unlock()
	return l.conns.byRule[rule]
}

// CallerOn exposes the Query/Retrieve caller of an association.
func CallerOn(l *Listener, info *network.AssociationInfo) qr.Caller { return l.callerOn(info) }

// OutcomeOf exposes the reading of the library's report of a retrieve's
// sub-operation.
func OutcomeOf(o network.RetrieveOutcome) qr.Outcome { return outcomeOf(o) }

// RetrieveItemOf exposes the library's item for one instance of a retrieve.
func RetrieveItemOf(it qr.Item) network.RetrieveItem {
	var fromMemory atomic.Bool
	return retrieveItem(it, func() {}, &fromMemory)
}

// AcceptedAsStored exposes whether an association accepted a context of
// exactly a class and syntax.
func AcceptedAsStored(ctx context.Context, class, syntax string) bool {
	return acceptedAsStored(ctx, class, syntax)
}

// CommitmentSyntaxes exposes the abstract syntaxes a receiver's storage
// commitment block adds to what the listener supports.
func CommitmentSyntaxes(d tenant.DIMSEReceiver, abstract []string) []string {
	return commitmentSyntaxes(d, abstract)
}

// HandleStorageCommitment exposes the listener's answer to a storage
// commitment request.
func HandleStorageCommitment(l *Listener, ctx context.Context, req *network.StorageCommitmentRequest) (*network.StorageCommitmentResult, error) { //nolint:revive // the listener first, as the other exposures take it.
	return (&handler{l: l}).HandleStorageCommitment(ctx, req)
}

// ListenerNetwork exposes listenerNetwork.
func ListenerNetwork(maxFileBytes int64) network.NetworkConfig { return listenerNetwork(maxFileBytes) }

// MaxSeenClasses exposes the bound of the unknown classes a listener
// remembers.
const MaxSeenClasses = maxSeenClasses

// SeenClasses remembers n classes, named by name, and returns those still
// remembered and how many the set holds.
func SeenClasses(n int, name func(i int) string) ([]string, int) {
	var s seenClasses
	for i := range n {
		s.add(name(i))
	}
	return s.list(), len(s.have)
}
