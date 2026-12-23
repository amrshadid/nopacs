// SPDX-License-Identifier: Apache-2.0

package send

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"strconv"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/jobmeet"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/transcode"
)

// maxContexts is the most presentation contexts one association proposes:
// their IDs are the odd numbers 1 to 255 (PS3.8 9.3.2.2).
const maxContexts = 128

// pair is a kind of instance as an association proposes it: a SOP class in
// one transfer syntax.
type pair struct{ class, syntax string }

// dimseAssociation is the association a DIMSE series unit sends on, opened at its
// first instance and again when an instance of a kind not yet proposed
// comes, proposing every kind the unit has met in the syntax it is stored in
// (PS3.8 9.3.2.2) and, unless the sender never transcodes, each class also
// in Explicit and Implicit VR Little Endian, which every peer takes
// (PS3.5 10.1): an instance goes as stored when the peer accepted its
// syntax, and otherwise is converted losslessly to one it accepted.
type dimseAssociation struct {
	u        *unitRun
	scu      *network.SCU
	pairs    []pair
	proposed map[pair]bool
	// never says the sender sends only the stored bytes (tenant.
	// DIMSESender.TranscodeNever).
	never bool
}

// sendDIMSE sends a series' instances after its cursor by C-STORE, one at a
// time, recording the peer's answers in batches.
func (u *unitRun) sendDIMSE(series tenant.JobSeries, rec *recorder) outcome {
	sess := &dimseAssociation{u: u, proposed: map[pair]bool{}, never: u.row.DIMSE.TranscodeNever}
	defer sess.close()
	it := newInstances(u, series.Cursor)
	for {
		if out, stop := u.stopping(); stop {
			return out
		}
		in, deleted, ok, err := it.next()
		if err != nil {
			return u.readFailure(err)
		}
		if !ok {
			return outcome{}
		}
		var m jobmeet.Meeting
		var settled *result
		if deleted {
			r := u.deletedResult()
			settled = &r
		} else {
			var out *outcome
			if m, settled, out = u.meet(in); out != nil {
				return *out
			}
		}
		if settled != nil {
			rec.add(in, *settled)
		} else {
			res, out := sess.send(m.Instance)
			if out != nil {
				return *out
			}
			res = u.judgeRepeat(judgeDuplicate(res, m.Revision), in.SOPInstanceUID, m.Revision)
			if res.kind == resultSent || res.kind == resultWarned {
				res.superseded = u.supersededByReplace(in.SOPInstanceUID, m.Revision)
				res.revision = m.Revision
			}
			in = m.Instance
			rec.add(in, res)
		}
		if out, stop := u.checkpoint(rec, false); stop {
			return out
		}
	}
}

// send sends one instance and returns what became of it, or the outcome
// that ends the unit with it unanswered.
func (s *dimseAssociation) send(in tenant.SeriesInstance) (result, *outcome) {
	u := s.u
	release, err := u.takeSlot()
	if err != nil {
		out := u.readFailure(err)
		return result{}, &out
	}
	defer release()
	st, err := openStream(u.ctx, u.stores, u.series, in, u.bufs, u.log)
	switch {
	case errors.Is(err, errMissing):
		u.dataLoss(detailMissing)
		return refused(tenant.FailureDamagedInStorage, 0, detailMissing), nil
	case errors.Is(err, checkedread.ErrMarked):
		u.dataLoss(detailDamaged)
		return refused(tenant.FailureDamagedInStorage, 0, detailDamaged), nil
	case errors.Is(err, blob.ErrNotOnline):
		// Held cold: no later attempt reads it before someone recalls it,
		// and a send starts no recall of its own (a job is not a lever on
		// the site's bill), so it is listed, not tried again.
		return refused(tenant.FailureNotOnline, 0, detailNotOnline), nil
	case err != nil:
		out := u.readFailure(err)
		return result{}, &out
	}
	defer func() { _ = st.Close() }()
	size, sopInstance := in.Length, in.SOPInstanceUID
	if u.copies() {
		// The copy a destination profile makes is sent in the archived
		// file's place, under the UIDs it remapped; the job records the
		// answer under the archived instance.
		cp, n, res, out := s.copyOf(st, in)
		if res != nil || out != nil {
			if res == nil {
				return result{}, out
			}
			return *res, out
		}
		st, size = cp, n
	}
	m, ds, err := dataSetOf(st, size, u.prefix)
	if err == nil && u.copies() && m.sopInstance != "" {
		sopInstance = m.sopInstance
	}
	if err == nil && m.sopInstance != "" && m.sopInstance != sopInstance {
		err = errMetaDisagrees
	}
	if errors.Is(err, errNoMeta) || errors.Is(err, errMetaDisagrees) {
		// Read to the end, so damage that reached the meta group is
		// reported as damage rather than as a meta that cannot be read.
		_, _ = io.Copy(io.Discard, st)
	}
	if err != nil {
		_ = st.Close()
		return s.readEnded(st, err)
	}
	p := pair{class: m.sopClass, syntax: m.syntax}
	res, out := s.ensure(p)
	if out != nil || res != nil {
		if res != nil {
			res.sopClass, res.syntax = p.class, p.syntax
			return *res, nil
		}
		return result{}, out
	}
	target, refusal := s.route(p)
	if refusal != nil {
		return *refusal, nil
	}
	sentSyntax := ""
	if target != p.syntax {
		// The peer accepted the class in another syntax only: the instance
		// is read whole, converted without loss, and sent in that one.
		cds, release, res, out := s.convert(st, m, ds, size, target)
		if res != nil || out != nil {
			if res == nil {
				return result{}, out
			}
			res.sopClass, res.syntax = p.class, p.syntax
			return *res, nil
		}
		defer release()
		ds, sentSyntax = cds, target
	}
	// Every PDU of the instance is written within the response timeout of
	// the last fragment the peer took (stallCtx), so a peer that stops
	// reading cuts the association rather than hold the unit, and one that
	// is slow but steady is never cut.
	ictx := newStallCtx(u.ctx, u.row.ResponseTimeout)
	status, err := s.scu.StoreStream(ictx, network.StoreStreamRequest{
		SOPClassUID: m.sopClass, SOPInstanceUID: sopInstance, TransferSyntaxUID: target,
		DataSet: &progressReader{r: &paced{ctx: u.ctx, r: ds, rate: &u.sr.rate}, ctx: ictx},
	})
	// A peer that answers a Failure (PS3.4 B.2.3) has answered: the library
	// returns its status with a *DIMSEError, which is not a lost
	// association. The status is classified like any other and the
	// association stays open for the next instance.
	if err != nil && !network.IsTransportError(err) {
		err = nil
	}
	if err != nil {
		// The association is over: aborted for a read that failed, or
		// lost. The next instance opens another.
		s.drop()
		_ = st.Close()
		if st.damaged() || st.failed() != nil {
			return s.readEnded(st, err)
		}
		if u.ctx.Err() != nil {
			return result{}, &outcome{stopped: true}
		}
		reason := reasonLost
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			reason = reasonTimeout
		}
		var te *network.TimeoutError
		if errors.As(err, &te) || ictx.stalled() {
			reason = reasonTimeout
		}
		u.log.Info("sender: the association ended during a C-STORE", "reason", reason)
		return result{}, &outcome{temporary: true, reason: reason}
	}
	res2, temporary := classifyStatus(status)
	if temporary {
		return result{}, &outcome{temporary: true, reason: reasonResources}
	}
	res2.sopClass, res2.syntax = p.class, p.syntax
	if res2.kind == resultSent || res2.kind == resultWarned {
		res2.transcodedTo = sentSyntax
	}
	return res2, nil
}

// readEnded returns what became of an instance whose read ended before it
// was sent whole, once its copy has ended: refused as damaged in storage
// for a mismatch, refused as meta_unreadable for a meta group (PS3.10 7.1)
// that cannot be read or that names another instance than its data set,
// and the unit failed for now for a storage that did not answer.
func (s *dimseAssociation) readEnded(st *stream, err error) (result, *outcome) {
	u := s.u
	switch {
	case st.damaged():
		u.dataLoss(detailDamaged)
		return refused(tenant.FailureDamagedInStorage, 0, detailDamaged), nil
	case errors.Is(err, errNoMeta):
		// The bytes are the archived ones (the checksum is not what
		// failed): the file is refused for what it holds, not as data
		// loss.
		u.log.Info("sender: an instance is not sent: its file meta information cannot be read")
		return refused(tenant.FailureMetaUnreadable, 0, detailNoMeta), nil
	case errors.Is(err, errMetaDisagrees):
		u.log.Info("sender: an instance is not sent: its file meta information and its data set disagree")
		return refused(tenant.FailureMetaUnreadable, 0, detailMetaDisagrees), nil
	}
	if fe := st.failed(); fe != nil {
		err = fe
	}
	out := u.readFailure(err)
	return result{}, &out
}

// classifyStatus reads a C-STORE response's status as the contract says
// (PS3.4 B.2.3, PS3.7 Annex C): 0000 sent; B000, B006 and B007 sent with a
// warning; 0111, the peer already holding an instance of that UID, sent
// with a warning, then judged by the revision sent (judgeDuplicate); A7xx (out of resources) a temporary failure of the
// unit; any other refuses the instance with it.
func classifyStatus(status uint16) (result, bool) {
	switch {
	case status == 0x0000:
		return sent(), false
	case status == 0xB000 || status == 0xB006 || status == 0xB007,
		// The general warnings of PS3.7 Annex C (C.4: 0001 optional
		// attributes not supported, 0107 attribute list error, 0116
		// attribute value out of range): the peer stored the instance.
		status == 0x0001 || status == 0x0107 || status == 0x0116,
		heldByPeer(status):
		return warned(int32(status)), false
	case status&0xFF00 == 0xA700:
		return result{}, true
	}
	return refused(tenant.FailurePeerRefused, int32(status), detailRefused), false
}

// statusDuplicate is Duplicate SOP Instance (PS3.7 Annex C, 0111H): the
// peer answers that it already holds an instance of that SOP Instance UID.
const statusDuplicate = 0x0111

// heldByPeer reports whether a peer's status says it holds an instance of
// that SOP Instance UID already. What it holds is judged by duplicateResult.
func heldByPeer(status uint16) bool { return status == statusDuplicate }

// duplicateResult is what a Duplicate SOP Instance answer to a send that
// carried revision rev of the instance counts as. A send is at least once:
// after a crash, or an answer lost, an instance the peer took is sent
// again, and a peer that answers the repeat Duplicate holds it, so a send
// of the instance's first revision is counted sent with a warning, not
// refused, and the job does not end partial for an instance that reached
// its peer. A replaced instance keeps its SOP Instance UID with other bytes
// (a correction that removed a value): the copy the peer kept may be an
// earlier revision, still holding what the correction removed, so the send
// of a later revision stays refused, as does one of revision 0, which no
// stored file has. The revision is the stored file's (its storage key): an
// edit undone puts the first revision's key back, and its send counts as
// one of the first revision.
func duplicateResult(rev int) result {
	if rev > 0 && rev < tenant.MinReplacedRevision {
		r := warned(statusDuplicate)
		r.detail = detailHeldByPeer
		return r
	}
	return refused(tenant.FailurePeerRefused, statusDuplicate, detailHeldEarlier)
}

// judgeDuplicate returns res, a send's result, with a Duplicate SOP
// Instance answer judged by the revision rev the send carried
// (duplicateResult); any other result is returned as it is.
func judgeDuplicate(res result, rev int) result {
	if res.status != statusDuplicate || res.kind != resultWarned {
		return res
	}
	judged := duplicateResult(rev)
	judged.sopClass, judged.syntax, judged.transcodedTo = res.sopClass, res.syntax, res.transcodedTo
	return judged
}

// ensure makes sure an association is open that proposed p, opening one
// that proposes every kind met so far when it is not. It returns a refusal
// of the instance when p cannot be proposed, or the outcome that ends the
// unit when the connection failed.
func (s *dimseAssociation) ensure(p pair) (*result, *outcome) {
	if s.scu != nil && s.proposed[p] {
		return nil, nil
	}
	if !s.proposed[p] {
		if len(s.pairs) >= maxContexts {
			r := refused(tenant.FailureSyntaxNotAccepted, 0, detailTooManyKinds)
			return &r, nil
		}
		s.pairs = append(s.pairs, p)
		s.proposed[p] = true
	}
	s.close()
	scu, err := s.u.sup.associate(s.u.ctx, s.u.sr.t.name, s.u.row, s.storeContexts())
	if err != nil {
		if s.u.ctx.Err() != nil {
			return nil, &outcome{stopped: true}
		}
		var ce *connectError
		if !errors.As(err, &ce) {
			ce = &connectError{fault: tenant.SenderFaultWrongAnswer, detail: phraseWrongAnswer, err: err}
		}
		out := s.u.connectFailed(ce)
		return nil, &out
	}
	s.u.connected()
	s.scu = scu
	return nil, nil
}

// storeContexts returns the presentation contexts of every kind met: one
// for each in its stored syntax, so the peer accepts or refuses the syntax
// the bytes are in, and, unless the sender never transcodes, one for each
// class in Explicit and Implicit VR Little Endian, after every kind, for
// the instances the peer takes in no other syntax. A syntax a kind already
// proposes is not proposed again, and the fallbacks go only as far as the
// association's contexts (maxContexts) leave room.
func (s *dimseAssociation) storeContexts() []network.PresentationContextItem {
	out := make([]network.PresentationContextItem, 0, len(s.pairs))
	proposed := map[string]map[string]bool{}
	var classes []string
	for _, p := range s.pairs {
		out = append(out, network.PresentationContextItem{ID: byte(2*len(out) + 1), AbstractSyntax: p.class, TransferSyntaxes: []string{p.syntax}}) // #nosec G115 -- at most maxContexts.
		if proposed[p.class] == nil {
			proposed[p.class] = map[string]bool{}
			classes = append(classes, p.class)
		}
		proposed[p.class][p.syntax] = true
	}
	if s.never {
		return out
	}
	for _, class := range classes {
		if len(out) >= maxContexts {
			break
		}
		var syntaxes []string
		for _, ts := range []string{network.ExplicitVRLittleEndianUID, network.ImplicitVRLittleEndianUID} {
			if !proposed[class][ts] {
				syntaxes = append(syntaxes, ts)
			}
		}
		if len(syntaxes) > 0 {
			out = append(out, network.PresentationContextItem{ID: byte(2*len(out) + 1), AbstractSyntax: class, TransferSyntaxes: syntaxes}) // #nosec G115 -- at most maxContexts.
		}
	}
	return out
}

// route returns the syntax an instance of kind p is sent in: its stored one
// when the peer accepted a context of exactly that class and syntax, and
// otherwise, unless the sender never transcodes, the uncompressed syntax of
// the class the peer accepted (Explicit VR Little Endian first). With none
// it returns the refusal notAccepted gives.
func (s *dimseAssociation) route(p pair) (string, *result) {
	if s.scu == nil || s.scu.Association() == nil {
		r := refused(tenant.FailureSyntaxNotAccepted, 0, detailSyntax)
		r.sopClass, r.syntax = p.class, p.syntax
		return "", &r
	}
	accepted := map[string]bool{}
	for _, pc := range s.scu.Association().AcceptedContexts() {
		if pc.AbstractSyntax == p.class {
			accepted[pc.TransferSyntax] = true
		}
	}
	switch {
	case accepted[p.syntax]:
		return p.syntax, nil
	case s.never:
	case accepted[network.ExplicitVRLittleEndianUID]:
		return network.ExplicitVRLittleEndianUID, nil
	case accepted[network.ImplicitVRLittleEndianUID]:
		return network.ImplicitVRLittleEndianUID, nil
	}
	r, _ := s.notAccepted(p)
	return "", &r
}

// convert returns the reader of the data set of the instance st, whose
// data set ds is stored in m's syntax, converted without loss into target,
// with the function that gives back the place it holds (wholeFile); the
// refusal an instance gets alone, or the outcome that ends the unit, when it
// cannot be.
func (s *dimseAssociation) convert(st *stream, m meta, ds io.Reader, size int64, target string) (io.Reader, func(), *result, *outcome) {
	file, _, give, res, out := s.u.wholeFile(st, s.u.prefix[:m.start], ds, size)
	if res != nil || out != nil {
		return nil, nil, res, out
	}
	conv, err := transcode.Convert(file[m.start:], m.syntax, target)
	if err != nil {
		give()
		r := notConverted(err)
		return nil, nil, &r, nil
	}
	return bytes.NewReader(conv), give, nil, nil
}

// notAccepted returns the refusal of an instance of kind p when the peer
// accepted no context with exactly that class and syntax: the class not
// accepted when the peer took the class in no syntax and refused it as an
// abstract syntax it does not support, the syntax not accepted otherwise
// (PS3.8 9.3.3.2).
func (s *dimseAssociation) notAccepted(p pair) (result, bool) {
	assoc := s.scu.Association()
	if assoc == nil {
		return refused(tenant.FailureSyntaxNotAccepted, 0, detailSyntax), true
	}
	classTaken := false
	for _, pc := range assoc.AcceptedContexts() {
		if pc.AbstractSyntax != p.class {
			continue
		}
		if pc.TransferSyntax == p.syntax {
			return result{}, false
		}
		classTaken = true
	}
	r := refused(tenant.FailureSyntaxNotAccepted, 0, detailSyntax)
	if !classTaken {
		for _, pc := range assoc.RefusedContexts() {
			if pc.AbstractSyntax == p.class && pc.Result == network.PCResultAbstractSyntaxNotSupported {
				r = refused(tenant.FailureClassNotAccepted, 0, detailClass)
				break
			}
		}
	}
	r.sopClass, r.syntax = p.class, p.syntax
	return r, true
}

// drop forgets an association that is over, closing its connection.
func (s *dimseAssociation) drop() {
	if s.scu == nil {
		return
	}
	_ = s.scu.Abort(context.WithoutCancel(s.u.ctx)) // Already over; closes what is left.
	s.scu = nil
}

// close releases the open association, if any (A-RELEASE, PS3.8 7.2).
func (s *dimseAssociation) close() {
	if s.scu == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.u.ctx), s.u.row.ConnectTimeout)
	defer cancel()
	if err := s.scu.Release(ctx); err != nil {
		_ = s.scu.Abort(ctx)
	}
	s.scu = nil
}

// associate opens an association with a DIMSE sender's peer proposing
// contexts: its host resolved and checked (resolve), each allowed address
// tried in turn while the connection itself fails, TLS when the sender has
// it, the sender's AE titles and timeouts. The connection is made here
// (dialAssociation), not by the library, so it holds little unsent in its
// kernel (dialer.LowWater, on Linux). A failure is a *connectError.
//
// The request carries no deadline of its own: go-dicom sets a write
// deadline on the connection from the context of each PDU it writes and
// never clears it, so a deadline here would cut the association later;
// the connection is bounded by NetworkTimeout and the answer by ARTIM
// (PS3.8 9.1.5), both the sender's connect timeout.
func (s *Supervisor) associate(ctx context.Context, tenantName string, row tenant.Sender, contexts []network.PresentationContextItem) (*network.SCU, error) {
	d := row.DIMSE
	aps, err := s.resolve(ctx, d.Host, d.Port)
	if err != nil {
		return nil, err
	}
	var cfg *tls.Config
	if d.TLS != nil {
		if cfg, err = tlsConfig(s.cfg.TLSDir(tenantName), d.TLS, d.Host); err != nil {
			return nil, err
		}
	}
	nc := networkOf(row)
	var last error
	for _, ap := range aps {
		scu := network.NewSCU(network.SCUConfig{
			CallingAE: d.CallingAETitle, CalledAE: d.CalledAETitle, Address: ap.String(),
			DialFunc: dialAssociation(ap, nc.NetworkTimeout, cfg),
			Network:  nc,
			// The library's lines may quote what the peer sent; the
			// supervisor logs its own, in fixed words.
			Logger: slog.New(slog.DiscardHandler),
		})
		err := associateWithoutDeadline(ctx, scu, contexts)
		if err == nil {
			return scu, nil
		}
		abortCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), row.ConnectTimeout)
		_ = scu.Abort(abortCtx)
		cancel()
		last = associateFailure(err)
		var ce *connectError
		if !errors.As(last, &ce) || !ce.noConnection() || ctx.Err() != nil {
			break
		}
	}
	return nil, last
}

// associateWithoutDeadline associates with ctx's cancellation but not its
// deadline, which go-dicom would leave on the connection.
func associateWithoutDeadline(ctx context.Context, scu *network.SCU, contexts []network.PresentationContextItem) error {
	actx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	return scu.Associate(actx, contexts)
}

// probeDIMSE tries a DIMSE sender's peer as TestSender does: an
// association proposing the Verification SOP Class (PS3.4 Annex A), a
// C-ECHO, and the release.
func (s *Supervisor) probeDIMSE(ctx context.Context, tenantName string, row tenant.Sender) error {
	scu, err := s.associate(ctx, tenantName, row, []network.PresentationContextItem{{
		ID: 1, AbstractSyntax: network.VerificationSOPClassUID, TransferSyntaxes: []string{network.ImplicitVRLittleEndianUID},
	}})
	if err != nil {
		return err
	}
	defer func() { _ = scu.Release(context.WithoutCancel(ctx)) }()
	if err := scu.Echo(ctx); err != nil {
		return &connectError{fault: tenant.SenderFaultNotAccepted, detail: phraseEchoNotAccepted, err: err}
	}
	return nil
}

// associateFailure returns the connectError of an association that could
// not be opened, in the contract's words (SenderFault).
func associateFailure(err error) error {
	var ce *connectError
	if errors.As(err, &ce) {
		return ce
	}
	if phrase, ok := tlsFailure(err); ok {
		return &connectError{fault: tenant.SenderFaultTLSFailed, detail: phrase, err: err}
	}
	var ae *network.AssociationError
	if errors.As(err, &ae) {
		switch ae.Code {
		case "ASSOCIATION_REJECTED":
			return &connectError{fault: tenant.SenderFaultRejected, detail: rejectPhrase(ae.Source, ae.Reason), err: err}
		case "ABORTED":
			return &connectError{fault: tenant.SenderFaultWrongAnswer, detail: phraseAborted, err: err}
		}
		return &connectError{fault: tenant.SenderFaultWrongAnswer, detail: phraseWrongAnswer, err: err}
	}
	var pe *network.PDUError
	if errors.As(err, &pe) {
		return &connectError{fault: tenant.SenderFaultWrongAnswer, detail: phraseWrongAnswer, err: err}
	}
	return noConnection(err)
}

// rejectPhrase names an A-ASSOCIATE-RJ's reason in the words of PS3.8
// 9.3.4 (Table 9-21), by its source and reason.
func rejectPhrase(source, reason byte) string {
	switch {
	case source == 1 && reason == 2:
		return "application-context-name-not-supported"
	case source == 1 && reason == 3:
		return "calling-AE-title-not-recognized"
	case source == 1 && reason == 7:
		return "called-AE-title-not-recognized"
	case source == 2 && reason == 2:
		return "protocol-version-not-supported"
	case source == 3 && reason == 1:
		return "temporary-congestion"
	case source == 3 && reason == 2:
		return "local-limit-exceeded"
	case reason == 1:
		return "no-reason-given"
	}
	return "rejected, reason " + strconv.Itoa(int(reason))
}
