package fakeserver

import (
	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// CheckQueryRetrieve makes SetReceiver refuse a Query/Retrieve block as the
// server does (checkQR). Off by default: a test of how a client writes a
// block sends ones the server would refuse.
func (s *Server) CheckQueryRetrieve() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.arch.ensure()
	s.arch.qrChecked = true
}

// checkQR refuses a receiver's Query/Retrieve block (receiver.proto,
// QueryRetrieve) as the real server does, in its words, for the rules a
// client's flows meet: a masked key is refused a block, a block answers a
// service and needs TLS to require it, a caller names a range or a
// certificate, a certificate needs the receiver's client CA file, and a
// destination is one of the tenant's DIMSE senders. The server's own tests
// hold the rest (range widths, digests, AE titles shared by two senders).
// The caller holds s.mu.
func (s *Server) checkQR(tenant string, rc *v1.Receiver) error {
	dm := rc.GetDimse()
	q := dm.GetQueryRetrieve()
	if q == nil || !s.arch.qrChecked {
		return nil
	}
	if err := s.refuseMasked(messageMaskedDestination); err != nil {
		return err
	}
	if !q.GetFind() && !q.GetMove() && !q.GetGet() {
		return fault.New(fault.Invalid, "a query_retrieve block turns on at least one of find, move and get; a receiver that answers none has no block")
	}
	if !q.GetPatientRoot() && !q.GetStudyRoot() {
		return fault.New(fault.Invalid, "a query_retrieve block answers the patient root model, the study root model, or both")
	}
	for _, c := range q.GetCallers() {
		if c.GetAddressRange() == "" && c.GetCertificateSha256() == "" {
			return fault.New(fault.Invalid, "a query_retrieve caller names an address range (TITLE@CIDR or @CIDR) or a client certificate; an AE title alone may be sent by any program")
		}
		if c.GetCertificateSha256() != "" && dm.GetTls().GetClientCaFile() == "" {
			return fault.New(fault.Invalid, "a query_retrieve caller named by certificate needs the receiver's TLS with a client CA file, against which its certificate is verified")
		}
	}
	if q.GetRequireTls() && dm.GetTls() == nil {
		return fault.New(fault.Invalid, "a query_retrieve block that requires TLS is on a receiver with TLS")
	}
	for _, d := range q.GetDestinations() {
		sd, ok := s.arch.senders[key(tenant, d)]
		switch {
		case !ok:
			return fault.New(fault.Precondition, "dimse.query_retrieve: the tenant has no sender named "+d)
		case sd.GetDimse() == nil:
			return fault.New(fault.Precondition, "dimse.query_retrieve: the sender "+d+" is a stow sender; a C-MOVE sends to DIMSE senders only")
		}
	}
	return nil
}
